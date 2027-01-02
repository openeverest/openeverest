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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

const (
	testNS     = "db-a"
	systemNS   = "everest-system"
	dcUID      = "dc-uid-1"
	crUID      = "cr-uid-1"
	migration  = "mig-1"
	pinnedInit = "docker.io/percona/percona-server-mongodb-operator:1.23.1"
)

//nolint:gochecknoglobals // a constant.
var psmdbGVK = schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}

// newCR returns a PSMDB custom resource as v1 leaves it after switch.
func newCR(name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"crVersion": "1.23.1",
			"initImage": pinnedInit,
			"secrets": map[string]any{
				"users":         "everest-secrets-" + name,
				"encryptionKey": name + "-mongodb-encryption-key",
			},
			"backup": map[string]any{
				"enabled":  true,
				"storages": map[string]any{"s3-main": map[string]any{"type": "s3"}},
				"pitr":     map[string]any{"enabled": true},
			},
			"pmm": map[string]any{"enabled": true, "image": "percona/pmm-client:3"},
		},
		"status": map[string]any{"state": "ready"},
	}}
	u.SetGroupVersionKind(psmdbGVK)
	u.SetNamespace(testNS)
	u.SetName(name)
	u.SetUID(types.UID(crUID + "-" + name))
	return u
}

// newDatabase returns the database name of the plan, a PSMDB replica set
// whose Instance has no monitoring.
func newDatabase(name string) *Database {
	in := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"providerRef": map[string]any{"name": "percona-server-mongodb"},
			"backup":      map[string]any{"enabled": true, "classRef": map[string]any{"name": "psmdb"}},
		},
	}}
	in.SetGroupVersionKind(InstanceGVK())
	in.SetNamespace(testNS)
	in.SetName(name)
	in.SetAnnotations(map[string]string{instance.AnnotationAdoptedFromUID: dcUID + "-" + name})
	return &Database{
		Plan: planfile.DatabasePlan{
			Namespace: testNS, Name: name, Engine: "psmdb",
			Instance: planfile.InstancePath(testNS, name),
			Handover: []kube.ObjRef{{
				APIVersion: psmdbGVK.GroupVersion().String(), Kind: psmdbGVK.Kind,
				Namespace: testNS, Name: name, UID: types.UID(crUID + "-" + name),
			}},
			StripPaths:   []string{"/spec/backup/storages", "/spec/backup/pitr", "/spec/notThere"},
			InitImagePin: &planfile.PinPlan{Field: "/spec/initImage", Image: pinnedInit},
			Restarts:     planfile.RestartImpact{Replicas: 1, Pods: 1, SingleReplica: true},
			Backup:       &planfile.BackupPlan{Storages: []string{"s3-main"}},
		},
		Instance: in,
		Copies: []planfile.SecretCopy{{SecretCopy: instance.SecretCopy{
			Namespace: testNS, Source: name + "-encryption-v1", Target: name + "-mongodb-encryption-key", Holds: "the key the data is encrypted with",
		}}},
	}
}

func secret(name string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testNS, Name: name}, Data: make(map[string][]byte)}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

// newContext returns the context of steps over c, with its output.
func newContext(t *testing.T, c client.Client) (*steps.Context, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	store := state.NewStore(c, systemNS)
	_, err := store.Update(t.Context(), func(p *state.Progress) error {
		p.MigrationID = migration
		p.State = state.StateSwitched
		return nil
	})
	require.NoError(t, err)
	return &steps.Context{
		Client:   c,
		Progress: store,
		Ledger:   state.NewLedgerStore(state.NewBlobStore(c, systemNS), store, t.TempDir()),
		Out:      steps.NewPrinter(&out, false, nil),
		Workdir:  t.TempDir(),
	}, &out
}

func testOptions() Options {
	return Options{
		MigrationID: migration, SystemNamespace: systemNS,
		Timeout: 2 * time.Second, BackupTimeout: time.Second, Poll: 10 * time.Millisecond,
		StablePolls: 2, NotControlledGrace: 50 * time.Millisecond, ConnectionTimeout: 50 * time.Millisecond,
		IdleGrace: 500 * time.Millisecond,
	}.withDefaults()
}

