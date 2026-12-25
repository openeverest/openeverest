// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// The PITR parameters of the providers' BackupClasses that v1 settings map
// to.
const (
	// pxcTimeBetweenUploads is the seconds between two binlog uploads of
	// the pxc class.
	pxcTimeBetweenUploads = "timeBetweenUploads"
	// psmdbOplogSpanMin is the minutes of oplog PBM uploads at once, in the
	// percona-backup-mongodb class.
	psmdbOplogSpanMin = "oplogSpanMin"
)

// DefaultClassName returns the name of the BackupClass the v2 provider of
// engine ships, "" for an unknown engine. The names are those of the
// providers' charts.
func DefaultClassName(engine inventory.Engine) string {
	switch engine {
	case inventory.EnginePXC:
		return "pxc"
	case inventory.EnginePSMDB:
		return "percona-backup-mongodb"
	case inventory.EnginePostgreSQL:
		return "pg"
	default:
		return ""
	}
}

// Options are what ConvertInstanceBackup needs besides the
// DatabaseCluster.
type Options struct {
	// ClassName is the BackupClass of the database's v2 provider. Empty
	// means the name of Class or, without Class, DefaultClassName.
	ClassName string
	// Class is the BackupClass the database's v2 provider ships. When set,
	// PITR parameters it doesn't declare are dropped, and the result is
	// checked against its limits and PITR parameters schema, as the
	// provider checks an Instance. Nil skips that.
	Class *backupv1alpha1.BackupClass
	// Storages are the v2 BackupStorages of the database's namespace, as
	// ConvertStorages returns them. When set, every storage the result
	// registers must be one of them and, with Class, one the class can
	// write to. Nil skips that.
	Storages []backupv1alpha1.BackupStorage
}

// InstanceBackupResult is what ConvertInstanceBackup makes of a
// DatabaseCluster's backup configuration.
type InstanceBackupResult struct {
	// Backup is the spec.backup of the database's Instance, nil when the
	// database has no backup schedule and point-in-time recovery is off.
	Backup *corev1alpha1.InstanceBackupSpec `json:"backup,omitempty"`
	// Dropped are the v1 settings v2 won't keep.
	Dropped []Note `json:"dropped,omitempty"`
	// Changed are the values the conversion changed.
	Changed []Note `json:"changed,omitempty"`
}

// v1Backup is the part of v1's DatabaseCluster the conversion reads.
type v1Backup struct {
	Spec struct {
		Engine struct {
			Type string `json:"type"`
		} `json:"engine"`
		Backup struct {
			Schedules []v1Schedule `json:"schedules"`
			PITR      struct {
				Enabled           bool    `json:"enabled"`
				BackupStorageName *string `json:"backupStorageName"`
				UploadIntervalSec *int    `json:"uploadIntervalSec"`
			} `json:"pitr"`
		} `json:"backup"`
	} `json:"spec"`
	Status struct {
		// ActiveStorage is the storage of a PSMDB cluster.
		ActiveStorage string `json:"activeStorage"`
	} `json:"status"`
}

type v1Schedule struct {
	Name              string `json:"name"`
	Enabled           bool   `json:"enabled"`
	Schedule          string `json:"schedule"`
	RetentionCopies   int32  `json:"retentionCopies"`
	BackupStorageName string `json:"backupStorageName"`
}

