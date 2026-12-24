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

package planfile

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/backup"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// Directories and files of the plan directory.
const (
	InstancesDir              = "instances"
	BackupStoragesDir         = "backupstorages"
	MonitoringDestinationsDir = "monitoringdestinations"
	PlatformConfigMapsDir     = "platform/configmaps"
	DatabasesDir              = "databases"
	SecretsFile               = "secrets.json"
	ActionsFile               = "actions.json"
)

// Plan is the plan directory: the v2 objects the migration creates, GitOps
// ready, and what each phase does.
type Plan struct {
	// Instances are the Instances adopt creates, one per database.
	Instances []*unstructured.Unstructured
	// BackupStorages and MonitoringDestinations are those switch creates.
	BackupStorages         []*unstructured.Unstructured
	MonitoringDestinations []*unstructured.Unstructured
	// PlatformConfigMaps are everest-rbac and everest-settings, translated
	// for v2. The platform Secrets aren't in the plan: they are in the
	// export.
	PlatformConfigMaps []*unstructured.Unstructured
	Secrets            Secrets
	Databases          []DatabasePlan
	// Actions are what switch and finalize delete or patch, in order: the
	// stand-in for a dry run of those phases.
	Actions []Action
}

// Secrets is what the migration does with Secrets: names and hashes, never
// values. The Secrets adopt copies for the providers are in the plan of their
// database.
type Secrets struct {
	// Changes are the changes switch makes to backup credentials Secrets.
	Changes []SecretChange `json:"changes,omitempty"`
	// TokenCopies are the monitoring tokens switch copies.
	TokenCopies []TokenCopy `json:"tokenCopies,omitempty"`
}

// SecretCopy is a Secret adopt copies, as the conversion of the database
// plans it, with the hash of its source. It never replaces a Secret with
// other data: adopt fails instead.
type SecretCopy struct {
	instance.SecretCopy

	// SourceSHA256 is the hash of the source's data when plan ran.
	SourceSHA256 string `json:"sourceSha256,omitempty"`
}

// SecretChange is a change to a backup credentials Secret, as the
// conversion of the backup storages plans it.
type SecretChange = backup.SecretChange

// TokenCopy is a monitoring credential copied into a v2 Secret, e.g. a
// PMM API key into the token key.
type TokenCopy struct {
	Namespace    string `json:"namespace"`
	Source       string `json:"source"`
	SourceKey    string `json:"sourceKey"`
	Target       string `json:"target"`
	TargetKey    string `json:"targetKey"`
	SourceSHA256 string `json:"sourceSha256,omitempty"`
	// Labels are the labels of Target, which make it a credentials Secret
	// of the destination's class.
	Labels map[string]string `json:"labels,omitempty"`
}

// DatabasePlan is what the migration does with one database.
type DatabasePlan struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Engine    string `json:"engine"`
	// Instance is the path of the database's Instance in the plan
	// directory.
	Instance string `json:"instance"`
	// Handover are the objects adopt has the Instance control: the
	// Percona custom resource, for every Percona engine.
	Handover []kube.ObjRef `json:"handover"`
	// StripPaths are the JSON pointers adopt removes from the custom
	// resource, in the patch that hands it over: v1's fields that the
	// provider doesn't render for the Instance. It never lists a field the
	// provider renders, which adopt would remove and the provider add
	// again, rolling the database twice.
	StripPaths []string `json:"stripPaths,omitempty"`
	// SecretCopies are the Secrets adopt copies for the provider of the
	// database.
	SecretCopies []SecretCopy `json:"secretCopies,omitempty"`
	// InitImagePin is the init image switch pins, nil for none.
	InitImagePin *PinPlan      `json:"initImagePin,omitempty"`
	Restarts     RestartImpact `json:"restarts"`
	Backup       *BackupPlan   `json:"backup,omitempty"`
	// PITR is what adoption does to the database's point-in-time
	// recovery, nil when v1 has none.
	PITR *PITRPlan `json:"pitr,omitempty"`
	// Dropped are the v1 settings v2 doesn't carry over, Changed those it
	// carries over differently.
	Dropped []Note `json:"dropped,omitempty"`
	Changed []Note `json:"changed,omitempty"`
}

// Key returns namespace/name.
func (d DatabasePlan) Key() string { return d.Namespace + "/" + d.Name }

// PinPlan is an init image switch pins on a custom resource.
type PinPlan struct {
	// Field is the JSON pointer of the field, e.g. /spec/initImage.
	Field string `json:"field"`
	Image string `json:"image"`
}

// PITRPlan is what adoption does to a database's point-in-time recovery.
// v2 streams the logs to a path of its own, from its first full backup
// on: v2 recovers to no point before the handover, and to none between the
// handover and the end of that backup. v1's backups and logs stay where v1
// wrote them.
type PITRPlan struct {
	// Storage is the storage v1 streams the database's logs to.
	Storage string `json:"storage"`
	// LastBackupSeconds is how long v1's last successful backup of the
	// database took, which v2's first full backup takes about as long as;
	// 0 when unknown.
	LastBackupSeconds int64 `json:"lastBackupSeconds,omitempty"`
}