func TestHandoverOps(t *testing.T) {
	t.Parallel()

	cr := newCR("orders")
	cr.SetResourceVersion("42")
	const owner = `{"apiVersion":"core.openeverest.io/v1","kind":"Instance","name":"orders",` +
		`"uid":"instance-uid","controller":true,"blockOwnerDeletion":true}`
	const guards = `{"op":"test","path":"/metadata/uid","value":"cr-uid-1-orders"},
		{"op":"test","path":"/metadata/resourceVersion","value":"42"},`
	monitor := func(d *Database) {
		require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, []any{map[string]any{"name": "pmm"}}, "spec", "monitoring", "destinations"))
	}

	testCases := []struct {
		name   string
		mutate func(cr *unstructured.Unstructured, d *Database)
		strip  []string
		want   string
	}{
		{
			name:  "strips what is set, turns PMM off for an unmonitored Instance, and adds the controller",
			strip: []string{"/spec/backup/pitr", "/spec/notThere", "/spec/backup/storages"},
			want: `[` + guards + `
				{"op":"remove","path":"/spec/backup/storages"},
				{"op":"remove","path":"/spec/backup/pitr"},
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			// Never to v1's definition of s3-main, which the binlog
			// collector would write under until the provider renders its
			// own: the provider turns the PITR on again.
			name: "turns PXC's PITR off when it strips v1's PITR storage, even with the Instance's PITR on",
			mutate: func(cr *unstructured.Unstructured, d *Database) {
				pxcPITR(t, cr)
				pitrOn(t, d, "s3-main")
			},
			strip: []string{"/spec/backup/storages/s3-main-pitr"},
			want: `[` + guards + `
				{"op":"remove","path":"/spec/backup/storages/s3-main-pitr"},
				{"op":"replace","path":"/spec/backup/pitr/enabled","value":false},
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "turns PXC's PITR off when it strips its storage and the Instance has no PITR",
			mutate: func(cr *unstructured.Unstructured, _ *Database) {
				pxcPITR(t, cr)
			},
			strip: []string{"/spec/backup/storages/s3-main-pitr"},
			want: `[` + guards + `
				{"op":"remove","path":"/spec/backup/storages/s3-main-pitr"},
				{"op":"replace","path":"/spec/backup/pitr/enabled","value":false},
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "turns PXC's PITR off when the Instance's PITR storage is stripped too",
			mutate: func(cr *unstructured.Unstructured, d *Database) {
				pxcPITR(t, cr)
				pitrOn(t, d, "s3-main")
			},
			strip: []string{"/spec/backup/storages/s3-main-pitr", "/spec/backup/storages/s3-main"},
			want: `[` + guards + `
				{"op":"remove","path":"/spec/backup/storages/s3-main-pitr"},
				{"op":"remove","path":"/spec/backup/storages/s3-main"},
				{"op":"replace","path":"/spec/backup/pitr/enabled","value":false},
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "leaves PXC's PITR whose storage stays",
			mutate: func(cr *unstructured.Unstructured, d *Database) {
				pxcPITR(t, cr)
				pitrOn(t, d, "s3-main")
			},
			strip: []string{"/spec/backup/schedule"},
			want: `[` + guards + `
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "turns PMM off with nothing to strip, as for PG",
			want: `[` + guards + `
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "keeps PMM of a monitored Instance, and appends to the owner references",
			mutate: func(cr *unstructured.Unstructured, d *Database) {
				monitor(d)
				cr.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "x", UID: "x"}})
			},
			want: `[` + guards + `
				{"op":"add","path":"/metadata/ownerReferences/-","value":` + owner + `}
			]`,
		},
		{
			name: "turns PMM off when the plan drops the database's monitoring",
			mutate: func(_ *unstructured.Unstructured, d *Database) {
				monitor(d)
				d.Plan.Dropped = []planfile.Note{{
					Object: "DatabaseCluster db-a/orders", Field: "spec.monitoring.monitoringConfigName", Message: "PMM 2 isn't supported",
				}}
			},
			want: `[` + guards + `
				{"op":"replace","path":"/spec/pmm/enabled","value":false},
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
		{
			name: "leaves PMM that is off",
			mutate: func(cr *unstructured.Unstructured, _ *Database) {
				require.NoError(t, unstructured.SetNestedField(cr.Object, false, "spec", "pmm", "enabled"))
			},
			want: `[` + guards + `
				{"op":"add","path":"/metadata/ownerReferences","value":[` + owner + `]}
			]`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cr := cr.DeepCopy()
			d := newDatabase("orders")
			d.Instance.SetUID("instance-uid")
			if tc.mutate != nil {
				tc.mutate(cr, d)
			}
			ops, _ := handoverOps(cr, d.Instance, tc.strip, d.pmmOff())
			got, err := json.Marshal(ops)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(got))
		})
	}
}

// pxcPITR gives cr v1's PXC backups: a storage, and PITR on a storage of
// its own.
func pxcPITR(t *testing.T, cr *unstructured.Unstructured) {
	t.Helper()
	storage := func(bucket string) map[string]any {
		return map[string]any{"type": "s3", "s3": map[string]any{"bucket": bucket, "credentialsSecret": "s3-main"}}
	}
	backup := map[string]any{
		"pitr":     map[string]any{"enabled": true, "storageName": "s3-main-pitr"},
		"storages": map[string]any{"s3-main": storage("b/orders"), "s3-main-pitr": storage("b/orders/pitr")},
	}
	require.NoError(t, unstructured.SetNestedField(cr.Object, backup, "spec", "backup"))
}

// pitrOn enables PITR on the Instance's storage name.
func pitrOn(t *testing.T, d *Database, name string) {
	t.Helper()
	storages := []any{
		map[string]any{"storageRef": map[string]any{"name": "other"}},
		map[string]any{"storageRef": map[string]any{"name": name}, "pitr": map[string]any{"enabled": true}},
	}
	require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, storages, "spec", "backup", "storages"))
}

func TestSortForRemoval(t *testing.T) {
	t.Parallel()

	got := sortForRemoval([]string{"/spec/a/1", "/spec/a", "/spec/a/10", "/spec/a/2", "/spec/b", "/spec/a/2"})
	assert.Equal(t, []string{"/spec/b", "/spec/a/10", "/spec/a/2", "/spec/a/1", "/spec/a"}, got)
}

func TestCopySecret(t *testing.T) {
	t.Parallel()

	cp := planfile.SecretCopy{SecretCopy: instance.SecretCopy{
		Namespace: testNS, Source: "keys-v1", Target: "orders-mongodb-encryption-key", Holds: "the key the data is encrypted with",
	}}
	src := secret("keys-v1", map[string]string{"encryption-key": "k1"})
	// ourCopy is the copy of an earlier run, whose data changed since.
	ourCopy := secret(cp.Target, map[string]string{"encryption-key": "k2"})
	ourCopy.Annotations = map[string]string{state.CreatedByAnnotation: migration, CopiedFromAnnotation: "keys-v1"}
	testCases := []struct {
		name    string
		target  *corev1.Secret
		reads   []string
		dryRun  bool
		created bool
		err     string
	}{
		{name: "creates the copy", created: true},
		{name: "a dry run creates nothing", dryRun: true, created: true},
		{name: "keeps a copy with the same data", target: secret(cp.Target, map[string]string{"encryption-key": "k1"})},
		{
			name:   "refuses to replace another encryption key",
			target: secret(cp.Target, map[string]string{"encryption-key": "k2"}),
			err: "the Secret db-a/orders-mongodb-encryption-key exists with other data than keys-v1, which holds the key the data is encrypted with, " +
				"and the provider would read it instead. adopt didn't create it, and the cluster doesn't read it: " +
				"if nothing else does either, as when it is a leftover, delete it, then run adopt again",
		},
		{
			name:   "refuses to replace its own copy that changed",
			target: ourCopy,
			err: "adopt copied keys-v1 to it in an earlier run, and one of the two changed since. " +
				"Neither the cluster nor the provider reads the copy until the Instance exists: " +
				"delete it, then run adopt again, which copies keys-v1 again",
		},
		{
			name:   "never says to delete a Secret the cluster reads",
			target: ourCopy,
			reads:  []string{"keys-v1", cp.Target},
			err: "The cluster reads it, as its custom resource names it, while the plan has it read keys-v1: " +
				"don't delete or change either Secret, and report it",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := []client.Object{src.DeepCopy()}
			if tc.target != nil {
				objs = append(objs, tc.target.DeepCopy())
			}
			c := v1test.NewClient(t, nil, objs...)
			created, err := copySecret(t.Context(), c, cp, migration, tc.reads, tc.dryRun)
			if tc.err != "" {
				require.ErrorIs(t, err, errDifferentData)
				assert.ErrorContains(t, err, tc.err)
				if slices.Contains(tc.reads, cp.Target) {
					assert.NotContains(t, err.Error(), "delete it")
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.created, created)
			got := &corev1.Secret{}
			err = c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: cp.Target}, got)
			if tc.dryRun {
				assert.True(t, apierrors.IsNotFound(err), "a dry run creates nothing")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, src.Data, got.Data)
			if tc.created {
				assert.Equal(t, state.ManagedBy, got.Labels[state.ManagedByLabel])
				assert.Equal(t, migration, got.Annotations[state.CreatedByAnnotation])
				assert.Equal(t, "keys-v1", got.Annotations[CopiedFromAnnotation])
			}
		})
	}
}

func TestAdmissionStepReportsEveryRefusal(t *testing.T) {
	t.Parallel()

	a, b, ok := newDatabase("a"), newDatabase("b"), newDatabase("ok")
	objs := []client.Object{
		secret("a-encryption-v1", map[string]string{"k": "1"}),
		secret("b-encryption-v1", map[string]string{"k": "1"}),
		secret("b-mongodb-encryption-key", map[string]string{"k": "other"}),
		secret("ok-encryption-v1", map[string]string{"k": "1"}),
		newCR("a"), newCR("b"), newCR("ok"),
	}
	var dryRuns int
	c := interceptor.NewClient(v1test.NewClient(t, nil, objs...), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok {
				// The progress record.
				return c.Create(ctx, obj, opts...)
			}
			co := &client.CreateOptions{}
			co.ApplyOptions(opts)
			require.Equal(t, []string{metav1.DryRunAll}, co.DryRun, "admission creates nothing")
			dryRuns++
			if obj.GetName() == "a" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "core.openeverest.io", Resource: "instances"}, "a",
					errors.New("spec.components.engine.replicas: must be at least 1"),
				)
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	sc, _ := newContext(t, c)
	err := AdmissionStep([]*Database{a, b, ok}, migration).Run(t.Context(), sc)
	require.ErrorIs(t, err, report.ErrPrecondition)
	require.ErrorContains(t, err, "db-a/a: the Instance is refused")
	require.ErrorContains(t, err, "must be at least 1")
	require.ErrorContains(t, err, "db-a/b: the Secret db-a/b-mongodb-encryption-key exists with other data")
	assert.NotContains(t, err.Error(), "db-a/ok")
	assert.Equal(t, 5, dryRuns, "the copies of a and ok, and the three Instances")
}

func TestCompareSnapshots(t *testing.T) {
	t.Parallel()

	before := &state.Snapshot{
		CR:   kube.ObjRef{Kind: "PerconaServerMongoDB", UID: "cr"},
		PVCs: map[string]types.UID{"data-0": "p0", "data-1": "p1"},
		Pods: []state.PodRecord{
			{Name: "rs0-0", UID: "u0", Restarts: map[string]int32{"mongod": 0}},
			{Name: "rs0-1", UID: "u1", Restarts: map[string]int32{"mongod": 1}},
			{Name: "rs0-2", UID: "u2", Restarts: map[string]int32{"mongod": 0}},
		},
		Credentials: map[string]map[string]string{"users": {"ADMIN_PASSWORD": "h1", "ADMIN_USER": "h2"}},
	}
	testCases := []struct {
		name      string
		mutate    func(*state.Snapshot)
		problems  []string
		notes     []string
		replaced  []string
		restarted []string
	}{
		{name: "nothing changed"},
		{
			name: "pods replaced and restarted, keys added",
			mutate: func(s *state.Snapshot) {
				s.Pods[0].UID = "new"
				s.Pods[1].Restarts["mongod"] = 2
				s.Pods = s.Pods[:2]
				s.Credentials["users"]["URI"] = "h3"
			},
			notes:     []string{"the operator added keys to Secret users: URI"},
			replaced:  []string{"rs0-0", "rs0-2"},
			restarted: []string{"rs0-1"},
		},
		{
			name: "what adoption must keep",
			mutate: func(s *state.Snapshot) {
				s.CR.UID = "other"
				delete(s.PVCs, "data-0")
				s.PVCs["data-1"] = "p1-new"
				s.Credentials["users"]["ADMIN_PASSWORD"] = "other"
				delete(s.Credentials["users"], "ADMIN_USER")
			},
			problems: []string{
				"the PerconaServerMongoDB was re-created (uid other, was cr)",
				"PVC data-0 is gone",
				"PVC data-1 was re-created (uid p1-new, was p1)",
				"Secret users has another ADMIN_PASSWORD",
				"Secret users lost key ADMIN_USER",
			},
		},
		{
			name:     "a credentials Secret gone",
			mutate:   func(s *state.Snapshot) { delete(s.Credentials, "users") },
			problems: []string{"Secret users is gone"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(before)
			require.NoError(t, err)
			after := &state.Snapshot{}
			require.NoError(t, json.Unmarshal(raw, after))
			if tc.mutate != nil {
				tc.mutate(after)
			}
			c := compareSnapshots(before, after, nil)
			assert.Equal(t, tc.problems, c.problems)
			assert.Equal(t, tc.notes, c.notes)
			assert.Equal(t, tc.replaced, c.replaced)
			assert.Equal(t, tc.restarted, c.restarted)
		})
	}
}

// TestCompareSnapshotsPMMToken: the provider removes the PMM token from
// the users Secret of a database unmonitored under v2, which verify
// accepts then only; any other key lost still fails.
func TestCompareSnapshotsPMMToken(t *testing.T) {
	t.Parallel()

	for _, engine := range []inventory.Engine{inventory.EnginePXC, inventory.EnginePSMDB} {
		token := pmmTokenKeys(engine)
		require.Len(t, token, 1, engine)
		before := &state.Snapshot{Credentials: map[string]map[string]string{"users": {"root": "h1", token[0]: "h2"}}}
		after := &state.Snapshot{Credentials: map[string]map[string]string{"users": {"root": "h1"}}}

		droppable := map[string][]string{"users": token}
		c := compareSnapshots(before, after, droppable)
		assert.Empty(t, c.problems, "%s: monitoring dropped", engine)
		assert.Equal(t, []string{"the provider removed key " + token[0] + " from Secret users: the database is unmonitored under v2"}, c.notes)

		c = compareSnapshots(before, after, nil)
		assert.Equal(t, []string{"Secret users lost key " + token[0]}, c.problems, "%s: monitoring kept", engine)

		c = compareSnapshots(before, after, map[string][]string{"other": token})
		assert.Equal(t, []string{"Secret users lost key " + token[0]}, c.problems, "%s: the token may go from the users Secret only", engine)

		delete(after.Credentials["users"], "root")
		c = compareSnapshots(before, after, droppable)
		assert.Equal(t, []string{"Secret users lost key root"}, c.problems, "%s: another key lost", engine)
	}
	assert.Empty(t, pmmTokenKeys(inventory.EnginePostgreSQL), "PG's token is in a Secret of its own, not among the credentials")
}

// TestPMMTokenDroppableOnlyWhenUnmonitored: verify lets the token go
// only when the plan leaves the database unmonitored.
func TestPMMTokenDroppableOnlyWhenUnmonitored(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	assert.True(t, d.pmmOff(), "an Instance with no monitoring destination")
	require.NoError(t, unstructured.SetNestedSlice(d.Instance.Object, []any{map[string]any{"name": "pmm"}}, "spec", "monitoring", "destinations"))
	assert.False(t, d.pmmOff(), "an Instance with a monitoring destination")
}

// adoptionCluster returns a cluster with the database d after switch: its
// custom resource, its pod and PVC, and its Secrets.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func adoptionCluster(t *testing.T, d *Database) client.WithWatch {
	t.Helper()
	return v1test.NewClient(t, nil, adoptionClusterObjects(d)...)
}

// adoptionClusterObjects returns the objects of adoptionCluster.
func adoptionClusterObjects(d *Database) []client.Object {
	name := d.Plan.Name
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNS, Name: name + "-rs0-0", UID: "pod-0",
		Labels:          map[string]string{"app.kubernetes.io/instance": name},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: name + "-rs0", UID: "sts"}},
	}}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: testNS, Name: "mongod-data-" + name + "-rs0-0", UID: "pvc-0",
		Labels: map[string]string{"app.kubernetes.io/instance": name},
	}}
	return []client.Object{
		newCR(name), pod, pvc,
		secret(name+"-encryption-v1", map[string]string{"encryption-key": "k1"}),
		secret("everest-secrets-"+name, map[string]string{
			"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "s3cret",
		}),
		secret(name+"-ssl", map[string]string{"tls.crt": "cert", "ca.crt": "ca"}),
	}
}

func runSteps(t *testing.T, sc *steps.Context, d *Database, res *Result, ids ...string) error {
	t.Helper()
	for _, s := range Steps(d, testOptions(), res) {
		for _, id := range ids {
			if s.ID != id {
				continue
			}
			if err := s.Run(t.Context(), sc); err != nil {
				return err
			}
			if s.Verify != nil {
				if err := s.Verify(t.Context(), sc); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func TestAdoptHandsTheClusterOver(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, out := newContext(t, c)
	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))

	p, err := sc.Progress.Load(t.Context())
	require.NoError(t, err)
	dp := p.Database(testNS, "orders")
	require.NotNil(t, dp)
	assert.Equal(t, state.DBAdopting, dp.State, "past the point of no return")
	assert.Equal(t, state.StateAdopting, p.State)
	assert.Equal(t, StepHandover, dp.Step)

	in, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "orders")
	require.NoError(t, err)
	assert.Equal(t, migration, in.GetAnnotations()[state.CreatedByAnnotation])
	assert.Equal(t, in.GetUID(), dp.InstanceUID)

	cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	want := []metav1.OwnerReference{{
		APIVersion: "core.openeverest.io/v1", Kind: "Instance", Name: "orders", UID: in.GetUID(),
		Controller: new(true), BlockOwnerDeletion: new(true),
	}}
	assert.Equal(t, want, cr.GetOwnerReferences())
	// The spec is v1's still: the v1 fields v2 doesn't render are the
	// provider's, whose first apply removes them.
	_, has, _ := unstructured.NestedMap(cr.Object, "spec", "backup", "storages")
	assert.True(t, has, "the handover leaves the v1 storages to the provider")
	enabled, _, _ := unstructured.NestedBool(cr.Object, "spec", "pmm", "enabled")
	assert.True(t, enabled, "the handover leaves PMM to the provider")
	// The fake client keeps no managed fields: the envtest of the
	// handover checks the provider owns them (TestHandoverRollsOnce).
	assert.Contains(t, out.String(), "give /spec/backup/storages to provider-percona-server-mongodb")
	assert.Contains(t, out.String(), "make Instance orders the controller of PerconaServerMongoDB db-a/orders")

	// Run again, as after a crash: nothing changes.
	rv := cr.GetResourceVersion()
	require.NoError(t, runSteps(t, sc, d, res, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))
	cr, err = kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
	require.NoError(t, err)
	assert.Equal(t, rv, cr.GetResourceVersion(), "the handover is done once")
}

func TestAdoptRefuses(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name  string
		setup func(t *testing.T, c client.Client)
		step  string
		err   string
	}{
		{
			name: "an Instance that adopts another database",
			setup: func(t *testing.T, c client.Client) {
				t.Helper()
				in := newDatabase("orders").Instance.DeepCopy()
				in.SetAnnotations(nil)
				require.NoError(t, c.Create(t.Context(), in))
			},
			step: StepCreateInstance,
			err:  "an Instance db-a/orders exists that the tool didn't create for this database",
		},
		{
			name: "a cluster another object controls",
			setup: func(t *testing.T, c client.Client) {
				t.Helper()
				cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
				require.NoError(t, err)
				cr.SetOwnerReferences([]metav1.OwnerReference{{
					APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseCluster", Name: "orders", UID: "dc", Controller: new(true),
				}})
				require.NoError(t, c.Update(t.Context(), cr))
			},
			step: StepHandover,
			err:  "PerconaServerMongoDB db-a/orders is controlled by DatabaseCluster orders (uid dc)",
		},
		{
			name: "a cluster re-created since prepare",
			setup: func(t *testing.T, c client.Client) {
				t.Helper()
				cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
				require.NoError(t, err)
				require.NoError(t, c.Delete(t.Context(), cr))
				cr = newCR("orders")
				cr.SetUID("another")
				require.NoError(t, c.Create(t.Context(), cr))
			},
			step: StepHandover,
			err:  "was re-created since prepare",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			c := adoptionCluster(t, d)
			sc, _ := newContext(t, c)
			tc.setup(t, c)
			ids := []string{StepCopySecrets, StepSnapshot, StepCreateInstance}
			if tc.step == StepHandover {
				ids = append(ids, StepHandover)
			}
			err := runSteps(t, sc, d, &Result{}, ids...)
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestWaitReadyFailsOnResourceNotControlled(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance))
	setInstanceStatus(t, c, "orders", map[string]any{"conditions": []any{
		map[string]any{
			"type": "Synced", "status": "False", "reason": "ResourceNotControlled", "lastTransitionTime": "2026-12-14T18:00:00Z",
			"message": "PerconaServerMongoDB db-a/orders exists and the Instance does not control it",
		},
	}})
	err := runSteps(t, sc, d, &Result{}, StepWaitReady)
	require.ErrorIs(t, err, errNotControlled)
	assert.ErrorContains(t, err, "PerconaServerMongoDB db-a/orders exists and the Instance does not control it")
}

func setInstanceStatus(t *testing.T, c client.Client, name string, status map[string]any) {
	t.Helper()
	in, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, name)
	require.NoError(t, err)
	in.Object["status"] = status
	require.NoError(t, c.Update(t.Context(), in))
}

func TestVerify(t *testing.T) {
	t.Parallel()

	// keptCluster is what the provider leaves of a database it took over
	// as it should: the pin dropped, and the pod replaced.
	keptCluster := func(t *testing.T, c client.Client) {
		t.Helper()
		cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
		require.NoError(t, err)
		unstructured.RemoveNestedField(cr.Object, "spec", "initImage")
		require.NoError(t, c.Update(t.Context(), cr))
		replacePod(t, c)
	}
	testCases := []struct {
		name   string
		mutate func(t *testing.T, c client.Client)
		// conn is the password of the connection details; none are
		// published when it is "-".
		conn string
		// pin is the pin switch recorded in the ledger, if any.
		pin  *state.PinRecord
		err  string
		note string
	}{
		{
			name:   "kept",
			mutate: keptCluster,
		},
		{
			name: "a credential changed",
			mutate: func(t *testing.T, c client.Client) {
				t.Helper()
				s := secret("everest-secrets-orders", map[string]string{
					"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "new",
				})
				require.NoError(t, c.Update(t.Context(), s))
			},
			err: "Secret everest-secrets-orders has another MONGODB_DATABASE_ADMIN_PASSWORD",
		},
		{
			name:   "the init image still pinned",
			mutate: func(*testing.T, client.Client) {},
			err:    "the init image switch pinned is still set (/spec/initImage: " + pinnedInit + ")",
		},
		{
			name:   "the init image set before switch",
			mutate: func(t *testing.T, c client.Client) { t.Helper(); replacePod(t, c) },
			pin:    &state.PinRecord{Field: "/spec/initImage", Image: pinnedInit, Previous: pinnedInit},
			note:   "/spec/initImage was set to " + pinnedInit + " before switch, and stays",
		},
		{
			name:   "the pin switch recorded still set",
			mutate: func(*testing.T, client.Client) {},
			pin:    &state.PinRecord{Field: "/spec/initImage", Image: pinnedInit},
			err:    "the init image switch pinned is still set (/spec/initImage: " + pinnedInit + ")",
		},
		{
			name: "the image switch recorded, not the plan's, still set",
			mutate: func(t *testing.T, c client.Client) {
				t.Helper()
				cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
				require.NoError(t, err)
				require.NoError(t, unstructured.SetNestedField(cr.Object, "percona/init:running", "spec", "initImage"))
				require.NoError(t, c.Update(t.Context(), cr))
			},
			pin: &state.PinRecord{Field: "/spec/initImage", Image: "percona/init:running"},
			err: "the init image switch pinned is still set (/spec/initImage: percona/init:running)",
		},
		{
			name:   "connection details with another password",
			mutate: keptCluster,
			conn:   "not-the-database's",
			err:    `the password of user "databaseAdmin" in the connection details orders-conn is none of the database's credentials`,
		},
		{
			name:   "no connection details",
			mutate: keptCluster,
			conn:   "-",
			err:    "the Instance published no connection details within",
		},
		{
			name: "a PVC re-created",
			mutate: func(t *testing.T, c client.Client) {
				t.Helper()
				keptCluster(t, c)
				pvc := &corev1.PersistentVolumeClaim{}
				require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "mongod-data-orders-rs0-0"}, pvc))
				require.NoError(t, c.Delete(t.Context(), pvc))
				pvc.ResourceVersion, pvc.UID = "", "pvc-0-new"
				require.NoError(t, c.Create(t.Context(), pvc))
			},
			err: "PVC mongod-data-orders-rs0-0 was re-created (uid pvc-0-new, was pvc-0)",
		},
		{
			name: "no pod runs",
			mutate: func(t *testing.T, c client.Client) {
				t.Helper()
				keptCluster(t, c)
				pod := &corev1.Pod{}
				require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "orders-rs0-0"}, pod))
				require.NoError(t, c.Delete(t.Context(), pod))
			},
			err: "no pod of db-a/orders runs",
		},
		{
			name: "a TLS certificate renewed",
			mutate: func(t *testing.T, c client.Client) {
				t.Helper()
				keptCluster(t, c)
				require.NoError(t, c.Update(t.Context(), secret("orders-ssl", map[string]string{"tls.crt": "new", "ca.crt": "ca"})))
			},
			err: "Secret orders-ssl has another tls.crt (a TLS certificate: a renewed one, as cert-manager makes, loses no data",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			c := adoptionCluster(t, d)
			sc, out := newContext(t, c)
			require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover))
			conn := secret("orders-conn", map[string]string{"username": "databaseAdmin", "password": "s3cret"})
			switch {
			case tc.name == "a credential changed":
				conn.Data["password"] = []byte("new")
			case tc.conn != "" && tc.conn != "-":
				conn.Data["password"] = []byte(tc.conn)
			}
			if tc.conn != "-" {
				require.NoError(t, c.Create(t.Context(), conn))
				setInstanceStatus(t, c, "orders", map[string]any{"connectionSecretRef": map[string]any{"name": "orders-conn"}})
			}
			if tc.pin != nil {
				pin := *tc.pin
				pin.Object = kube.ObjRef{APIVersion: psmdbGVK.GroupVersion().String(), Kind: psmdbGVK.Kind, Namespace: testNS, Name: "orders", UID: types.UID(crUID + "-orders")}
				require.NoError(t, sc.Ledger.Save(t.Context(), &state.Ledger{SystemNamespaceUID: "system", Pins: []state.PinRecord{pin}}))
			}
			tc.mutate(t, c)

			res := &Result{}
			err := runSteps(t, sc, d, res, StepVerify)
			p, perr := sc.Progress.Load(t.Context())
			require.NoError(t, perr)
			dp := p.Database(testNS, "orders")
			if tc.err != "" {
				require.ErrorIs(t, err, report.ErrVerification)
				require.ErrorContains(t, err, tc.err)
				assert.Equal(t, state.DBVerificationFailed, dp.State)
				assert.Contains(t, dp.Error, tc.err)
				f := report.FailureOf(err)
				require.NotNil(t, f)
				assert.False(t, f.RerunSafe)
				return
			}
			require.NoError(t, err)
			if tc.note != "" {
				assert.Contains(t, strings.Join(res.Notes, "\n"), tc.note)
			}
			assert.Equal(t, state.DBAdopted, dp.State)
			assert.Equal(t, state.StateAdopted, p.State)
			assert.Equal(t, []string{"orders-rs0-0"}, dp.ReplacedPods)
			assert.Equal(t, []string{"orders-rs0-0"}, res.ReplacedPods)
			assert.Contains(t, out.String(), "the connection details orders-conn hold the password of user databaseAdmin")
		})
	}
}

