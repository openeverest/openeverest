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

// Package plan builds the plan of a migration: the v2 objects it creates,
// GitOps-ready, what it does with each database and with v1's objects, and
// the lockfile that freezes the charts it installs. It reads the cluster
// and the chosen charts, and changes nothing; the caller writes the result
// to the work directory.
package plan

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/backup"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/monitoring"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// Input is what Build plans from.
type Input struct {
	Cluster report.Cluster
	Tool    version.Info
	Now     time.Time
	// Workdir is the work directory, whose charts/ keeps the charts.
	Workdir string
	// SystemNamespace is the namespace v1 is installed in.
	SystemNamespace string
	Inventory       *inventory.Inventory
	Releases        *helmx.V1Releases
	// Selection is the choice of provider releases, as assess made it.
	Selection *providers.Result
	// Charts reads the charts of the releases chosen.
	Charts providers.ChartSource
	Core   CoreChart
	// Ignore are the blockers --ignore-blocker ignores.
	Ignore []assess.Code
}

// Result is the plan, and the lockfile that freezes its charts.
type Result struct {
	Plan    *planfile.Plan
	Lock    *planfile.Lock
	Summary planfile.Summary
	// Survey is the ledger plan read, from which the actions come.
	Survey *ledger.Survey
}

// Build plans the migration of in.
func Build(ctx context.Context, c client.Reader, in Input) (*Result, error) {
	b := &builder{c: c, in: in, plan: &planfile.Plan{}, providers: make(map[inventory.Engine]*extension)}
	steps := []func(context.Context) error{
		b.charts, b.storages, b.monitoring, b.databases, b.platform, b.ledger, b.lock,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return nil, err
		}
	}
	return &Result{Plan: b.plan, Lock: b.lockfile, Summary: b.summary(), Survey: b.survey}, nil
}

// Write writes res to workdir: the plan directory, then the lockfile with
// the plan's hash.
func Write(workdir string, res *Result) error {
	hash, err := planfile.WritePlan(workdir, res.Plan)
	if err != nil {
		return err
	}
	res.Lock.PlanSHA256 = hash
	return planfile.WriteLock(workdir, res.Lock)
}

// extension is a chosen chart, and what it installs.
type extension struct {
	lock    planfile.ChartLock
	classes *classes
}

type builder struct {
	c    client.Reader
	in   Input
	plan *planfile.Plan

	core      planfile.ChartLock
	providers map[inventory.Engine]*extension
	pmm       *extension
	// storages are the v2 BackupStorages, by namespace.
	backupStorages map[string][]backupv1.BackupStorage
	monitored      *monitoring.Result
	// unmonitored are the databases migrated without their monitoring, by
	// key, and why: pmm2 for a PMM 2 server, else no monitoring-pmm
	// release.
	unmonitored map[string]string
	instances   map[string]*oecorev1.Instance
	notes       []planfile.Note
	survey      *ledger.Survey
	serverTLS   string
	lockfile    *planfile.Lock
}

// engineExtension maps the engines of v1 to the provider extensions.
//
//nolint:gochecknoglobals // immutable lookup table
var engineExtension = map[inventory.Engine]providers.Extension{
	inventory.EnginePXC:        providers.PXC,
	inventory.EnginePSMDB:      providers.PSMDB,
	inventory.EnginePostgreSQL: providers.PostgreSQL,
}