// ConvertInstanceBackup converts the backup schedules and point-in-time
// recovery (PITR) of a v1 DatabaseCluster to the spec.backup of its v2
// Instance. Each schedule keeps its name, which engines and mirrored Backups
// use, and goes under the storage it writes to, with retentionCopies as a
// count retention; 0, which keeps every backup in v1, sets none. PITR goes
// on the storage v1 streams to, with v1's upload interval as the class's
// PITR parameters:
//
//   - PXC: spec.backup.pitr.backupStorageName, and uploadIntervalSec as
//     timeBetweenUploads;
//   - PSMDB: the cluster's one storage, which v1 uses whatever
//     backupStorageName says, and uploadIntervalSec as oplogSpanMin, in
//     whole minutes as v1 sets it;
//   - PostgreSQL: every storage with an enabled schedule, since pgBackRest
//     archives WAL to all of them. v1 ignores uploadIntervalSec.
//
// The result is checked against the Instance CRD's schema and rules and,
// with opts, against the BackupClass and the storages.
func ConvertInstanceBackup(dc *unstructured.Unstructured, opts Options) (*InstanceBackupResult, error) {
	if gvk := dc.GroupVersionKind(); gvk != inventory.DatabaseClusterGVK() {
		return nil, fmt.Errorf("not a v1 DatabaseCluster but %s", gvk)
	}
	object := "DatabaseCluster " + dc.GetNamespace() + "/" + dc.GetName()
	var v1 v1Backup
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(dc.UnstructuredContent(), &v1); err != nil {
		return nil, fmt.Errorf("%s: decode: %w", object, err)
	}
	engine := inventory.Engine(v1.Spec.Engine.Type)
	className, err := resolveClassName(engine, opts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", object, err)
	}

	n := &notes{}
	b := &storagesBuilder{byName: make(map[string]*corev1alpha1.InstanceBackupStorage)}
	for i, s := range v1.Spec.Backup.Schedules {
		if s.BackupStorageName == "" {
			n.dropf(object, fmt.Sprintf("spec.backup.schedules[%d]", i), "the schedule %s writes to no storage", s.Name)
			continue
		}
		st := b.storage(s.BackupStorageName)
		st.Schedules = append(st.Schedules, corev1alpha1.InstanceBackupSchedule{
			Name:      s.Name,
			Enabled:   s.Enabled,
			Cron:      s.Schedule,
			Retention: retention(s.RetentionCopies),
		})
	}
	if v1.Spec.Backup.PITR.Enabled {
		if err := convertPITR(engine, &v1, b, opts.Class, object, n); err != nil {
			return nil, fmt.Errorf("%s: %w", object, err)
		}
	}

	out := &InstanceBackupResult{Dropped: n.dropped, Changed: n.changed}
	if len(b.order) == 0 {
		return out, nil
	}
	spec := &corev1alpha1.InstanceBackupSpec{
		Enabled:  true,
		ClassRef: common.ObjectRef{Name: className},
		Storages: b.storages(),
	}
	out.Changed = append(out.Changed, Note{
		Object: object,
		Field:  "spec.backup",
		Message: fmt.Sprintf("v2 writes backups under <prefix>/backups/%s/%s/<instance UID>/<storage>, so the first backup after the upgrade starts a new backup chain; v1's backups stay under %s/<cluster UID>/",
			dc.GetNamespace(), dc.GetName(), dc.GetName(),
		),
	})

	if err := checkInstanceBackup(engine, spec, dc.GetNamespace(), opts); err != nil {
		return nil, fmt.Errorf("%s: %w", object, err)
	}
	out.Backup = spec
	return out, nil
}

// resolveClassName returns the BackupClass of a database of engine.
func resolveClassName(engine inventory.Engine, opts Options) (string, error) {
	name := DefaultClassName(engine)
	if name == "" {
		return "", fmt.Errorf("unknown engine %q", engine)
	}
	if opts.Class != nil {
		if opts.ClassName != "" && opts.ClassName != opts.Class.Name {
			return "", fmt.Errorf("the class name %q isn't that of the BackupClass given, %q", opts.ClassName, opts.Class.Name)
		}
		return opts.Class.Name, nil
	}
	if opts.ClassName != "" {
		return opts.ClassName, nil
	}
	return name, nil
}

// storagesBuilder collects the storages of an Instance in the order they
// first appear in v1.
type storagesBuilder struct {
	order  []string
	byName map[string]*corev1alpha1.InstanceBackupStorage
}

func (b *storagesBuilder) storage(name string) *corev1alpha1.InstanceBackupStorage {
	s, ok := b.byName[name]
	if !ok {
		s = &corev1alpha1.InstanceBackupStorage{StorageRef: common.ObjectRef{Name: name}}
		b.byName[name] = s
		b.order = append(b.order, name)
	}
	return s
}