func replacePod(t *testing.T, c client.Client) {
	t.Helper()
	pod := &corev1.Pod{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: testNS, Name: "orders-rs0-0"}, pod))
	require.NoError(t, c.Delete(t.Context(), pod))
	pod.ResourceVersion, pod.UID = "", "pod-0-new"
	require.NoError(t, c.Create(t.Context(), pod))
}

func TestBackup(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)

	// A provider that completes each backup at once.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go complete(t, c, done)

	res := &Result{}
	require.NoError(t, runSteps(t, sc, d, res, StepBackup))
	assert.Equal(t, []string{"orders-post-adoption-s3-main"}, res.Backups)

	b, err := kube.Get(t.Context(), c, backupGVK, testNS, "orders-post-adoption-s3-main")
	require.NoError(t, err)
	spec, _, _ := unstructured.NestedMap(b.Object, "spec")
	want := map[string]any{
		"origin":     map[string]any{"type": "Instance", "instanceRef": map[string]any{"name": "orders"}},
		"classRef":   map[string]any{"name": "psmdb"},
		"storageRef": map[string]any{"name": "s3-main"},
	}
	assert.Equal(t, want, spec)
}

// complete marks every Backup of c Succeeded, until done.
func complete(t *testing.T, c client.Client, done chan struct{}) {
	t.Helper()
	settle(t, c, done, "Succeeded")
}