// charts keeps the core chart and the chosen charts in the work directory,
// and reads what each installs.
func (b *builder) charts(ctx context.Context) error {
	var err error
	if b.core, err = coreChart(ctx, b.in.Workdir, b.in.Core); err != nil {
		return err
	}
	b.core.Release = b.in.SystemNamespace
	used := make(map[inventory.Engine]bool)
	for _, db := range b.in.Inventory.Databases {
		used[db.Engine] = true
	}
	monitored, err := b.pmm2()
	if err != nil {
		return err
	}
	for _, e := range inventory.Engines() {
		if !used[e] {
			continue
		}
		ext, err := b.extension(ctx, engineExtension[e])
		if err != nil {
			return err
		}
		if ext.classes.Provider == nil {
			return fmt.Errorf("chart %s %s installs no Provider", ext.lock.Chart, ext.lock.Version)
		}
		if len(ext.classes.BackupClasses) == 0 {
			return fmt.Errorf("chart %s %s installs no BackupClass, which the backups of the databases need",
				ext.lock.Chart, ext.lock.Version,
			)
		}
		if want, ok := names.ProviderName(string(e)); ok && ext.classes.Provider.Name != want {
			return fmt.Errorf("chart %s %s installs the Provider %s, not %s, its name in OpenEverest 2: every Instance names its "+
				"Provider, and adopt would leave the %s databases on a name that GA drops; choose a release of %s that installs %s",
				ext.lock.Chart, ext.lock.Version, ext.classes.Provider.Name, want, e, ext.lock.Chart, want,
			)
		}
		ext.lock.ProviderName = ext.classes.Provider.Name
		b.providers[e] = ext
	}
	if !monitored {
		return nil
	}
	return b.monitoringRelease(ctx)
}

// monitoringRelease keeps the chart of monitoring-pmm and reads its
// classes, or, when no release qualifies and that is ignored, records that
// the monitored databases are migrated without monitoring.
func (b *builder) monitoringRelease(ctx context.Context) error {
	var err error
	if sel := b.selection(providers.PMM); sel == nil || sel.Chosen == nil {
		if !slices.Contains(b.in.Ignore, assess.NoMonitoringRelease) {
			return fmt.Errorf("%w: no release of monitoring-pmm can take the monitoring of the databases over; "+
				"pass --ignore-blocker=%s to migrate them without monitoring", report.ErrBlocked, assess.NoMonitoringRelease,
			)
		}
		for _, db := range b.in.Inventory.Databases {
			if _, ok := b.unmonitored[db.Key()]; !ok && db.MonitoringConfigName != "" {
				b.unmonitored[db.Key()] = string(assess.NoMonitoringRelease)
			}
		}
		return nil
	}
	b.pmm, err = b.extension(ctx, providers.PMM)
	if err != nil {
		return err
	}
	if len(b.pmm.classes.MonitoringClasses) == 0 {
		return fmt.Errorf("chart %s %s installs no MonitoringClass", b.pmm.lock.Chart, b.pmm.lock.Version)
	}
	return nil
}

func (b *builder) selection(e providers.Extension) *providers.Selection {
	if b.in.Selection == nil {
		return nil
	}
	return b.in.Selection.Selection(e)
}

// extension keeps the chart chosen for e in the work directory and reads
// what it installs.
func (b *builder) extension(ctx context.Context, e providers.Extension) (*extension, error) {
	sel := b.selection(e)
	if sel == nil || sel.Chosen == nil {
		return nil, fmt.Errorf("%w: no release of %s was chosen", report.ErrBlocked, e)
	}
	r := sel.Chosen
	ch, err := b.in.Charts.Chart(ctx, r.Chart, r.Version, r.Digest)
	if err != nil {
		return nil, err
	}
	name := path.Base(r.Chart)
	lock := planfile.ChartLock{
		Extension: string(e), Release: name, Chart: r.Chart, Version: r.Version, IndexDigest: r.Digest,
		File: planfile.ChartFile(name, r.Version), OperatorVersion: r.OperatorVersion, ContractVersion: r.ContractVersion,
	}
	if err := saveChart(b.in.Workdir, &lock, ch); err != nil {
		return nil, err
	}
	cl, err := renderClasses(ch, name, b.in.SystemNamespace)
	if err != nil {
		return nil, err
	}
	return &extension{lock: lock, classes: cl}, nil
}

