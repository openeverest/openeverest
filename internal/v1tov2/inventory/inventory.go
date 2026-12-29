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

// Package inventory reads an OpenEverest v1 installation: its Helm release,
// its DB namespaces, the Percona operators OLM installed in them, every
// DatabaseCluster with the Percona custom resource v1 rendered it into, and
// the BackupStorages, MonitoringConfigs, backups, restores and data imports
// of the DB namespaces.
//
// It only reads. What the later phases decide on the inventory, e.g. what
// blocks the upgrade, is theirs.
package inventory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	goversion "github.com/hashicorp/go-version"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

const (
	// DBNamespaceLabel is the label that marks the namespaces v1 manages
	// databases in, with the value DBNamespaceLabelValue.
	DBNamespaceLabel = "app.kubernetes.io/managed-by"
	// DBNamespaceLabelValue is the value of DBNamespaceLabel.
	DBNamespaceLabelValue = "everest"

	// olmCopiedFromLabel marks the copies of a ClusterServiceVersion OLM
	// makes in the namespaces an operator watches besides its own.
	olmCopiedFromLabel = "olm.copiedFrom"
)

// Inventory is an OpenEverest v1 installation.
type Inventory struct {
	// Namespace is the namespace v1 is installed in.
	Namespace string `json:"namespace"`
	// Release is the v1 Helm release, nil when there is none, e.g. because
	// v1 was installed another way or the release was already removed.
	Release *Release `json:"release,omitempty"`
	// ReleaseCandidates are, when the release name wasn't given and the
	// namespace has more than one release of chart openeverest 1.x, their
	// names: the tool can't tell which is v1.
	ReleaseCandidates []string `json:"releaseCandidates,omitempty"`
	// DBNamespaceReleases are the Helm releases of chart
	// everest-db-namespace in the DB namespaces, one per namespace v1
	// everestctl added. A DB namespace the main release renders has none.
	DBNamespaceReleases []Release `json:"dbNamespaceReleases"`
	// DBNamespaces are the namespaces v1 manages databases in, sorted.
	DBNamespaces []string `json:"dbNamespaces"`
	// DBNamespacesGitOps maps the DB namespaces a GitOps controller applies,
	// as their metadata shows, to that controller.
	DBNamespacesGitOps map[string]gitops.Controller `json:"dbNamespacesGitOps,omitempty"`
	// NamespaceGitOps is the GitOps controller that applies Namespace, as
	// its metadata shows.
	NamespaceGitOps *gitops.Controller `json:"namespaceGitOps,omitempty"`
	// Platform is what v1's server keeps in Namespace that the migration
	// keeps or gives a v2 name.
	Platform *Platform `json:"platform,omitempty"`
	// Operators are the Percona operators installed in the DB namespaces,
	// sorted by namespace, engine and version.
	Operators []Operator `json:"operators"`
	// Databases are the DatabaseClusters of the DB namespaces, sorted by
	// namespace and name.
	Databases []Database `json:"databases"`
	// DatabasesOutsideDBNamespaces are the DatabaseClusters of the other
	// namespaces, sorted by namespace and name. The tool doesn't upgrade
	// them, while removing v1 would remove them.
	DatabasesOutsideDBNamespaces []DatabaseRef `json:"databasesOutsideDbNamespaces"`
	// BackupStorages and MonitoringConfigs are those of the DB namespaces,
	// sorted by namespace and name.
	BackupStorages    []BackupStorage    `json:"backupStorages"`
	MonitoringConfigs []MonitoringConfig `json:"monitoringConfigs"`
	// Backups, Restores and DataImports are the DatabaseClusterBackups,
	// DatabaseClusterRestores and DataImportJobs of the DB namespaces,
	// sorted by namespace and name.
	Backups     []DatabaseClusterBackup  `json:"backups"`
	Restores    []DatabaseClusterRestore `json:"restores"`
	DataImports []DataImportJob          `json:"dataImports"`
}

// DatabaseRef names a DatabaseCluster.
type DatabaseRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Engine is spec.engine.type.
	Engine Engine `json:"engine"`
}

// Key returns the database's namespace/name.
func (r DatabaseRef) Key() string {
	return r.Namespace + "/" + r.Name
}

// Operator is a Percona operator OLM installed in a DB namespace: one of its
// ClusterServiceVersions. While OLM upgrades an operator, its namespace has
// a ClusterServiceVersion of each version.
type Operator struct {
	Namespace string `json:"namespace"`
	Engine    Engine `json:"engine"`
	// Name is the operator's name, e.g. percona-xtradb-cluster-operator.
	Name string `json:"name"`
	// Version is the operator's version, e.g. 1.20.0.
	Version string `json:"version"`
	// CSV is the name of the ClusterServiceVersion.
	CSV string `json:"csv"`
	// Phase is the ClusterServiceVersion's status.phase, Succeeded once the
	// operator runs.
	Phase string `json:"phase"`
}