// settle sets the state of every new Backup of c to s, until done.
func settle(t *testing.T, c client.Client, done chan struct{}, s string) {
	t.Helper()
	ctx := context.Background()
	for {
		select {
		case <-done:
			return
		case <-time.After(5 * time.Millisecond):
		}
		l, err := kube.List(ctx, c, backupGVK, testNS)
		if err != nil {
			continue
		}
		for i := range l {
			if have, _, _ := unstructured.NestedString(l[i].Object, "status", "state"); have == "" {
				l[i].Object["status"] = map[string]any{"state": s}
				_ = c.Update(ctx, &l[i])
			}
		}
	}
}

func TestDatabasesSmallestFirst(t *testing.T) {
	t.Parallel()

	big, small := newDatabase("big"), newDatabase("small")
	big.Plan.Restarts.Pods = 5
	small.Plan.SecretCopies = []planfile.SecretCopy{
		{SecretCopy: instance.SecretCopy{Namespace: testNS, Source: "u", Target: "everest-secrets-small"}},
		{SecretCopy: instance.SecretCopy{Namespace: testNS, Source: "k", Target: "small-mongodb-keyfile"}},
	}
	big.Plan.SecretCopies = nil
	p := &planfile.Plan{
		Instances: []*unstructured.Unstructured{big.Instance, small.Instance},
		Databases: []planfile.DatabasePlan{big.Plan, small.Plan},
	}
	dbs, err := Databases(p)
	require.NoError(t, err)
	require.Len(t, dbs, 2)
	assert.Equal(t, "db-a/small", dbs[0].Key())
	assert.Equal(t, small.Plan.SecretCopies, dbs[0].Copies, "the copies of the database's plan")
	assert.Empty(t, dbs[1].Copies)

	p.Instances = p.Instances[:1]
	_, err = Databases(p)
	assert.ErrorContains(t, err, "the plan has no Instance for db-a/small")
}