// storages converts v1's BackupStorages, those of the DB namespaces.
func (b *builder) storages(ctx context.Context) error {
	var objs []*unstructured.Unstructured
	var secrets []metav1.Object
	for _, ns := range b.in.Inventory.DBNamespaces {
		list, err := kube.List(ctx, b.c, inventory.BackupStorageGVK(), ns)
		if err != nil {
			return err
		}
		for i := range list {
			bs := &list[i]
			typ, _, _ := unstructured.NestedString(bs.Object, "spec", "type")
			if typ == inventory.BackupStorageTypeAzure && !b.storageUsed(bs.GetNamespace(), bs.GetName()) {
				continue
			}
			objs = append(objs, bs)
			name, _, _ := unstructured.NestedString(bs.Object, "spec", "credentialsSecretName")
			if name == "" {
				continue
			}
			m := &metav1.PartialObjectMetadata{}
			m.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
			err := b.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, m)
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("get the metadata of Secret %s/%s: %w", ns, name, err)
			}
			secrets = append(secrets, m)
		}
	}
	res, err := backup.ConvertStorages(objs, secrets) //nolint:contextcheck // checks offline
	if err != nil {
		return err
	}
	b.backupStorages = make(map[string][]backupv1.BackupStorage)
	for i := range res.Storages {
		s := res.Storages[i]
		b.backupStorages[s.Namespace] = append(b.backupStorages[s.Namespace], s)
		u, err := toUnstructured(&s, backupv1.GroupVersion.String(), "BackupStorage")
		if err != nil {
			return err
		}
		b.plan.BackupStorages = append(b.plan.BackupStorages, u)
	}
	b.plan.Secrets.Changes = res.Secrets
	b.notes = append(b.notes, notes(res.Dropped, "dropped")...)
	b.notes = append(b.notes, notes(res.Changed, "changed")...)
	return nil
}

// storageUsed reports whether a database of namespace writes to the
// storage name.
func (b *builder) storageUsed(namespace, name string) bool {
	for _, db := range b.in.Inventory.Databases {
		if db.Namespace != namespace {
			continue
		}
		if db.Backup.PITR.BackupStorageName == name || slices.ContainsFunc(db.Backup.Schedules, func(s inventory.BackupSchedule) bool {
			return s.BackupStorageName == name
		}) {
			return true
		}
	}
	return false
}

// pmm2 records the databases monitored by a PMM 2 server, which are
// migrated without monitoring when PMM2Monitoring is ignored, and reports
// whether any other database is monitored.
func (b *builder) pmm2() (bool, error) {
	b.unmonitored = make(map[string]string)
	monitored := false
	for i := range b.in.Inventory.Databases {
		db := &b.in.Inventory.Databases[i]
		switch {
		case db.MonitoringConfigName == "":
		case assess.PMM2Monitored(b.in.Inventory, db):
			if !slices.Contains(b.in.Ignore, assess.PMM2Monitoring) {
				return false, fmt.Errorf("%w: %s is monitored by a PMM 2 server, and v2 supports PMM 3 only; "+
					"pass --ignore-blocker=%s to migrate it without monitoring", report.ErrBlocked, db.Key(), assess.PMM2Monitoring,
				)
			}
			b.unmonitored[db.Key()] = string(assess.PMM2Monitoring)
		default:
			monitored = true
		}
	}
	return monitored, nil
}

// monitoring converts v1's MonitoringConfigs, or drops the monitoring of
// the databases when no monitoring-pmm release qualifies and that is
// ignored.
func (b *builder) monitoring(ctx context.Context) error {
	var monitored []*inventory.Database
	for i := range b.in.Inventory.Databases {
		db := &b.in.Inventory.Databases[i]
		if _, dropped := b.unmonitored[db.Key()]; !dropped && db.MonitoringConfigName != "" {
			monitored = append(monitored, db)
		}
	}
	if len(monitored) == 0 || b.pmm == nil {
		// The plan of each database monitored says its monitoring is
		// dropped. A MonitoringConfig only they use isn't converted.
		return nil
	}
	var configs []*unstructured.Unstructured
	for _, ns := range b.in.Inventory.DBNamespaces {
		list, err := kube.List(ctx, b.c, inventory.MonitoringConfigGVK(), ns)
		if err != nil {
			return err
		}
		for i := range list {
			configs = append(configs, &list[i])
		}
	}
	opts := monitoring.Options{Class: monitoringClass(b.pmm.classes.MonitoringClasses)}
	res, err := monitoring.Convert(configs, monitored, opts) //nolint:contextcheck // checks offline
	if err != nil {
		return err
	}
	b.monitored = res
	for i := range res.Destinations {
		u, err := toUnstructured(&res.Destinations[i], monitoringv1.GroupVersion.String(), "MonitoringDestination")
		if err != nil {
			return err
		}
		b.plan.MonitoringDestinations = append(b.plan.MonitoringDestinations, u)
	}
	if err := b.tokenCopies(ctx, res.TokenCopies); err != nil {
		return err
	}
	b.notes = append(b.notes, notes(res.Dropped, "dropped")...)
	b.notes = append(b.notes, notes(res.Changed, "changed")...)
	return nil
}

