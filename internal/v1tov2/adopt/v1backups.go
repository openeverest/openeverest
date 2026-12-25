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

package adopt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// v1Backup is a v1 DatabaseClusterBackup of a database.
type v1Backup struct {
	name    string
	uid     types.UID
	storage string
	state   string
	// destination is where v1 says the backup is, as
	// s3://<bucket>/<path>.
	destination        string
	created, completed time.Time
}

// convertStorages returns the storages whose v1 backups of d adopt
// converts: those the plan lists, or every storage it backs d up to.
func convertStorages(d *Database) []string {
	if d.Plan.Backup == nil {
		return nil
	}
	if len(d.Plan.Backup.Converts) > 0 {
		return d.Plan.Backup.Converts
	}
	return d.Plan.Backup.Storages
}

// v1BackupsOf returns the v1 backups of the database d, by name.
func v1BackupsOf(ctx context.Context, sc *steps.Context, d *Database) ([]v1Backup, error) {
	l, err := kube.List(ctx, sc.Client, v1BackupGVK, d.Plan.Namespace)
	if err != nil {
		return nil, err
	}
	var out []v1Backup
	for i := range l {
		u := &l[i]
		if db, _, _ := unstructured.NestedString(u.Object, "spec", "dbClusterName"); db != d.Plan.Name {
			continue
		}
		b := v1Backup{
			name:      u.GetName(),
			uid:       u.GetUID(),
			created:   timeField(u, "status", "created"),
			completed: timeField(u, "status", "completed"),
		}
		b.storage, _, _ = unstructured.NestedString(u.Object, "spec", "backupStorageName")
		b.state, _, _ = unstructured.NestedString(u.Object, "status", "state")
		b.destination, _, _ = unstructured.NestedString(u.Object, "status", "destination")
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b v1Backup) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// operatorBackupGVK returns the kind of the backups of the Percona
// operator of engine whose objects the conversion reads: those of PSMDB
// and PostgreSQL. v1 names each the same as its DatabaseClusterBackup.
func operatorBackupGVK(engine inventory.Engine) (schema.GroupVersionKind, bool) {
	switch engine {
	case inventory.EnginePSMDB:
		return schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDBBackup"}, true
	case inventory.EnginePostgreSQL:
		return pgBackupGVK(), true
	case inventory.EnginePXC:
	}
	return schema.GroupVersionKind{}, false
}

// convertBackups converts each v1 backup of the database that succeeded,
// in the storages the plan lists, to a v2 Backup of origin External
// pointing at the same data, and says how many it converted against how
// many succeeded. A v1 backup that failed or didn't finish isn't
// converted, nor is any data in the storage that no v1 backup lists.
func (a *adoption) convertBackups(ctx context.Context, sc *steps.Context) error {
	storages := convertStorages(a.db)
	if len(storages) == 0 {
		sc.Out.Actionf("%s has no backup storage", a.db.Key())
		return nil
	}
	class := backupClass(a.db)
	if class == "" {
		return fmt.Errorf("the Instance %s has no backup class", a.db.Key())
	}
	all, err := v1BackupsOf(ctx, sc, a.db)
	if err != nil {
		return err
	}
	natives, err := a.operatorBackups(ctx, sc)
	if err != nil {
		return err
	}
	meta, err := a.sourceMetadata(ctx, sc)
	if err != nil {
		return err
	}
	for _, storage := range storages {
		if err := a.convertIn(ctx, sc, storage, class, all, natives, meta); err != nil {
			return err
		}
	}
	return nil
}

// convertIn converts the v1 backups of the database in storage, of all.
func (a *adoption) convertIn(ctx context.Context, sc *steps.Context, storage, class string, all []v1Backup,
	natives map[string]*unstructured.Unstructured, meta backupv1alpha1.BackupSourceMetadata,
) error {
	loc, err := storageLocation(ctx, sc, a.db.Plan.Namespace, storage)
	if err != nil {
		return err
	}
	res := ConvertResult{Storage: storage}
	others := 0
	for _, b := range all {
		if b.storage != storage {
			continue
		}
		if b.state != v1BackupSucceeded {
			others++
			continue
		}
		res.Succeeded++
		backup, err := a.v2Backup(b, loc, class, meta, natives[b.name])
		if err != nil {
			a.res.notef("the v1 backup %s of %s in %s isn't converted: %v", b.name, a.db.Key(), storage, err)
			sc.Out.Actionf("warning: %s", a.res.Notes[len(a.res.Notes)-1])
			continue
		}
		if err := a.createConverted(ctx, sc, backup, b); err != nil {
			return err
		}
		res.Converted = append(res.Converted, backup.GetName())
	}
	for _, name := range res.Converted {
		if err := a.waitSucceeded(ctx, sc, backupGVK, name, "the converted backup "+name,
			"delete the Backup "+name+", which keeps v1's data, then run adopt again to convert it again",
		); err != nil {
			return err
		}
	}
	a.res.V1Backups = append(a.res.V1Backups, res)
	sc.Out.Actionf("converted %d of the %d v1 backups of %s in %s that succeeded; %d others failed or didn't finish, and aren't",
		len(res.Converted), res.Succeeded, a.db.Key(), storage, others,
	)
	if len(res.Converted) != res.Succeeded {
		a.res.notef("%d of the %d v1 backups of %s in %s that succeeded are converted: the others are missing from the list of backups",
			len(res.Converted), res.Succeeded, a.db.Key(), storage,
		)
		sc.Out.Actionf("warning: %s", a.res.Notes[len(a.res.Notes)-1])
	}
	return nil
}

// operatorBackups returns the backups of the database's Percona operator
// the conversion reads, by name, none for PXC.
func (a *adoption) operatorBackups(ctx context.Context, sc *steps.Context) (map[string]*unstructured.Unstructured, error) {
	gvk, ok := operatorBackupGVK(a.db.Engine())
	if !ok {
		return make(map[string]*unstructured.Unstructured), nil
	}
	l, err := kube.List(ctx, sc.Client, gvk, a.db.Plan.Namespace)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*unstructured.Unstructured, len(l))
	for i := range l {
		out[l[i].GetName()] = &l[i]
	}
	return out, nil
}