func (b *storagesBuilder) storages() []corev1alpha1.InstanceBackupStorage {
	out := make([]corev1alpha1.InstanceBackupStorage, 0, len(b.order))
	for _, name := range b.order {
		out = append(out, *b.byName[name])
	}
	return out
}

// retention returns the retention of a v1 schedule that keeps copies
// backups, 0 for every backup.
func retention(copies int32) *corev1alpha1.BackupScheduleRetention {
	if copies <= 0 {
		return nil
	}
	return &corev1alpha1.BackupScheduleRetention{Type: corev1alpha1.BackupScheduleRetentionTypeCount, Count: &copies}
}

// convertPITR puts the enabled PITR of v1 on the storage, or storages, v1
// streams to.
func convertPITR(engine inventory.Engine, v1 *v1Backup, b *storagesBuilder, class *backupv1alpha1.BackupClass, object string, n *notes) error {
	if class != nil && (class.Spec.ProviderManaged == nil || !class.Spec.ProviderManaged.SupportsPITR) {
		n.dropf(object, "spec.backup.pitr", "the BackupClass %s has no point-in-time recovery", class.Name)
		return nil
	}
	switch engine {
	case inventory.EnginePXC:
		return convertPXCPITR(v1, b, class, object, n)
	case inventory.EnginePSMDB:
		return convertPSMDBPITR(v1, b, class, object, n)
	case inventory.EnginePostgreSQL:
		return convertPGPITR(v1, b, class, object, n)
	default:
		return fmt.Errorf("unknown engine %q", engine)
	}
}

// convertPXCPITR enables PITR on the storage v1 names, with the upload
// interval as timeBetweenUploads.
func convertPXCPITR(v1 *v1Backup, b *storagesBuilder, class *backupv1alpha1.BackupClass, object string, n *notes) error {
	pitr := v1.Spec.Backup.PITR
	if pitr.BackupStorageName == nil || *pitr.BackupStorageName == "" {
		n.dropf(object, "spec.backup.pitr", "point-in-time recovery is on but writes to no storage")
		return nil
	}
	params := make(map[string]any)
	if pitr.UploadIntervalSec != nil {
		params[pxcTimeBetweenUploads] = *pitr.UploadIntervalSec
	}
	return enablePITR(b.storage(*pitr.BackupStorageName), params, class, object, n)
}

// convertPSMDBPITR enables PITR on the cluster's one storage, with the
// upload interval as oplogSpanMin, in whole minutes as v1 sets it.
func convertPSMDBPITR(v1 *v1Backup, b *storagesBuilder, class *backupv1alpha1.BackupClass, object string, n *notes) error {
	pitr := v1.Spec.Backup.PITR
	storage := psmdbStorage(v1)
	if storage == "" {
		n.dropf(object, "spec.backup.pitr", "point-in-time recovery is on but the cluster has no storage to write to")
		return nil
	}
	if named := pitr.BackupStorageName; named != nil && *named != "" && *named != storage {
		n.changef(object, "spec.backup.pitr.backupStorageName",
			"v1 streams the oplog to the cluster's one storage, %s, not to %s; so does v2", storage, *named,
		)
	}
	params := make(map[string]any)
	if sec := pitr.UploadIntervalSec; sec != nil {
		params[psmdbOplogSpanMin] = strconv.Itoa(*sec / 60)
		switch {
		case len(v1.Spec.Backup.Schedules) == 0:
			// v1's operator sets oplogSpanMin only on a cluster with
			// schedules, enabled or not.
			n.changef(object, "spec.backup.pitr.uploadIntervalSec",
				"v1 ignores the upload interval of a cluster without schedules, so PBM's default of 10 minutes applies;"+
					" v2 applies it: the oplog is uploaded every %d whole minutes", *sec/60,
			)
		case *sec%60 != 0:
			n.changef(object, "spec.backup.pitr.uploadIntervalSec",
				"v1 uploads the oplog every %d whole minutes for %d seconds; so does v2", *sec/60, *sec,
			)
		}
	}
	return enablePITR(b.storage(storage), params, class, object, n)
}