// Discover reads the v1 installation in namespace, installed as the Helm
// release named release.
func Discover(ctx context.Context, c client.Reader, namespace, release string) (*Inventory, error) {
	inv := &Inventory{
		Namespace:                    namespace,
		DBNamespaces:                 []string{},
		Operators:                    []Operator{},
		Databases:                    []Database{},
		DatabasesOutsideDBNamespaces: []DatabaseRef{},
		BackupStorages:               []BackupStorage{},
		MonitoringConfigs:            []MonitoringConfig{},
		Backups:                      []DatabaseClusterBackup{},
		Restores:                     []DatabaseClusterRestore{},
		DataImports:                  []DataImportJob{},
		DBNamespaceReleases:          []Release{},
	}

	var err error
	if release == "" {
		inv.Release, inv.ReleaseCandidates, err = FindRelease(ctx, c, namespace)
	} else {
		inv.Release, err = readRelease(ctx, c, namespace, release)
	}
	if err != nil && !errors.Is(err, errNoRelease) {
		return nil, err
	}

	var system corev1.Namespace
	switch err := c.Get(ctx, client.ObjectKey{Name: namespace}, &system); {
	case err == nil:
		inv.NamespaceGitOps = gitops.Of(&system)
	case !apierrors.IsNotFound(err):
		return nil, fmt.Errorf("read namespace %s: %w", namespace, err)
	}
	if inv.Platform, err = discoverPlatform(ctx, c, namespace, inv.Release); err != nil {
		return nil, err
	}
	namespaces, err := dbNamespaceObjects(ctx, c)
	if err != nil {
		return nil, err
	}
	for _, ns := range namespaces {
		inv.DBNamespaces = append(inv.DBNamespaces, ns.Name)
		if g := gitops.Of(&ns); g != nil {
			if inv.DBNamespacesGitOps == nil {
				inv.DBNamespacesGitOps = make(map[string]gitops.Controller)
			}
			inv.DBNamespacesGitOps[ns.Name] = *g
		}
	}
	if inv.DBNamespaceReleases, err = dbNamespaceReleases(ctx, c, namespace, inv.DBNamespaces); err != nil {
		return nil, err
	}
	// The DatabaseClusters of every namespace, so that those outside the DB
	// namespaces are found too.
	dcs, err := kube.List(ctx, c, DatabaseClusterGVK(), "")
	if err != nil {
		return nil, err
	}
	byNamespace := make(map[string][]unstructured.Unstructured)
	for _, dc := range dcs {
		byNamespace[dc.GetNamespace()] = append(byNamespace[dc.GetNamespace()], dc)
	}
	for _, ns := range inv.DBNamespaces {
		ops, err := operators(ctx, c, ns)
		if err != nil {
			return nil, err
		}
		inv.Operators = append(inv.Operators, ops...)

		dbs, err := databases(ctx, c, byNamespace[ns])
		if err != nil {
			return nil, err
		}
		inv.Databases = append(inv.Databases, dbs...)

		if err := inv.discoverDBNamespace(ctx, c, ns); err != nil {
			return nil, err
		}
		delete(byNamespace, ns)
	}
	inv.DatabasesOutsideDBNamespaces = databaseRefs(byNamespace)
	return inv, nil
}

// OperatorsOf returns the operators of engine e.
func (inv *Inventory) OperatorsOf(e Engine) []Operator {
	var out []Operator
	for _, o := range inv.Operators {
		if o.Engine == e {
			out = append(out, o)
		}
	}
	return out
}

// DatabasesOf returns the databases of engine e.
func (inv *Inventory) DatabasesOf(e Engine) []Database {
	var out []Database
	for _, d := range inv.Databases {
		if d.Engine == e {
			out = append(out, d)
		}
	}
	return out
}