// sourceMetadata returns what the converted Backups record of the
// database: the engine version of its DatabaseCluster, and the topology of
// its Instance, which the converter took from the DatabaseCluster. Both
// are the database's at the migration, which a backup taken before an
// upgrade predates.
func (a *adoption) sourceMetadata(ctx context.Context, sc *steps.Context) (backupv1alpha1.BackupSourceMetadata, error) {
	var meta backupv1alpha1.BackupSourceMetadata
	meta.Topology, _, _ = unstructured.NestedString(a.db.Instance.Object, "spec", "topology", "type")
	dc, err := kube.Get(ctx, sc.Client, inventory.DatabaseClusterGVK(), a.db.Plan.Namespace, a.db.Plan.Name)
	switch {
	case apierrors.IsNotFound(err):
		return meta, nil
	case err != nil:
		return meta, fmt.Errorf("read the DatabaseCluster %s: %w", a.db.Key(), err)
	}
	meta.EngineVersion, _, _ = unstructured.NestedString(dc.Object, "spec", "engine", "version")
	return meta, nil
}

// storageLocation returns the bucket and prefix of the v2 BackupStorage
// name, which switch created from v1's.
func storageLocation(ctx context.Context, sc *steps.Context, ns, name string) (backupv1alpha1.ObjectStoreLocation, error) {
	bs, err := kube.Get(ctx, sc.Client, backupStorageGVK, ns, name)
	if err != nil {
		return backupv1alpha1.ObjectStoreLocation{}, fmt.Errorf("read the BackupStorage %s/%s: %w", ns, name, err)
	}
	var loc backupv1alpha1.ObjectStoreLocation
	loc.Bucket, _, _ = unstructured.NestedString(bs.Object, "spec", "location", "objectStore", "bucket")
	loc.Prefix, _, _ = unstructured.NestedString(bs.Object, "spec", "location", "objectStore", "prefix")
	if loc.Bucket == "" {
		return loc, fmt.Errorf("the BackupStorage %s/%s has no bucket", ns, name)
	}
	return loc, nil
}