// Window describes how long the database has no point to recover to after
// its handover: the roll adoption makes, then v2's first full backup,
// which takes about as long as v1's last one did.
func (p *PITRPlan) Window() string {
	w := "until v2's first full backup completes, after the adoption has rolled the database's pods " +
		"(a few minutes, up to about 20 for PXC)"
	if p.LastBackupSeconds <= 0 {
		return w
	}
	return w + " and the backup has run, about " + (time.Duration(p.LastBackupSeconds) * time.Second).String() + " as v1's last one did"
}

// RestartImpact is what adoption restarts.
type RestartImpact struct {
	Replicas int `json:"replicas"`
	// Pods are the pods that roll, e.g. 3 of the engine and 2 of the
	// proxy.
	Pods int `json:"pods"`
	// Reasons say why they roll, e.g. "pod labels change".
	Reasons []string `json:"reasons,omitempty"`
	// SingleReplica means the roll is a brief outage.
	SingleReplica bool `json:"singleReplica,omitempty"`
}

// BackupPlan is the backups adopt takes and converts.
type BackupPlan struct {
	// Storages are the v2 BackupStorages to back up to after adoption.
	Storages []string `json:"storages,omitempty"`
	// Converts are the BackupStorages whose v1 backups of the database
	// adopt converts: each DatabaseClusterBackup of the database in them
	// that succeeded becomes a Backup of the same data. Nothing else in
	// them is brought over.
	Converts []string `json:"converts,omitempty"`
}

// Note is a remark about a v1 setting, as the converters make them.
type Note struct {
	// Object is the kind and namespace/name of the v1 object.
	Object string `json:"object"`
	// Field is a JSON path in Object, "" if the note isn't about one field.
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// Verb is what an action does.
type Verb string

// The verbs of actions.
const (
	VerbDelete  Verb = "delete"
	VerbPatch   Verb = "patch"
	VerbScale   Verb = "scale"
	VerbStrip   Verb = "strip"
	VerbCreate  Verb = "create"
	VerbInstall Verb = "install"
	// VerbKeep is an object of v1 a phase deliberately leaves in place,
	// e.g. a CRD of v1's release, whose deletion would delete every
	// DatabaseCluster.
	VerbKeep Verb = "keep"
)

// Action is one change switch or finalize makes.
type Action struct {
	Phase  string      `json:"phase"`
	Step   string      `json:"step"`
	Verb   Verb        `json:"verb"`
	Object kube.ObjRef `json:"object"`
	// Why says why, e.g. "rendered by the v1 release everest-system".
	Why string `json:"why,omitempty"`
}

// Summary is the payload of plan's report, plan.json.
type Summary struct {
	Databases int `json:"databases"`
	// Restarts is how many databases adoption restarts pods of.
	Restarts int    `json:"restarts"`
	Actions  int    `json:"actions"`
	Notes    []Note `json:"notes,omitempty"`
	// PerDatabase is the impact of the migration on each database.
	PerDatabase []DatabasePlan `json:"perDatabase,omitempty"`
}

// objectPath returns the path in the plan directory of obj, in dir: in a
// directory per namespace unless flat.
func objectPath(dir string, obj *unstructured.Unstructured, flat bool) string {
	if flat || obj.GetNamespace() == "" {
		return path.Join(dir, obj.GetName()+".yaml")
	}
	return path.Join(dir, obj.GetNamespace(), obj.GetName()+".yaml")
}

// InstancePath returns the path of the Instance of namespace/name in the
// plan directory.
func InstancePath(namespace, name string) string {
	return path.Join(InstancesDir, namespace, name+".yaml")
}

// WritePlan writes p as the plan directory of workdir, replacing any, in
// one step. It returns the hash of the directory written.
func WritePlan(workdir string, p *Plan) (string, error) {
	files, err := p.files()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(workdir, state.DirMode); err != nil {
		return "", fmt.Errorf("create the work directory: %w", err)
	}
	tmp, err := os.MkdirTemp(workdir, PlanDir+".*")
	if err != nil {
		return "", fmt.Errorf("write the plan: %w", err)
	}
	defer os.RemoveAll(tmp) //nolint:errcheck // gone once renamed.
	for name, data := range files {
		if err := state.WriteFile(filepath.Join(tmp, filepath.FromSlash(name)), data); err != nil {
			return "", fmt.Errorf("write the plan: %w", err)
		}
	}
	dir := filepath.Join(workdir, PlanDir)
	old := dir + ".old"
	_ = os.RemoveAll(old)
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("replace the plan: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		return "", fmt.Errorf("replace the plan: %w", err)
	}
	_ = os.RemoveAll(old)
	return hashFiles(files), nil
}

// files returns the files of the plan directory, by slash-separated path.
func (p *Plan) files() (map[string][]byte, error) {
	files := make(map[string][]byte)
	addObjects := func(dir string, objs []*unstructured.Unstructured, flat bool) error {
		for _, obj := range objs {
			b, err := yaml.Marshal(obj.Object)
			if err != nil {
				return fmt.Errorf("encode %s %s: %w", obj.GetKind(), obj.GetName(), err)
			}
			name := objectPath(dir, obj, flat)
			if _, dup := files[name]; dup {
				return fmt.Errorf("two objects of the plan are %s", name)
			}
			files[name] = b
		}
		return nil
	}
	addJSON := func(name string, v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return fmt.Errorf("encode %s: %w", name, err)
		}
		files[name] = append(b, '\n')
		return nil
	}
	for _, d := range []struct {
		dir  string
		objs []*unstructured.Unstructured
		// flat is set for the platform objects, all in the system
		// namespace.
		flat bool
	}{
		{InstancesDir, p.Instances, false},
		{BackupStoragesDir, p.BackupStorages, false},
		{MonitoringDestinationsDir, p.MonitoringDestinations, false},
		{PlatformConfigMapsDir, p.PlatformConfigMaps, true},
	} {
		if err := addObjects(d.dir, d.objs, d.flat); err != nil {
			return nil, err
		}
	}
	if err := addJSON(SecretsFile, p.Secrets); err != nil {
		return nil, err
	}
	for _, db := range p.Databases {
		if err := addJSON(path.Join(DatabasesDir, db.Namespace, db.Name+".json"), db); err != nil {
			return nil, err
		}
	}
	actions := p.Actions
	if actions == nil {
		actions = []Action{}
	}
	if err := addJSON(ActionsFile, actions); err != nil {
		return nil, err
	}
	return files, nil
}