// tokenCopies plans the copies of the PMM API keys as tokens, with the
// hash of their sources, and blocks on a source without the key.
func (b *builder) tokenCopies(ctx context.Context, copies []monitoring.TokenCopy) error {
	var missing []error
	for _, tc := range copies {
		sum, err := secretKeySHA256(ctx, b.c, tc.Namespace, tc.Source, tc.SourceKey)
		if err != nil {
			return err
		}
		if sum == "" {
			missing = append(missing, fmt.Errorf("the Secret %s/%s, the credentials of a MonitoringConfig, has no key %s: "+
				"put the PMM API key in it, or point the MonitoringConfig to the Secret that holds it", tc.Namespace, tc.Source, tc.SourceKey,
			))
			continue
		}
		b.plan.Secrets.TokenCopies = append(b.plan.Secrets.TokenCopies, planfile.TokenCopy{
			Namespace: tc.Namespace, Source: tc.Source, SourceKey: tc.SourceKey, Target: tc.Target, TargetKey: tc.TargetKey,
			SourceSHA256: sum, Labels: tc.Labels,
		})
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: v2 needs what these Secrets miss:\n%w", report.ErrBlocked, errors.Join(missing...))
	}
	return nil
}

// monitoringClass returns the pmm class of a monitoring-pmm chart, or its
// first class.
func monitoringClass(cs []*monitoringv1.MonitoringClass) *monitoringv1.MonitoringClass {
	for _, c := range cs {
		if c.Name == monitoring.DefaultClassName {
			return c
		}
	}
	slices.SortFunc(cs, func(a, b *monitoringv1.MonitoringClass) int { return cmp.Compare(a.Name, b.Name) })
	return cs[0]
}

// databases converts each database into its Instance, and plans its
// adoption.
func (b *builder) databases(ctx context.Context) error {
	b.instances = make(map[string]*oecorev1.Instance)
	var errs, blocked []error
	for i := range b.in.Inventory.Databases {
		db := &b.in.Inventory.Databases[i]
		err := b.database(ctx, db)
		var ce *conversionError
		switch {
		case errors.As(err, &ce):
			blocked = append(blocked, ce.err)
		case err != nil:
			errs = append(errs, err)
		}
	}
	if len(blocked) > 0 {
		errs = append(errs, fmt.Errorf("%w: v2 can't take over these databases as they are:\n%w", report.ErrBlocked, errors.Join(blocked...)))
	}
	return errors.Join(errs...)
}

// conversionError is a database the providers can't take over as it is,
// which the user fixes in v1.
type conversionError struct{ err error }

func (e *conversionError) Error() string { return e.err.Error() }
func (e *conversionError) Unwrap() error { return e.err }