// v2Backup returns the Backup the v1 backup b converts to, in the storage
// at loc, with what native, the operator's backup of the same name, says
// of it; nil native when there is none.
func (a *adoption) v2Backup(b v1Backup, loc backupv1alpha1.ObjectStoreLocation, class string,
	meta backupv1alpha1.BackupSourceMetadata, native *unstructured.Unstructured,
) (*unstructured.Unstructured, error) {
	if b.created.IsZero() || b.completed.IsZero() {
		return nil, errors.New("v1 doesn't say when it started and completed")
	}
	engine := a.db.Engine()
	var label string
	if engine == inventory.EnginePostgreSQL {
		// The operator deletes its backup once pgBackRest has expired the
		// backup set, which it no longer lists: v1's then lists data gone.
		if native == nil {
			return nil, errors.New("the PostgreSQL operator no longer has its PerconaPGBackup, which it deletes once pgBackRest expired the backup")
		}
		label, _, _ = unstructured.NestedString(native.Object, "status", "backupName")
	}
	p, err := v1BackupPath(engine, loc, b.destination, label)
	if err != nil {
		return nil, err
	}
	meta.BackupType = backupType(engine, p, native)
	external := map[string]any{
		"path":        p,
		"startedAt":   b.created.UTC().Format(time.RFC3339),
		"completedAt": b.completed.UTC().Format(time.RFC3339),
	}
	if m := metadataMap(meta); len(m) > 0 {
		external["sourceMetadata"] = m
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"origin":         map[string]any{"type": string(backupv1alpha1.BackupOriginTypeExternal), "external": external},
			"classRef":       map[string]any{"name": class},
			"storageRef":     map[string]any{"name": b.storage},
			"deletionPolicy": string(backupv1alpha1.BackupDeletionPolicyRetain),
		},
	}}
	u.SetGroupVersionKind(backupGVK)
	u.SetNamespace(a.db.Plan.Namespace)
	// The name of the v1 backup, which is also the name of the operator's:
	// the provider would mirror that one into a Backup of this name.
	u.SetName(b.name)
	u.SetLabels(map[string]string{state.ManagedByLabel: state.ManagedBy, state.V1BackupLabel: objectName(b.name)})
	u.SetAnnotations(map[string]string{state.CreatedByAnnotation: a.opts.MigrationID, state.V1BackupUIDAnnotation: string(b.uid)})
	return u, nil
}