// ReadPlan reads the plan directory of workdir and returns it with its
// hash. The error wraps fs.ErrNotExist when there is none.
func ReadPlan(workdir string) (*Plan, string, error) {
	files, err := readFiles(filepath.Join(workdir, PlanDir))
	if err != nil {
		return nil, "", err
	}
	p := &Plan{}
	for _, name := range sortedKeys(files) {
		data := files[name]
		dir, _, _ := strings.Cut(name, "/")
		switch {
		case name == SecretsFile:
			err = json.Unmarshal(data, &p.Secrets)
		case name == ActionsFile:
			err = json.Unmarshal(data, &p.Actions)
		case dir == DatabasesDir:
			var db DatabasePlan
			if err = json.Unmarshal(data, &db); err == nil {
				err = checkNoImports(data)
			}
			if err == nil {
				p.Databases = append(p.Databases, db)
			}
		case dir == InstancesDir:
			err = appendObject(&p.Instances, data)
		case dir == BackupStoragesDir:
			err = appendObject(&p.BackupStorages, data)
		case dir == MonitoringDestinationsDir:
			err = appendObject(&p.MonitoringDestinations, data)
		case strings.HasPrefix(name, PlatformConfigMapsDir+"/"):
			err = appendObject(&p.PlatformConfigMaps, data)
		default:
			err = errors.New("unknown file")
		}
		if err != nil {
			return nil, "", fmt.Errorf("read %s of the plan: %w", name, err)
		}
	}
	slices.SortFunc(p.Databases, func(a, b DatabasePlan) int { return cmp.Compare(a.Key(), b.Key()) })
	return p, hashFiles(files), nil
}

// errImportsPlanned is the error of a database plan that lists, as
// older versions of the tool did, the storages adopt imported v1's
// backups from: this version converts each of v1's backups instead.
var errImportsPlanned = fmt.Errorf("%w: it lists the storages to import v1's backups from, as an older version of the tool planned, "+
	"while this one converts each of v1's backups: run plan again", report.ErrPrecondition,
)

// checkNoImports returns errImportsPlanned when the database plan data
// has backup.imports.
func checkNoImports(data []byte) error {
	var old struct {
		Backup *struct {
			Imports json.RawMessage `json:"imports"`
		} `json:"backup"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}
	if old.Backup != nil && old.Backup.Imports != nil {
		return errImportsPlanned
	}
	return nil
}

func appendObject(objs *[]*unstructured.Unstructured, data []byte) error {
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal(data, &u.Object); err != nil {
		return err
	}
	*objs = append(*objs, u)
	return nil
}

// HashPlan returns the hash of the plan directory of workdir: of its
// sorted paths and their contents.
func HashPlan(workdir string) (string, error) {
	files, err := readFiles(filepath.Join(workdir, PlanDir))
	if err != nil {
		return "", err
	}
	return hashFiles(files), nil
}

func readFiles(dir string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // the work directory the user chose.
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = b
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read the plan: %w", err)
	}
	return files, nil
}

func hashFiles(files map[string][]byte) string {
	h := sha256.New()
	for _, name := range sortedKeys(files) {
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(files[name]))
		h.Write(files[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