// psmdbStorage returns the storage of a v1 PSMDB cluster: that of its
// enabled schedules or, without any, that of its backups, which v1 records
// as status.activeStorage.
func psmdbStorage(v1 *v1Backup) string {
	for _, s := range v1.Spec.Backup.Schedules {
		if s.Enabled && s.BackupStorageName != "" {
			return s.BackupStorageName
		}
	}
	if v1.Status.ActiveStorage != "" {
		return v1.Status.ActiveStorage
	}
	if name := v1.Spec.Backup.PITR.BackupStorageName; name != nil {
		return *name
	}
	return ""
}

// convertPGPITR enables PITR on every storage v1 archives WAL to: those of
// the enabled schedules.
func convertPGPITR(v1 *v1Backup, b *storagesBuilder, class *backupv1alpha1.BackupClass, object string, n *notes) error {
	pitr := v1.Spec.Backup.PITR
	if pitr.UploadIntervalSec != nil {
		n.dropf(object, "spec.backup.pitr.uploadIntervalSec", "v1 doesn't apply it to PostgreSQL, so it isn't carried over")
	}
	var names []string
	for _, s := range v1.Spec.Backup.Schedules {
		if s.Enabled && s.BackupStorageName != "" && !slices.Contains(names, s.BackupStorageName) {
			names = append(names, s.BackupStorageName)
		}
	}
	if len(names) == 0 {
		n.dropf(object, "spec.backup.pitr", "point-in-time recovery is on but no enabled schedule writes WAL to a storage")
		return nil
	}
	if len(names) > 1 {
		n.changef(object, "spec.backup.pitr",
			"pgBackRest archives WAL to every storage, so point-in-time recovery is on for each: %v", names,
		)
	}
	for _, name := range names {
		if err := enablePITR(b.storage(name), nil, class, object, n); err != nil {
			return err
		}
	}
	return nil
}