// EnginesInUse returns the engines of the databases, sorted.
func (inv *Inventory) EnginesInUse() []Engine {
	out := make([]Engine, 0, len(inv.Databases))
	for _, d := range inv.Databases {
		out = append(out, d.Engine)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// discoverDBNamespace reads the BackupStorages, MonitoringConfigs, backups,
// restores and data imports of the DB namespace ns.
func (inv *Inventory) discoverDBNamespace(ctx context.Context, c client.Reader, ns string) error {
	storages, err := backupStorages(ctx, c, ns)
	if err != nil {
		return err
	}
	inv.BackupStorages = append(inv.BackupStorages, storages...)

	monitoring, err := monitoringConfigs(ctx, c, ns)
	if err != nil {
		return err
	}
	inv.MonitoringConfigs = append(inv.MonitoringConfigs, monitoring...)

	bs, err := backups(ctx, c, ns)
	if err != nil {
		return err
	}
	inv.Backups = append(inv.Backups, bs...)

	rs, err := restores(ctx, c, ns)
	if err != nil {
		return err
	}
	inv.Restores = append(inv.Restores, rs...)

	imports, err := dataImports(ctx, c, ns)
	if err != nil {
		return err
	}
	inv.DataImports = append(inv.DataImports, imports...)
	return nil
}

// DBNamespaces returns the namespaces v1 manages databases in, sorted.
func DBNamespaces(ctx context.Context, c client.Reader) ([]string, error) {
	return dbNamespaces(ctx, c)
}

func dbNamespaces(ctx context.Context, c client.Reader) ([]string, error) {
	namespaces, err := dbNamespaceObjects(ctx, c)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(namespaces))
	for _, ns := range namespaces {
		out = append(out, ns.Name)
	}
	return out, nil
}

// dbNamespaceObjects returns the DB namespaces, sorted by name.
func dbNamespaceObjects(ctx context.Context, c client.Reader) ([]corev1.Namespace, error) {
	var l corev1.NamespaceList
	if err := c.List(ctx, &l, client.MatchingLabels{DBNamespaceLabel: DBNamespaceLabelValue}); err != nil {
		return nil, fmt.Errorf("list the DB namespaces: %w", err)
	}
	slices.SortFunc(l.Items, func(a, b corev1.Namespace) int { return cmp.Compare(a.Name, b.Name) })
	return l.Items, nil
}

func operators(ctx context.Context, c client.Reader, namespace string) ([]Operator, error) {
	csvs, err := kube.List(ctx, c, ClusterServiceVersionGVK(), namespace)
	if err != nil {
		return nil, err
	}
	var out []Operator
	for _, csv := range csvs {
		if _, copied := csv.GetLabels()[olmCopiedFromLabel]; copied {
			continue
		}
		if o, ok := newOperator(&csv); ok {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b Operator) int {
		return cmp.Or(cmp.Compare(a.Engine, b.Engine), compareVersions(a.Version, b.Version), cmp.Compare(a.CSV, b.CSV))
	})
	return out, nil
}

// newOperator reads csv, a ClusterServiceVersion named
// <operator>.v<version>. It returns false if csv isn't a Percona operator's.
func newOperator(csv *unstructured.Unstructured) (Operator, bool) {
	for _, e := range Engines() {
		v, ok := strings.CutPrefix(csv.GetName(), e.OperatorName()+".v")
		if !ok {
			continue
		}
		if specVersion, _, _ := unstructured.NestedString(csv.Object, "spec", "version"); specVersion != "" {
			v = specVersion
		}
		phase, _, _ := unstructured.NestedString(csv.Object, "status", "phase")
		return Operator{
			Namespace: csv.GetNamespace(),
			Engine:    e,
			Name:      e.OperatorName(),
			Version:   v,
			CSV:       csv.GetName(),
			Phase:     phase,
		}, true
	}
	return Operator{}, false
}

// compareVersions compares two versions semantically, or as strings if
// either isn't a version.
func compareVersions(a, b string) int {
	va, errA := goversion.NewVersion(a)
	vb, errB := goversion.NewVersion(b)
	if errA != nil || errB != nil {
		return cmp.Compare(a, b)
	}
	return va.Compare(vb)
}

// databases reads dcs, the DatabaseClusters of a DB namespace, and their
// Percona custom resources.
func databases(ctx context.Context, c client.Reader, dcs []unstructured.Unstructured) ([]Database, error) {
	out := make([]Database, 0, len(dcs))
	for i := range dcs {
		db, err := newDatabase(&dcs[i])
		if err != nil {
			return nil, err
		}
		if gvk, ok := db.Engine.PerconaGVK(); ok {
			cr, err := kube.Get(ctx, c, gvk, db.Namespace, db.Name)
			if err != nil && !apierrors.IsNotFound(err) && !kube.IsNoKind(err) {
				return nil, fmt.Errorf("get %s %s: %w", gvk.Kind, db.Key(), err)
			}
			if err == nil {
				db.setPercona(cr)
			}
		}
		if db.MonitoringConfigName != "" {
			if db.PMM, err = pmmClient(ctx, c, &db); err != nil {
				return nil, err
			}
		}
		out = append(out, db)
	}
	slices.SortFunc(out, func(a, b Database) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// databaseRefs names the DatabaseClusters of byNamespace, sorted by
// namespace and name.
func databaseRefs(byNamespace map[string][]unstructured.Unstructured) []DatabaseRef {
	out := []DatabaseRef{}
	for _, dcs := range byNamespace {
		for _, dc := range dcs {
			engine, _, _ := unstructured.NestedString(dc.Object, "spec", "engine", "type")
			out = append(out, DatabaseRef{Namespace: dc.GetNamespace(), Name: dc.GetName(), Engine: Engine(engine)})
		}
	}
	slices.SortFunc(out, func(a, b DatabaseRef) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// BackupStoragesOf returns the names of the BackupStorages of namespace.
func (inv *Inventory) BackupStoragesOf(namespace string) []string {
	var out []string
	for _, s := range inv.BackupStorages {
		if s.Namespace == namespace {
			out = append(out, s.Name)
		}
	}
	return out
}