// metadataMap returns the fields of meta that are set.
func metadataMap(meta backupv1alpha1.BackupSourceMetadata) map[string]any {
	m := make(map[string]any)
	for k, v := range map[string]string{"engineVersion": meta.EngineVersion, "backupType": meta.BackupType, "topology": meta.Topology} {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

// backupType returns the backup method of the v1 backup at p of engine,
// as the provider's importer records it, "" when unknown: native is the
// operator's backup of the same name, nil when there is none.
func backupType(engine inventory.Engine, p string, native *unstructured.Unstructured) string {
	switch engine {
	case inventory.EnginePXC:
		if strings.HasSuffix(p, "-incr") {
			return "incremental"
		}
		return "full"
	case inventory.EnginePSMDB:
		if native == nil {
			return ""
		}
		// PBM's own names, which its metadata records: the base of an
		// incremental chain is an incremental backup.
		switch t, _, _ := unstructured.NestedString(native.Object, "spec", "type"); t {
		case "":
			return "logical"
		case "incremental-base":
			return "incremental"
		default:
			return t
		}
	case inventory.EnginePostgreSQL:
		if native == nil {
			return ""
		}
		// pgBackRest's own: full, diff or incr.
		t, _, _ := unstructured.NestedString(native.Object, "status", "backupType")
		return t
	}
	return ""
}

// pgBackRestStanzaDir is where pgBackRest keeps the backup sets of a
// repository, under the repository's path: the PostgreSQL operator's
// stanza is db.
const pgBackRestStanzaDir = "backup/db"

// v1BackupPath returns the path of the v1 backup of engine whose
// DatabaseClusterBackup says it is at destination, in the v2 storage at
// loc: exactly the path the provider's importer records for the same data,
// relative to the storage's prefix, so that a BackupImport made later
// lists it once.
//
//   - PXC: the backup's directory, <cluster>/<cluster UID>/<backup>, which
//     the importer finds by its <backup>.md5 and <backup>.sst_info/.
//     destination is s3://<bucket>/<path>.
//   - PSMDB, replica set and sharded alike: PBM's
//     <cluster>/<cluster UID>/<backup>, of its metadata file
//     <backup>.pbm.json. destination is s3://<bucket>/<path>.
//   - PostgreSQL: the pgBackRest repository and the backup set's label,
//     <cluster>/<cluster UID>/<label>, of the repository's
//     backup/db/backup.info. destination is
//     s3://<bucket>/<repository>/backup/db/<label>; label, the
//     PerconaPGBackup's status.backupName, takes precedence.
func v1BackupPath(engine inventory.Engine, loc backupv1alpha1.ObjectStoreLocation, destination, label string) (string, error) {
	rest, ok := strings.CutPrefix(destination, "s3://")
	if !ok {
		return "", fmt.Errorf("its destination %q isn't in an S3 bucket", destination)
	}
	parts := segments(rest)
	under := append([]string{loc.Bucket}, segments(loc.Prefix)...)
	if len(parts) <= len(under) || !slices.Equal(parts[:len(under)], under) {
		return "", fmt.Errorf("its destination %q isn't under the storage's location %s", destination, strings.Join(under, "/"))
	}
	parts = parts[len(under):]
	if engine != inventory.EnginePostgreSQL {
		return strings.Join(parts, "/"), nil
	}
	stanza := segments(pgBackRestStanzaDir)
	i := -1
	for j := len(parts) - len(stanza); j >= 0; j-- {
		if slices.Equal(parts[j:j+len(stanza)], stanza) {
			i = j
			break
		}
	}
	if i < 0 || len(parts) > i+len(stanza)+1 {
		return "", fmt.Errorf("its destination %q isn't a backup set of a pgBackRest repository", destination)
	}
	if label == "" && len(parts) == i+len(stanza)+1 {
		label = parts[len(parts)-1]
	}
	if label == "" {
		return "", fmt.Errorf("neither its destination %q nor the operator names its backup set", destination)
	}
	return strings.Join(append(slices.Clone(parts[:i]), label), "/"), nil
}

// segments returns the non-empty segments of the path p.
func segments(p string) []string {
	return slices.DeleteFunc(strings.Split(p, "/"), func(s string) bool { return s == "" })
}

// createConverted creates the Backup b converted from the v1 backup v1,
// unless the tool converted it already. A Backup of that name the tool
// didn't convert from v1 is an error, and the tool never changes it.
func (a *adoption) createConverted(ctx context.Context, sc *steps.Context, b *unstructured.Unstructured, v1 v1Backup) error {
	ns, name := b.GetNamespace(), b.GetName()
	have, err := kube.Get(ctx, sc.Client, backupGVK, ns, name)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("read the Backup %s/%s: %w", ns, name, err)
	case createdByTool(have) && have.GetAnnotations()[state.V1BackupUIDAnnotation] == string(v1.uid):
		return nil
	default:
		return fmt.Errorf("a Backup %s/%s exists that the tool didn't convert from the v1 backup of that name: "+
			"rename or delete it, then run adopt again", ns, name,
		)
	}
	if err := sc.Client.Create(ctx, b); err != nil {
		return fmt.Errorf("create the Backup %s/%s: %w", ns, name, err)
	}
	p, _, _ := unstructured.NestedString(b.Object, "spec", "origin", "external", "path")
	sc.Out.Actionf("convert the v1 backup %s: Backup %s of %s in %s", v1.name, name, p, v1.storage)
	return nil
}
