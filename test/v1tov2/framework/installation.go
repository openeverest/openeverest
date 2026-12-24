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

package framework

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Installation is the v1 installation a scenario upgrades: v1 itself, its
// DB namespaces and databases, and everything a v1 user configures around
// them.
type Installation struct {
	V1 V1Install
	// PMM installs a PMM 3 server and creates a MonitoringConfig of it in
	// each DB namespace with a monitored database.
	PMM bool
	// BackupStorages are the S3 BackupStorages, one per bucket.
	BackupStorages []BackupStorage
	// Databases are the DatabaseClusters.
	Databases []*Database
	// Rows are the rows Setup writes to every database once it is ready,
	// before it backs it up: the on-demand backup (BackupName) holds them,
	// so a restore of it can be checked against them.
	Rows Rows
	// Backups takes an on-demand backup of each database with a
	// BackupStorage, once it is ready and seeded with Rows.
	Backups bool
	// Accounts are v1 accounts besides admin, created with everestctl.
	Accounts []Account
	// RBACPolicy, when set, enables v1's RBAC with this policy.
	RBACPolicy string
	// Manifests are other objects a v1 user creates with kubectl: users
	// Secrets, LoadBalancerConfigs, PodSchedulingPolicies.
	Manifests string
}

// BackupStorage is a v1 BackupStorage of the S3 server.
type BackupStorage struct {
	Namespace string
	Name      string
	Bucket    string
}

// Account is a v1 account.
type Account struct {
	Username string
	Password string
}

// The names of the objects of the default installation.
const (
	MainNamespace  = "everest"
	TeamNamespace  = "a-team"
	MonitoringName = "pmm3"
	LBConfigName   = "e2e-lb"
	PGPolicyName   = "e2e-pg-spread"
	MainStorage    = "s3-main"
	TeamStorage    = "s3-team"
	TeamUser       = "alice"
	TeamPassword   = "alice-e2e-password" //nolint:gosec // a test password.
)

// The engine builds of the default installation. MongoDB 8.0.21 to 8.0.34
// don't start on Linux 6.19 and later (SERVER-121912), so MongoDB is 7.0.
const (
	PXCVersion   = "8.4.8-8.1"
	PSMDBVersion = "7.0.43-23"
	PGVersion    = "17.11.1-3"
)

// Profile is a size of the installation.
type Profile string

const (
	// ProfileSmoke is one database of each engine, in one DB namespace,
	// with backups and PITR, and without PMM: the PR smoke lane.
	ProfileSmoke Profile = "smoke"
	// ProfileFull is the whole matrix of DefaultInstallation: tier 1.
	ProfileFull Profile = "full"
)

// NewInstallation returns the installation of cfg's profile.
func NewInstallation(cfg *Config) *Installation {
	in := DefaultInstallation(cfg)
	if cfg.Profile == ProfileSmoke {
		in.Smoke()
	}
	return in
}

// Smoke reduces the installation to the PR smoke lane's: the databases of
// the main DB namespace, without monitoring, accounts or RBAC.
func (in *Installation) Smoke() {
	in.V1.ExtraNamespaces = nil
	in.PMM = false
	in.Accounts = nil
	in.RBACPolicy = ""
	in.Manifests = platformManifests
	var dbs []*Database
	for _, d := range in.Databases {
		if d.Namespace == in.V1.MainNamespace {
			d.MonitoringConfig = ""
			dbs = append(dbs, d)
		}
	}
	in.Databases = dbs
	var storages []BackupStorage
	for _, s := range in.BackupStorages {
		if s.Namespace == in.V1.MainNamespace {
			storages = append(storages, s)
		}
	}
	in.BackupStorages = storages
}