// pgDatabase returns an unmonitored PG database whose plan strips nothing,
// as plan does for PG: the CRD requires the pgBackRest repos, so v1's
// stay.
func pgDatabase(t *testing.T) (*Database, *unstructured.Unstructured) {
	t.Helper()
	gvk, ok := inventory.EnginePostgreSQL.PerconaGVK()
	require.True(t, ok)
	cr := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"crVersion": "2.8.2",
			"backups": map[string]any{"pgbackrest": map[string]any{
				"repos": []any{map[string]any{"name": "repo1", "s3": map[string]any{"bucket": "bucket-1"}}},
			}},
			"pmm": map[string]any{"enabled": true, "image": "percona/pmm-client:3"},
		},
	}}
	cr.SetGroupVersionKind(gvk)
	cr.SetNamespace(testNS)
	cr.SetName("pg")
	cr.SetUID("pg-uid")
	d := newDatabase("pg")
	d.Plan.Engine = string(inventory.EnginePostgreSQL)
	d.Plan.Handover = []kube.ObjRef{kube.RefOf(cr)}
	d.Plan.StripPaths = nil
	d.Plan.InitImagePin = nil
	d.Copies = nil
	return d, cr
}

func TestAdmissionDryRunsTheHandover(t *testing.T) {
	t.Parallel()

	// requireRepos stands for the PG CRD, which requires pgBackRest repos.
	requireRepos := func(obj client.Object) error {
		u, ok := obj.(*unstructured.Unstructured)
		if !ok {
			return nil
		}
		if repos, _, _ := unstructured.NestedSlice(u.Object, "spec", "backups", "pgbackrest", "repos"); len(repos) == 0 {
			return apierrors.NewInvalid(schema.GroupKind{Group: "pgv2.percona.com", Kind: "PerconaPGCluster"}, u.GetName(), nil)
		}
		return nil
	}
	testCases := []struct {
		name  string
		strip []string
		err   string
	}{
		{name: "v1's repos stay, PMM goes off"},
		{
			name:  "a plan that strips the repos",
			strip: []string{"/spec/backups/pgbackrest/repos"},
			err:   "db-a/pg: the handover of PerconaPGCluster db-a/pg is refused: PerconaPGCluster.pgv2.percona.com \"pg\" is invalid",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d, cr := pgDatabase(t)
			d.Plan.StripPaths = tc.strip
			var admitted *unstructured.Unstructured
			c := interceptor.NewClient(v1test.NewClient(t, nil, cr.DeepCopy()), interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
					po := &client.PatchOptions{}
					po.ApplyOptions(opts)
					require.Equal(t, []string{metav1.DryRunAll}, po.DryRun, "admission changes nothing")
					// What the API server validates: the CR with the patch
					// applied.
					data, err := p.Data(obj)
					require.NoError(t, err)
					jp, err := jsonpatch.DecodePatch(data)
					require.NoError(t, err)
					current, err := json.Marshal(obj)
					require.NoError(t, err)
					patched, err := jp.Apply(current)
					if err != nil {
						return apierrors.NewInvalid(cr.GroupVersionKind().GroupKind(), obj.GetName(), nil)
					}
					admitted = &unstructured.Unstructured{}
					require.NoError(t, json.Unmarshal(patched, &admitted.Object))
					if err := requireRepos(admitted); err != nil {
						return err
					}
					return c.Patch(ctx, obj, p, opts...)
				},
			})
			sc, _ := newContext(t, c)
			err := AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc)
			if tc.err != "" {
				require.ErrorIs(t, err, report.ErrPrecondition)
				require.ErrorContains(t, err, tc.err)
			} else {
				require.NoError(t, err)
				require.NotNil(t, admitted, "the handover is submitted as a dry run")
				repos, _, _ := unstructured.NestedSlice(admitted.Object, "spec", "backups", "pgbackrest", "repos")
				assert.Len(t, repos, 1, "v1's repos stay")
				enabled, has, _ := unstructured.NestedBool(admitted.Object, "spec", "pmm", "enabled")
				assert.True(t, has)
				assert.False(t, enabled, "PMM goes off in the handover patch")
				owner := metav1.GetControllerOf(admitted)
				require.NotNil(t, owner)
				assert.Equal(t, "Instance", owner.Kind)
			}
			got, err := kube.Get(t.Context(), c, cr.GroupVersionKind(), testNS, "pg")
			require.NoError(t, err)
			assert.Equal(t, cr.Object["spec"], got.Object["spec"], "the dry run changed nothing")
			assert.Empty(t, got.GetOwnerReferences())
		})
	}
}

// TestUsersSecret: the PMM token may go from the Secret the custom
// resource names for its users, or the operator's default, only.
func TestUsersSecret(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	cr := newCR("orders")
	assert.Equal(t, "everest-secrets-orders", d.usersSecret(cr))
	unstructured.RemoveNestedField(cr.Object, "spec", "secrets", "users")
	assert.Equal(t, "orders-secrets", d.usersSecret(cr), "the operator's default")

	d.Plan.Engine = "pxc"
	require.NoError(t, unstructured.SetNestedField(cr.Object, "pxc-users", "spec", "secretsName"))
	assert.Equal(t, "pxc-users", d.usersSecret(cr))
	d.Plan.Engine = "postgresql"
	assert.Empty(t, d.usersSecret(cr), "PG's users each have a Secret, without the token")
}