// enablePITR turns PITR on for s with params, without those class doesn't
// declare.
func enablePITR(s *corev1alpha1.InstanceBackupStorage, params map[string]any, class *backupv1alpha1.BackupClass, object string, n *notes) error {
	for _, name := range slices.Sorted(maps.Keys(params)) {
		if !declaresPITRParameter(class, name) {
			n.dropf(object, "spec.backup.pitr.uploadIntervalSec",
				"the BackupClass %s has no PITR parameter %s, so the engine's default applies", class.Name, name,
			)
			delete(params, name)
		}
	}
	s.PITR = &corev1alpha1.InstanceBackupStoragePITR{Enabled: true}
	if len(params) == 0 {
		return nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	s.PITR.Parameters = &runtime.RawExtension{Raw: raw}
	return nil
}

// declaresPITRParameter reports whether class declares the PITR parameter
// name. Without a class, it is assumed to.
func declaresPITRParameter(class *backupv1alpha1.BackupClass, name string) bool {
	if class == nil {
		return true
	}
	pm := class.Spec.ProviderManaged
	if pm == nil || pm.PITRParametersSchema == nil || pm.PITRParametersSchema.OpenAPIV3Schema == nil {
		return false
	}
	_, ok := pm.PITRParametersSchema.OpenAPIV3Schema.Properties[name]
	return ok
}

// checkInstanceBackup checks spec the way v2 checks an Instance's
// spec.backup: the Instance CRD's schema and rules at admission, what the
// provider's admission checks of it offline, and, with opts, the
// BackupClass and the storages.
func checkInstanceBackup(engine inventory.Engine, spec *corev1alpha1.InstanceBackupSpec, namespace string, opts Options) error {
	v, err := instanceBackupSchema()
	if err != nil {
		return err
	}
	fieldErrs, err := v.validate(field.NewPath("spec", "backup"), spec)
	if err != nil {
		return err
	}
	if len(fieldErrs) > 0 {
		return fmt.Errorf("v2 would refuse the converted spec.backup: %w", fieldErrs.ToAggregate())
	}

	var errs []error
	if engine == inventory.EnginePostgreSQL {
		errs = append(errs, checkPGSchedules(spec)...)
	}
	if opts.Class != nil {
		errs = append(errs, checkClass(spec, opts.Class)...)
	}
	if opts.Storages != nil {
		errs = append(errs, checkStorages(spec, namespace, opts)...)
	}
	return errors.Join(errs...)
}

// checkPGSchedules checks the rule of the PostgreSQL provider v1 shares:
// pgBackRest runs one schedule of each backup type per storage, and every
// v1 schedule takes full backups.
func checkPGSchedules(spec *corev1alpha1.InstanceBackupSpec) []error {
	var errs []error
	for _, s := range spec.Storages {
		var enabled []string
		for _, sch := range s.Schedules {
			if sch.Enabled {
				enabled = append(enabled, sch.Name)
			}
		}
		if len(enabled) > 1 {
			errs = append(errs, fmt.Errorf("the schedules %v write full backups to the storage %s; v2 runs one per storage", enabled, s.StorageRef.Name))
		}
	}
	return errs
}

// checkClass checks spec against the limits and PITR parameters schema of
// class.
func checkClass(spec *corev1alpha1.InstanceBackupSpec, class *backupv1alpha1.BackupClass) []error {
	pm := class.Spec.ProviderManaged
	if class.Spec.ExecutionMode != backupv1alpha1.BackupExecutionModeProviderManaged || pm == nil {
		return []error{fmt.Errorf("the BackupClass %s isn't ProviderManaged", class.Name)}
	}
	var errs []error
	if pm.Limits != nil {
		errs = checkLimits(spec, class.Name, pm.Limits)
	}
	for _, s := range spec.Storages {
		if s.PITR == nil || s.PITR.Parameters == nil {
			continue
		}
		if err := pm.PITRParametersSchema.Validate(s.PITR.Parameters); err != nil {
			errs = append(errs, fmt.Errorf("the BackupClass %s refuses the PITR parameters of the storage %s: %s",
				class.Name, s.StorageRef.Name, strings.ReplaceAll(err.Error(), "\n", ": "),
			))
		}
	}
	return errs
}

// checkLimits checks spec against the limits of the BackupClass class, as
// the provider does.
func checkLimits(spec *corev1alpha1.InstanceBackupSpec, class string, l *backupv1alpha1.BackupClassLimits) []error {
	var errs []error
	if l.MaxStorages != nil && len(spec.Storages) > int(*l.MaxStorages) {
		errs = append(errs, fmt.Errorf("the database writes to %d storages; the BackupClass %s allows %d", len(spec.Storages), class, *l.MaxStorages))
	}
	pitr := 0
	for _, s := range spec.Storages {
		if s.PITR != nil && s.PITR.Enabled {
			pitr++
		}
		if l.MaxSchedulesPerStorage != nil && len(s.Schedules) > int(*l.MaxSchedulesPerStorage) {
			errs = append(errs, fmt.Errorf("the storage %s has %d schedules; the BackupClass %s allows %d per storage",
				s.StorageRef.Name, len(s.Schedules), class, *l.MaxSchedulesPerStorage,
			))
		}
	}
	if l.MaxPITREnabledStorages != nil && pitr > int(*l.MaxPITREnabledStorages) {
		errs = append(errs, fmt.Errorf("point-in-time recovery is on for %d storages; the BackupClass %s allows %d", pitr, class, *l.MaxPITREnabledStorages))
	}
	return errs
}

// checkStorages checks that every storage of spec is one of opts.Storages
// and, with opts.Class, one the class can write to.
func checkStorages(spec *corev1alpha1.InstanceBackupSpec, namespace string, opts Options) []error {
	var errs []error
	for _, s := range spec.Storages {
		i := slices.IndexFunc(opts.Storages, func(bs backupv1alpha1.BackupStorage) bool {
			return bs.Namespace == namespace && bs.Name == s.StorageRef.Name
		})
		if i < 0 {
			errs = append(errs, fmt.Errorf("the BackupStorage %s isn't among the converted storages", s.StorageRef.Name))
			continue
		}
		if opts.Class == nil {
			continue
		}
		if c := opts.Class.CanWriteTo(&opts.Storages[i]); !c.Compatible {
			errs = append(errs, fmt.Errorf("the BackupStorage %s: %s: %s", s.StorageRef.Name, c.Reason, c.Message))
		}
	}
	return errs
}