func (b *builder) database(ctx context.Context, db *inventory.Database) error {
	ext := b.providers[db.Engine]
	if ext == nil {
		return fmt.Errorf("no provider for %s, of engine %s", db.Key(), db.Engine)
	}
	in := instance.Input{Database: db, Provider: ext.classes.Provider}
	var err error
	if in.LoadBalancerConfig, err = clusterObject(ctx, b.c, "LoadBalancerConfig", db.Proxy.LoadBalancerConfigName); err != nil {
		return err
	}
	if in.PodSchedulingPolicy, err = clusterObject(ctx, b.c, "PodSchedulingPolicy", db.PodSchedulingPolicyName); err != nil {
		return err
	}
	res, err := instance.Convert(in)
	if err != nil {
		return &conversionError{err}
	}
	inst := res.Instance
	class := backupClass(ext.classes.BackupClasses)
	if db.Object != nil {
		opts := backup.Options{Class: class, Storages: b.backupStorages[db.Namespace]}
		bres, err := backup.ConvertInstanceBackup(db.Object, opts) //nolint:contextcheck // checks offline
		if err != nil {
			return &conversionError{fmt.Errorf("convert the backups of %s: %w", db.Key(), err)}
		}
		inst.Spec.Backup = bres.Backup
		res.Dropped = append(res.Dropped, convertNotes[instance.Note](bres.Dropped)...)
		res.Changed = append(res.Changed, convertNotes[instance.Note](bres.Changed)...)
	}
	if b.monitored != nil {
		inst.Spec.Monitoring = b.monitored.Instances[db.Key()]
	}
	b.instances[db.Key()] = inst
	u, err := toUnstructured(inst, oecorev1.GroupVersion.String(), "Instance")
	if err != nil {
		return err
	}
	b.plan.Instances = append(b.plan.Instances, u)
	dp, err := databasePlan(ctx, b.c, db, inst, ext.lock.Version, b.in.Inventory, b.convertedStorages(db.Namespace))
	if err != nil {
		return err
	}
	if dp.SecretCopies, err = b.secretCopies(ctx, res.SecretCopies); err != nil {
		return err
	}
	dp.Dropped = convertNotes[planfile.Note](res.Dropped)
	dp.Changed = convertNotes[planfile.Note](res.Changed)
	dp.Dropped = append(dp.Dropped, b.droppedMonitoring(db)...)
	b.plan.Databases = append(b.plan.Databases, dp)
	return nil
}

// convertedStorages returns the names of the BackupStorages of namespace
// the migration converts.
func (b *builder) convertedStorages(namespace string) []string {
	out := make([]string, 0, len(b.backupStorages[namespace]))
	for _, s := range b.backupStorages[namespace] {
		out = append(out, s.Name)
	}
	return out
}

// droppedMonitoring returns the note that db is upgraded without its
// monitoring: its PMM server is PMM 2, or no release of monitoring-pmm
// takes it over.
func (b *builder) droppedMonitoring(db *inventory.Database) []planfile.Note {
	why, ok := b.unmonitored[db.Key()]
	if !ok {
		return nil
	}
	drop := monitoring.Drop
	if why == string(assess.PMM2Monitoring) {
		drop = monitoring.DropPMM2
	}
	notes := drop([]*inventory.Database{db})
	out := make([]planfile.Note, len(notes))
	for i, n := range notes {
		out[i] = planfile.Note(n)
	}
	return out
}

// secretCopies plans the Secret copies of a database, with the hash of
// their sources.
func (b *builder) secretCopies(ctx context.Context, copies []instance.SecretCopy) ([]planfile.SecretCopy, error) {
	out := make([]planfile.SecretCopy, 0, len(copies))
	var missing []error
	for _, sc := range copies {
		sum, err := secretSHA256(ctx, b.c, sc.Namespace, sc.Source)
		if err != nil {
			return nil, err
		}
		if sum == "" {
			missing = append(missing, fmt.Errorf("the Secret %s/%s, which holds %s, doesn't exist: create it, or point the database to the Secret that does",
				sc.Namespace, sc.Source, sc.Holds,
			))
			continue
		}
		out = append(out, planfile.SecretCopy{SecretCopy: sc, SourceSHA256: sum})
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: v2 needs these Secrets:\n%w", report.ErrBlocked, errors.Join(missing...))
	}
	return out, nil
}

// backupClass returns the BackupClass of a provider chart, the first by
// name when it has several.
func backupClass(cs []*backupv1.BackupClass) *backupv1.BackupClass {
	if len(cs) == 0 {
		return nil
	}
	slices.SortFunc(cs, func(a, b *backupv1.BackupClass) int { return cmp.Compare(a.Name, b.Name) })
	return cs[0]
}

// clusterObject returns v1's cluster-scoped object of kind named name, nil
// when name is "".
func clusterObject(ctx context.Context, c client.Reader, kind, name string) (*unstructured.Unstructured, error) {
	if name == "" {
		return nil, nil //nolint:nilnil // none named
	}
	u, err := kube.Get(ctx, c, inventory.DatabaseClusterGVK().GroupVersion().WithKind(kind), "", name)
	if err != nil {
		return nil, fmt.Errorf("get %s %s: %w", kind, name, err)
	}
	return u, nil
}