// DefaultInstallation returns the installation of the e2e matrix:
//
//   - the everest DB namespace, made with the main chart: PXC with HAProxy,
//     a MongoDB replica set exposed through a LoadBalancerConfig, and
//     PostgreSQL with PgBouncer and a PodSchedulingPolicy, each monitored
//     with PMM 3, backed up on a schedule and with PITR;
//   - the a-team DB namespace, made the way everestctl adds one: PXC with
//     ProxySQL and a users Secret made beforehand, and a sharded MongoDB,
//     backed up to another bucket;
//   - a second account, alice, whom an RBAC policy lets manage a-team only.
func DefaultInstallation(cfg *Config) *Installation {
	monitoring := ""
	if cfg.PMM {
		monitoring = MonitoringName
	}
	return &Installation{
		Rows: Rows{1: "written-by-v1"},
		V1: V1Install{
			Source:          cfg.Source,
			Version:         cfg.V1Version,
			MainNamespace:   MainNamespace,
			ExtraNamespaces: []string{TeamNamespace},
		},
		PMM: cfg.PMM,
		BackupStorages: []BackupStorage{
			{Namespace: MainNamespace, Name: MainStorage, Bucket: "bucket-1"},
			{Namespace: TeamNamespace, Name: TeamStorage, Bucket: "bucket-2"},
		},
		Databases: []*Database{
			{
				Namespace: MainNamespace, Name: "pxc-haproxy", Engine: PXC, Version: PXCVersion,
				Proxy: "haproxy", MonitoringConfig: monitoring, BackupStorage: MainStorage, PITR: true,
			},
			{
				Namespace: MainNamespace, Name: "psmdb-rs", Engine: PSMDB, Version: PSMDBVersion,
				Proxy: ProxyMongos, Expose: "LoadBalancer", LoadBalancerConfig: LBConfigName,
				MonitoringConfig: monitoring, BackupStorage: MainStorage, PITR: true,
			},
			{
				Namespace: MainNamespace, Name: "pg-pgbouncer", Engine: PostgreSQL, Version: PGVersion,
				Proxy: "pgbouncer", PodSchedulingPolicy: PGPolicyName,
				MonitoringConfig: monitoring, BackupStorage: MainStorage, PITR: true,
			},
			{
				Namespace: TeamNamespace, Name: "pxc-proxysql", Engine: PXC, Version: PXCVersion,
				Proxy: "proxysql", UserSecretsName: teamUsersSecret, BackupStorage: TeamStorage,
			},
			{
				Namespace: TeamNamespace, Name: "psmdb-sharded", Engine: PSMDB, Version: PSMDBVersion,
				Proxy: ProxyMongos, Sharded: true, BackupStorage: TeamStorage, PITR: true,
			},
		},
		Backups:    true,
		Accounts:   []Account{{Username: TeamUser, Password: TeamPassword}},
		RBACPolicy: teamPolicy(),
		Manifests:  platformManifests + "---\n" + teamManifests,
	}
}

// teamPolicy is the v1 RBAC policy that lets TeamUser manage TeamNamespace.
func teamPolicy() string {
	lines := []string{
		"g, admin, role:admin",
		"p, role:team, namespaces, read, " + TeamNamespace,
		"p, role:team, database-engines, read, " + TeamNamespace + "/*",
		"p, role:team, database-clusters, *, " + TeamNamespace + "/*",
		"p, role:team, database-cluster-credentials, read, " + TeamNamespace + "/*",
		"p, role:team, database-cluster-backups, *, " + TeamNamespace + "/*",
		"p, role:team, backup-storages, read, " + TeamNamespace + "/*",
		"g, " + TeamUser + ", role:team",
	}
	return strings.Join(lines, "\n") + "\n"
}

// teamUsersSecret is the users Secret of a-team/pxc-proxysql, which the
// user makes before creating the database.
const teamUsersSecret = "pxc-proxysql-users" //nolint:gosec // a Secret's name.

// platformManifests are the cluster-wide objects of the default
// installation a v1 user creates with kubectl.
const platformManifests = `apiVersion: everest.percona.com/v1alpha1
kind: LoadBalancerConfig
metadata:
  name: ` + LBConfigName + `
spec:
  annotations:
    e2e.openeverest.io/load-balancer: v1
---
apiVersion: everest.percona.com/v1alpha1
kind: PodSchedulingPolicy
metadata:
  name: ` + PGPolicyName + `
spec:
  engineType: postgresql
  affinityConfig:
    postgresql:
      engine:
        podAntiAffinity:
          preferredDuringSchedulingIgnoredDuringExecution:
            - weight: 1
              podAffinityTerm:
                topologyKey: kubernetes.io/hostname
                labelSelector:
                  matchLabels:
                    app.kubernetes.io/component: pg
`