// platform converts the accounts, settings and RBAC of v1.
func (b *builder) platform(ctx context.Context) error {
	ns := b.in.SystemNamespace
	in := platform.Input{Namespace: ns, Providers: make(map[inventory.Engine]string)}
	for e, ext := range b.providers {
		in.Providers[e] = ext.lock.ProviderName
	}
	tls, err := ledger.ServerTLSSecret(ctx, b.c, b.in.Releases)
	if err != nil {
		return err
	}
	b.serverTLS = tls
	var namespace corev1.Namespace
	if err := b.c.Get(ctx, client.ObjectKey{Name: ns}, &namespace); err != nil {
		return fmt.Errorf("get the Namespace %s: %w", ns, err)
	}
	in.NamespaceUID = namespace.UID
	secrets := []struct {
		name string
		into **corev1.Secret
	}{
		{names.V1(names.Accounts), &in.Accounts}, {names.V1(names.JWT), &in.JWT}, {names.V1(names.Blocklist), &in.Blocklist}, {tls, &in.ServerTLS},
	}
	for _, s := range secrets {
		if s.name == "" {
			continue
		}
		var secret corev1.Secret
		if err := b.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: s.name}, &secret); err == nil {
			*s.into = &secret
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get Secret %s/%s: %w", ns, s.name, err)
		}
	}
	for _, cm := range []struct {
		name string
		into **corev1.ConfigMap
	}{{names.V1(names.Settings), &in.Settings}, {names.V1(names.RBAC), &in.RBAC}} {
		var obj corev1.ConfigMap
		if err := b.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: cm.name}, &obj); err == nil {
			*cm.into = &obj
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get ConfigMap %s/%s: %w", ns, cm.name, err)
		}
	}
	res, err := platform.Convert(ctx, in)
	if err != nil {
		return err
	}
	for _, cm := range res.ConfigMaps {
		u, err := toUnstructured(cm, "v1", "ConfigMap")
		if err != nil {
			return err
		}
		b.plan.PlatformConfigMaps = append(b.plan.PlatformConfigMaps, u)
	}
	b.notes = append(b.notes, notes(res.Dropped, "dropped")...)
	b.notes = append(b.notes, notes(res.Changed, "changed")...)
	values, err := b.valueNotes(ctx)
	if err != nil {
		return err
	}
	b.notes = append(b.notes, values...)
	return nil
}

// valueNotes returns a note for each value of the main v1 release that
// switch doesn't carry over to the core chart, or that the migrated install
// uses differently, as switch prints them, so that the user hears of them
// before anything changes.
func (b *builder) valueNotes(ctx context.Context) ([]planfile.Note, error) {
	if b.in.Releases == nil {
		return nil, nil
	}
	ref := b.in.Releases.Main.Secret
	var s corev1.Secret
	if err := b.c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, &s); err != nil {
		return nil, fmt.Errorf("get the record of the v1 release: %w", err)
	}
	rel, err := helmx.ReleaseFromRecord(&s)
	if err != nil {
		return nil, err
	}
	release := b.in.Releases.Main.Namespace + "/" + b.in.Releases.Main.Name
	return append(notes(platform.DroppedValues(release, rel.Config), "dropped"),
		notes(platform.ChangedValues(release, rel.Config), "changed")...), nil
}

// ledger reads the v1 objects the migration acts on, and lists the
// actions of switch and finalize.
func (b *builder) ledger(ctx context.Context) error {
	s, err := ledger.Build(ctx, b.c, ledger.Input{
		SystemNamespace: b.in.SystemNamespace, Releases: b.in.Releases, Inventory: b.in.Inventory,
	})
	if err != nil {
		return err
	}
	b.survey = s
	core := b.core
	b.plan.Actions = ledger.Actions(ledger.ActionsInput{
		Survey: s, Plan: b.plan, Core: &core, Extensions: b.extensions(),
		SystemNamespace: b.in.SystemNamespace, DBNamespaces: b.in.Inventory.DBNamespaces, ServerTLSSecret: b.serverTLS,
	})
	return nil
}