// teamManifests are the objects of TeamNamespace a v1 user creates with
// kubectl.
const teamManifests = `apiVersion: v1
kind: Secret
metadata:
  name: ` + teamUsersSecret + `
  namespace: ` + TeamNamespace + `
stringData:
  root: root-e2e-users-secret
`

// Database returns the database namespace/name.
func (in *Installation) Database(key string) *Database {
	for _, d := range in.Databases {
		if d.Key() == key {
			return d
		}
	}
	return nil
}

// Setup builds the installation on the cluster and waits until every
// database is ready and backed up. It is idempotent, so that a reused
// cluster is set up again in seconds.
func (in *Installation) Setup(ctx context.Context, c *Cluster, cfg *Config) error {
	start := time.Now()
	deps := []func() error{
		func() error { return InstallS3(ctx, c, cfg.RepoRoot) },
		func() error { return in.V1.Install(ctx, c) },
	}
	if in.PMM {
		deps = append(deps, func() error { return InstallPMM(ctx, c) })
	}
	if err := parallel(deps...); err != nil {
		return err
	}
	api, err := LoginV1(ctx, c, "admin", AdminPassword)
	if err != nil {
		return err
	}
	defer api.Close()
	if err := in.createConfigs(ctx, c, api); err != nil {
		return err
	}
	if err := in.createAccounts(ctx, c); err != nil {
		return err
	}
	for _, d := range in.Databases {
		Logf("creating DatabaseCluster %s", d.Key())
		if err := api.Create(ctx, "/v1/namespaces/"+d.Namespace+"/database-clusters", d.Object()); err != nil {
			return err
		}
	}
	if err := in.WaitReady(ctx, c, 30*time.Minute); err != nil {
		return err
	}
	w := &Workload{Cluster: c}
	if err := w.EnsureClients(ctx, in.Databases); err != nil {
		return err
	}
	if err := in.seed(ctx, w); err != nil {
		return err
	}
	if in.Backups {
		if err := in.backUp(ctx, c, api); err != nil {
			return err
		}
	}
	Logf("installation ready in %s", time.Since(start).Round(time.Second))
	return nil
}

// WaitReady waits until v1 reports every database ready.
func (in *Installation) WaitReady(ctx context.Context, c *Cluster, timeout time.Duration) error {
	return Eventually(ctx, timeout, 10*time.Second, "databases ready", func() error {
		var waiting []string
		for _, d := range in.Databases {
			dc, err := Get(ctx, c.Client, DatabaseClusterGVK, d.Namespace, d.Name)
			if err != nil {
				return err
			}
			if s, _, _ := unstructured.NestedString(dc.Object, "status", "status"); s != "ready" {
				waiting = append(waiting, fmt.Sprintf("%s is %q", d.Key(), s))
			}
		}
		if len(waiting) > 0 {
			return errors.New(strings.Join(waiting, ", "))
		}
		return nil
	})
}