// extensions returns the locks of the chosen charts, in install order.
func (b *builder) extensions() []planfile.ChartLock {
	var out []planfile.ChartLock
	for _, e := range inventory.Engines() {
		if ext := b.providers[e]; ext != nil {
			out = append(out, ext.lock)
		}
	}
	if b.pmm != nil {
		out = append(out, b.pmm.lock)
	}
	return out
}

// lock freezes the charts and the v1 releases.
func (b *builder) lock(context.Context) error {
	l := &planfile.Lock{
		SchemaVersion: planfile.LockSchemaVersion, Cluster: b.in.Cluster, Tool: b.in.Tool, CreatedAt: b.in.Now.UTC(),
		Core: b.core, Extensions: b.extensions(),
		V1: planfile.V1Lock{
			DBNamespaces: slices.Clone(b.in.Inventory.DBNamespaces), OLMInstalledByV1: b.survey.OLMInstalledByV1,
		},
	}
	if l.Extensions == nil {
		l.Extensions = []planfile.ChartLock{}
	}
	if b.in.Releases != nil {
		l.V1.Version = b.in.Releases.Main.AppVersion
		for _, r := range b.in.Releases.All() {
			l.V1.Releases = append(l.V1.Releases, planfile.V1Release{
				Name: r.Name, Namespace: r.Namespace, Revision: r.Revision, Chart: r.Chart, Version: r.Version, Record: r.Secret,
			})
		}
	}
	b.lockfile = l
	return nil
}

// summary is the payload of plan's report.
func (b *builder) summary() planfile.Summary {
	s := planfile.Summary{
		Databases: len(b.plan.Databases), Actions: len(b.plan.Actions), Notes: b.notes, PerDatabase: b.plan.Databases,
	}
	for _, d := range b.plan.Databases {
		if d.Restarts.Pods > 0 {
			s.Restarts++
		}
	}
	return s
}

// toUnstructured returns obj as unstructured, GitOps-ready: with its kind,
// without status or server-set metadata.
func toUnstructured(obj runtime.Object, apiVersion, kind string) (*unstructured.Unstructured, error) {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", kind, err)
	}
	u := &unstructured.Unstructured{Object: m}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	delete(u.Object, "status")
	for _, f := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "ownerReferences"} {
		unstructured.RemoveNestedField(u.Object, "metadata", f)
	}
	return u, nil
}

// notes maps the notes of a converter, adding how it handled them to the
// message.
func notes[N ~struct {
	Object  string `json:"object"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}](in []N, how string) []planfile.Note {
	out := make([]planfile.Note, len(in))
	for i, n := range in {
		p := planfile.Note(n)
		p.Message = how + ": " + p.Message
		out[i] = p
	}
	return out
}

// convertNotes converts the notes of one converter to another's type.
func convertNotes[T, N ~struct {
	Object  string `json:"object"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}](in []N) []T {
	out := make([]T, len(in))
	for i, n := range in {
		out[i] = T(n)
	}
	return out
}

// secretSHA256 returns the hash of the data of the Secret name of
// namespace: of its sorted keys and values. It returns "" when the Secret
// doesn't exist; an existing Secret's hash is never "".
func secretSHA256(ctx context.Context, c client.Reader, namespace, name string) (string, error) {
	var s corev1.Secret
	err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &s)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get Secret %s/%s: %w", namespace, name, err)
	}
	return DataSHA256(s.Data), nil
}

// secretKeySHA256 returns the hash of key of the Secret name of
// namespace, "" when either doesn't exist.
func secretKeySHA256(ctx context.Context, c client.Reader, namespace, name, key string) (string, error) {
	var s corev1.Secret
	err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &s)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get Secret %s/%s: %w", namespace, name, err)
	}
	v, ok := s.Data[key]
	if !ok {
		return "", nil
	}
	sum := sha256.Sum256(v)
	return hex.EncodeToString(sum[:]), nil
}

// DataSHA256 returns the hash of the data of a Secret: of its sorted keys
// and values.
func DataSHA256(data map[string][]byte) string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%s\x00%d\x00", k, len(data[k]))
		h.Write(data[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}