// createConfigs creates the BackupStorages and MonitoringConfigs through
// v1's API, as v1's UI does, then the objects of Manifests and the RBAC
// policy.
//
//nolint:goconst // request bodies, whose keys are v1's API.
func (in *Installation) createConfigs(ctx context.Context, c *Cluster, api *V1API) error {
	for _, s := range in.BackupStorages {
		Logf("creating BackupStorage %s/%s", s.Namespace, s.Name)
		if err := api.Create(ctx, "/v1/namespaces/"+s.Namespace+"/backup-storages", map[string]any{
			"name": s.Name, "type": "s3", "bucketName": s.Bucket, "region": S3Region,
			"url": S3Endpoint, "accessKey": S3AccessKey, "secretKey": S3SecretKey,
			"verifyTLS": false, "forcePathStyle": true,
		}); err != nil {
			return err
		}
	}
	if in.PMM {
		monitored := make(map[string]bool)
		for _, d := range in.Databases {
			if d.MonitoringConfig != "" {
				monitored[d.Namespace] = true
			}
		}
		for ns := range monitored {
			Logf("creating MonitoringConfig %s/%s", ns, MonitoringName)
			if err := api.Create(ctx, "/v1/namespaces/"+ns+"/monitoring-instances", map[string]any{
				"name": MonitoringName, "type": "pmm", "url": PMMURL, "verifyTLS": false,
				"pmm": map[string]any{"user": PMMUser, "password": PMMPassword},
			}); err != nil {
				return err
			}
		}
	}
	if in.Manifests != "" {
		if err := c.Apply(ctx, in.Manifests); err != nil {
			return err
		}
	}
	if in.RBACPolicy != "" {
		Logf("enabling RBAC")
		if err := patchConfigMap(ctx, c.Client, SystemNamespace, "everest-rbac", map[string]string{
			"enabled": "true", "policy.csv": in.RBACPolicy,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (in *Installation) createAccounts(ctx context.Context, c *Cluster) error {
	if len(in.Accounts) == 0 {
		return nil
	}
	everestctl, err := Everestctl(ctx, in.V1.Version)
	if err != nil {
		return err
	}
	for _, a := range in.Accounts {
		if api, err := LoginV1(ctx, c, a.Username, a.Password); err == nil {
			api.Close()
			continue
		}
		Logf("creating account %s", a.Username)
		if _, err := Run(ctx, everestctl, "accounts", "create", "--kubeconfig", c.Kubeconfig,
			"-u", a.Username, "-p", a.Password,
		); err != nil {
			return err
		}
	}
	return nil
}

// BackupName returns the name of the on-demand backup of d.
func BackupName(d *Database) string {
	return d.Name + "-v1"
}

// seed writes Rows to every database.
func (in *Installation) seed(ctx context.Context, w *Workload) error {
	for _, d := range in.Databases {
		for id, v := range in.Rows {
			if err := Eventually(ctx, 5*time.Minute, 5*time.Second, "write to "+d.Key(), func() error {
				return w.Write(ctx, d, id, v)
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// backupAttempts is how often backUp takes a backup that failed, because
// the engine was still running another one.
const backupAttempts = 3

// backUp takes the on-demand backup of every database with a
// BackupStorage. The engines run one backup at a time, and a v1 schedule
// may have started one: it waits for those to finish first, and takes a
// backup again when it fails anyway.
func (in *Installation) backUp(ctx context.Context, c *Cluster, api *V1API) error {
	var backed []*Database
	for _, d := range in.Databases {
		if d.BackupStorage != "" {
			backed = append(backed, d)
		}
	}
	return parallel(mapSlice(backed, func(d *Database) func() error {
		return func() error { return BackUp(ctx, c, api, d, BackupName(d)) }
	})...)
}

// BackUp takes an on-demand backup of d through v1's API, named backup,
// and waits for it to succeed. A backup of that name that succeeded
// already is kept.
func BackUp(ctx context.Context, c *Cluster, api *V1API, d *Database, backup string) error {
	name := d.Namespace + "/" + backup
	for attempt := 1; ; attempt++ {
		b, err := Get(ctx, c.Client, DatabaseClusterBackupGVK, d.Namespace, backup)
		switch {
		case apierrors.IsNotFound(err):
			if err := waitNoBackupRunning(ctx, c, d); err != nil {
				return err
			}
			Logf("backing up %s", d.Key())
			// v1 refuses a backup while another one runs, which one may
			// have started since.
			if err := Eventually(ctx, 10*time.Minute, 10*time.Second, "create backup "+name, func() error {
				err := api.Create(ctx, "/v1/namespaces/"+d.Namespace+"/database-cluster-backups", map[string]any{
					"apiVersion": DatabaseClusterBackupGVK.GroupVersion().String(),
					"kind":       DatabaseClusterBackupGVK.Kind,
					"metadata":   map[string]any{"name": backup, "namespace": d.Namespace},
					"spec":       map[string]any{"dbClusterName": d.Name, "backupStorageName": d.BackupStorage},
				})
				if err != nil && !strings.Contains(strings.ToLower(err.Error()), "running") {
					return Permanent(err)
				}
				return err
			}); err != nil {
				return err
			}
		case err != nil:
			return err
		case backupState(b) == backupSucceeded:
			// A reused cluster's.
			return nil
		}
		state, err := waitBackup(ctx, c, d, backup)
		if err != nil || state == backupSucceeded {
			return err
		}
		if attempt == backupAttempts {
			return fmt.Errorf("backup %s: %s, %d times", name, state, attempt)
		}
		Logf("backup %s: %s; taking it again", name, state)
		failed := &unstructured.Unstructured{}
		failed.SetGroupVersionKind(DatabaseClusterBackupGVK)
		failed.SetNamespace(d.Namespace)
		failed.SetName(backup)
		if err := c.Client.Delete(ctx, failed); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("delete backup %s: %w", name, err)
		}
		if err := Eventually(ctx, 5*time.Minute, 5*time.Second, "backup "+name+" deleted", func() error {
			_, err := Get(ctx, c.Client, DatabaseClusterBackupGVK, d.Namespace, backup)
			if apierrors.IsNotFound(err) {
				return nil
			}
			return errors.Join(err, errors.New("still there"))
		}); err != nil {
			return err
		}
	}
}

const backupSucceeded = "Succeeded"

func backupState(b *unstructured.Unstructured) string {
	s, _, _ := unstructured.NestedString(b.Object, "status", "state")
	return s
}

func backupDone(state string) bool {
	return state == backupSucceeded || state == "Failed" || state == "Error"
}

// waitBackup waits until the on-demand backup of d is done, and returns
// its state.
func waitBackup(ctx context.Context, c *Cluster, d *Database, backup string) (string, error) {
	var state string
	err := Eventually(ctx, 20*time.Minute, 10*time.Second, "backup "+d.Namespace+"/"+backup, func() error {
		b, err := Get(ctx, c.Client, DatabaseClusterBackupGVK, d.Namespace, backup)
		if err != nil {
			return err
		}
		if state = backupState(b); !backupDone(state) {
			return fmt.Errorf("it is %q", state)
		}
		return nil
	})
	return state, err
}

// waitNoBackupRunning waits until no backup of d runs, such as one a v1
// schedule started.
func waitNoBackupRunning(ctx context.Context, c *Cluster, d *Database) error {
	return Eventually(ctx, 20*time.Minute, 10*time.Second, "no backup of "+d.Key()+" running", func() error {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(DatabaseClusterBackupGVK.GroupVersion().WithKind(DatabaseClusterBackupGVK.Kind + "List"))
		if err := c.Client.List(ctx, list, client.InNamespace(d.Namespace)); err != nil {
			return err
		}
		for _, b := range list.Items {
			cluster, _, _ := unstructured.NestedString(b.Object, "spec", "dbClusterName")
			if cluster == d.Name && !backupDone(backupState(&b)) {
				return fmt.Errorf("backup %s is %q", b.GetName(), backupState(&b))
			}
		}
		return nil
	})
}

func mapSlice[T, U any](in []T, f func(T) U) []U {
	out := make([]U, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

func patchConfigMap(ctx context.Context, c client.Client, ns, name string, data map[string]string) error {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("v1")
	u.SetKind("ConfigMap")
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u); err != nil {
		return fmt.Errorf("get ConfigMap %s/%s: %w", ns, name, err)
	}
	patch := client.MergeFrom(u.DeepCopy())
	for k, v := range data {
		if err := unstructured.SetNestedField(u.Object, v, "data", k); err != nil {
			return fmt.Errorf("set %s: %w", k, err)
		}
	}
	if err := c.Patch(ctx, u, patch); err != nil {
		return fmt.Errorf("patch ConfigMap %s/%s: %w", ns, name, err)
	}
	return nil
}

// parallel runs fns at once and joins their errors.
func parallel(fns ...func() error) error {
	errs := make([]error, len(fns))
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() { errs[i] = fn() })
	}
	wg.Wait()
	return errors.Join(errs...)
}
