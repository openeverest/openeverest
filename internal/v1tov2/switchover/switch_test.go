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

package switchover

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Environment of the child process of the crash tests.
const (
	fixtureEnv = "V1TOV2_TEST_FIXTURE"
)

// engine returns an engine of the fixture's steps over cfg, through a
// transport injecting faults, and the transport.
func (f *fixture) engine(t *testing.T, cfg *rest.Config, faults steps.Faults, out *bytes.Buffer) (*steps.Engine, *steps.Transport) {
	t.Helper()
	tr := steps.NewTransport(faults, nil, os.Exit, os.Stderr)
	wrapped := tr.Wrap(cfg)
	c := kubetest.Client(t, wrapped)
	return &steps.Engine{
		Context:   f.stepsContext(c, wrapped, out),
		Faults:    faults,
		Transport: tr,
		Host:      "test/1",
	}, tr
}

// run runs switch on the fixture.
func (f *fixture) run(t *testing.T, cfg *rest.Config) string {
	t.Helper()
	var out bytes.Buffer
	e, _ := f.engine(t, cfg, nil, &out)
	err := e.Run(t.Context(), state.PhaseSwitch, f.testSteps())
	require.NoError(t, err, out.String())
	return out.String()
}

func TestSwitch(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	f := newFixture(t, cfg, false)
	out := f.run(t, cfg)
	assertSwitched(t, f)
	assert.Contains(t, out, "[switch 14/14] Verify the databases")
	assert.Contains(t, out, "1 database pods, none replaced or restarted")
	// The APIService broken before switch started is left as it is, and
	// switch completes through it.
	assert.Contains(t, out, "part of the cluster's API is broken already, and switch leaves it so")
	assert.Contains(t, out, "v1beta1."+staleGroup)

	// Each step, run again once done, changes nothing (but apply-crds and
	// the installs, which apply again by design, and check-overlap, which
	// guards the install and finds v2's objects once it is done).
	var buf bytes.Buffer
	e, tr := f.engine(t, cfg, nil, &buf)
	sc := *e.Context
	sc.Scope = state.PhaseSwitch
	for _, s := range f.testSteps() {
		if slices.Contains([]string{ledger.StepApplyCRDs, ledger.StepCheckOverlap, ledger.StepInstallCore, ledger.StepInstallProviders}, s.ID) {
			continue
		}
		tr.SetStep("switch/" + s.ID)
		require.NoError(t, s.Run(t.Context(), &sc), "%s again: %s", s.ID, buf.String())
		assert.Zero(t, tr.Mutations(), "%s again writes: %s", s.ID, buf.String())
	}
	tr.SetStep("")
	assertSwitched(t, f)

	// The whole phase again: every step is done.
	out = f.run(t, cfg)
	assert.Equal(t, 14, strings.Count(out, "done earlier"), out)
}

// TestSwitchLeavesV2Alone runs switch where v2's everest-server replaced
// v1's since prepare, as when switch runs again after install-core: it
// must neither scale nor delete it.
func TestSwitchLeavesV2Alone(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	f := newFixture(t, cfg, true)
	out := f.run(t, cfg)
	assertSwitched(t, f)
	assert.Contains(t, out, "another Deployment has its name now")
	assert.Contains(t, out, "another object has its name now")
}

// TestSwitchRefusesOverlap runs switch where an object v1 didn't render
// has the name of one v2 does: switch stops before installing v2, and
// completes once it is gone.
func TestSwitchRefusesOverlap(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	f := newFixture(t, cfg, false)
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "v2-server"}}
	require.NoError(t, f.c.Create(t.Context(), foreign))

	var out bytes.Buffer
	e, _ := f.engine(t, cfg, nil, &out)
	err := e.Run(t.Context(), state.PhaseSwitch, f.testSteps())
	require.Error(t, err, out.String())
	assert.Contains(t, err.Error(), "switch/"+ledger.StepCheckOverlap)
	assert.Contains(t, err.Error(), "1 objects that v2 installs exist already, and Helm would refuse to install over them: ConfigMap "+f.sys+"/v2-server (release "+f.release+")")
	records, err := helmx.Records(t.Context(), f.c, f.sys, f.release)
	require.NoError(t, err)
	assert.Empty(t, records, "v2 isn't installed")

	require.NoError(t, f.c.Delete(t.Context(), foreign))
	out2 := f.run(t, cfg)
	assert.Contains(t, out2, "none of the 4 objects v2 installs exists; the core release leaves out 5 kept from v1")
	assertSwitched(t, f)
}

// TestSwitchResumes interrupts switch at every step, after it and in the
// middle of it, then runs it again to the end.
func TestSwitchResumes(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	mutating := []string{
		ledger.StepSnapshot, ledger.StepFreezeV1, ledger.StepOwnerAudit, ledger.StepDetach, ledger.StepPinInitImages, ledger.StepRemoveOLM, ledger.StepApplyCRDs,
		ledger.StepRemoveV1Release, ledger.StepCreatePlatform, ledger.StepInstallCore, ledger.StepInstallProviders,
	}
	faults := make([]string, 0, 2*len(f0Steps())+4)
	for _, s := range f0Steps() {
		faults = append(faults, "crash-after:switch/"+s)
	}
	for _, s := range mutating {
		faults = append(faults, "crash-mid:switch/"+s+":1")
	}
	faults = append(faults, "crash-mid:switch/"+ledger.StepOwnerAudit+":2", "crash-mid:switch/"+ledger.StepRemoveV1Release+":3",
		"crash-mid:switch/"+ledger.StepInstallCore+":2", "crash-mid:switch/"+ledger.StepInstallCore+":3",
	)
	for _, fault := range faults {
		t.Run(strings.NewReplacer(":", "_", "/", "_").Replace(fault), func(t *testing.T) {
			t.Parallel()
			if kubetest.IsSubprocess(t) {
				crashChild(t, cfg)
				return
			}
			f := newFixture(t, cfg, false)
			saved, err := json.Marshal(f.save())
			require.NoError(t, err)
			code, out := kubetest.Subprocess(t, cfg, steps.FaultEnv+"="+fault, fixtureEnv+"="+string(saved))
			require.Equal(t, steps.ExitCrash, code, out)
			assert.Contains(t, out, "fault injection: crash")
			if strings.HasPrefix(fault, "crash-mid:switch/"+ledger.StepInstallCore+":") {
				// Whatever Helm wrote, the ledger recorded the release first.
				l, err := f.ledgerStore(f.c).Load(t.Context())
				require.NoError(t, err)
				records, err := helmx.Records(t.Context(), f.c, f.sys, f.release)
				require.NoError(t, err)
				t.Logf("%d Helm records, ledger: %+v", len(records), l.V2Releases)
				if len(records) > 0 {
					require.Len(t, l.V2Releases, 1, "the release is recorded before Helm writes anything")
					assert.Equal(t, state.ReleaseRecord{Name: f.release, Namespace: f.sys, Chart: "openeverest", Version: "2.0.0", Status: "pending-install"}, l.V2Releases[0])
				}
				if fault == "crash-mid:switch/"+ledger.StepInstallCore+":3" {
					assert.NotEmpty(t, records, "the crash comes after Helm wrote its record")
				}
			}

			out2 := f.run(t, cfg)
			if fault != "crash-after:switch/"+ledger.StepVerify {
				assert.Contains(t, out2, "Resuming switch at step", out2)
			}
			assertSwitched(t, f)
		})
	}
}

// crashChild runs switch, in the child process, on the fixture its parent
// built, with the fault of its environment.
func crashChild(t *testing.T, cfg *rest.Config) {
	t.Helper()
	faults, err := steps.FaultsFromEnv()
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal([]byte(os.Getenv(fixtureEnv)), &f.saved))
	f.restore(t, cfg)
	var out bytes.Buffer
	e, _ := f.engine(t, cfg, faults, &out)
	err = e.Run(t.Context(), state.PhaseSwitch, f.testSteps())
	t.Fatalf("the fault didn't crash: %v\n%s", err, out.String())
}

func f0Steps() []string {
	ids := make([]string, 0, 14)
	for _, s := range Steps(Options{}) {
		ids = append(ids, s.ID)
	}
	return ids
}

// assertSwitched checks what switch promises on the fixture.
func assertSwitched(t *testing.T, f *fixture) {
	t.Helper()
	ctx := t.Context()
	c := f.c
	l, err := f.ledgerStore(c).Load(ctx)
	require.NoError(t, err)

	p, err := state.NewStore(c, f.sys).Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, state.StepDone, p.Phases[state.PhaseSwitch].State)

	// The pods were recorded once, and are untouched.
	require.NotNil(t, l.SwitchSnapshot)
	require.Len(t, l.SwitchSnapshot.Pods, 1)
	assert.Equal(t, int32(2), l.SwitchSnapshot.Pods[0].Restarts["mongod"])

	// v1's webhook, operator and server are gone; v2's server, if any,
	// is left alone.
	assert.Nil(t, f.get(t, hookGVK(), "", "everest-operator-"+f.sys))
	assert.Nil(t, f.get(t, deployGVK(), f.sys, "everest-operator"))
	server := &appsv1.Deployment{}
	err = c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: "everest-server"}, server)
	if f.decoy {
		require.NoError(t, err, "v2's server survives")
		assert.Equal(t, int32(1), *server.Spec.Replicas, "v2's server isn't scaled")
	} else {
		assert.True(t, apierrors.IsNotFound(err), "v1's server is deleted")
	}

	// The server's Service is v2's controller's, at v1's address, and no
	// Helm release's: an upgrade of the core chart can't delete it.
	if f.server != nil {
		svc := &corev1.Service{}
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(f.server), svc))
		assert.Equal(t, f.server.UID, svc.UID, "the same Service")
		assert.Equal(t, f.server.Spec.ClusterIP, svc.Spec.ClusterIP)
		require.Len(t, svc.Spec.Ports, 1)
		assert.NotZero(t, svc.Spec.Ports[0].NodePort)
		assert.Equal(t, f.server.Spec.Ports[0].NodePort, svc.Spec.Ports[0].NodePort, "its node port")
		assert.Equal(t, common.ServerSelectorLabels(), svc.Spec.Selector, "v2's server")
		assert.Equal(t, common.ServerServiceValue, svc.Labels[common.ServerServiceLabel])
		assert.NotContains(t, svc.Annotations, helmReleaseNameAnnotation)
		assert.NotEqual(t, helmManagedBy, svc.Labels[managedByLabel])
	}

	// Owner references to v1 objects are gone, others stay; the
	// credentials got v2's labels; all of it is recorded.
	sec := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.db, Name: "everest-secrets-db1"}, sec))
	require.Len(t, sec.OwnerReferences, 1)
	assert.Equal(t, "ConfigMap", sec.OwnerReferences[0].Kind)
	creds := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.db, Name: "s3-creds"}, creds))
	assert.Empty(t, creds.OwnerReferences)
	assert.Equal(t, "s3", creds.Labels["openeverest.io/credentials"])
	bk := f.get(t, psmdbBkGVK(), f.db, "db1-b1")
	require.NotNil(t, bk)
	assert.Empty(t, bk.GetOwnerReferences(), "the backup no longer goes with its DatabaseClusterBackup")
	assert.Empty(t, bk.GetFinalizers(), "deleting the backup resource no longer deletes its data")
	stripped := make(map[string]int)
	for _, r := range l.StrippedOwnerRefs {
		stripped[r.Object.Kind+"/"+r.Object.Name] = len(r.OwnerRefs)
	}
	wantStripped := map[string]int{
		"PerconaServerMongoDB/db1": 1, "Secret/everest-secrets-db1": 1, "Secret/s3-creds": 1, "PerconaServerMongoDBBackup/db1-b1": 1,
	}
	assert.Equal(t, wantStripped, stripped)
	require.Len(t, l.AddedLabels, 1)
	assert.Equal(t, "s3-creds", l.AddedLabels[0].Object.Name)

	// v1's finalizers are gone, but the storage's in-use protection.
	assert.Equal(t, []string{"example.com/keep"}, f.get(t, dcGVK(), f.db, "db1").GetFinalizers())
	assert.Equal(t, []string{inUseProtection}, f.get(t, bsGVK(), f.db, "s3").GetFinalizers())
	finalizers := make(map[string][]string)
	for _, r := range l.StrippedFinalizers {
		finalizers[r.Object.Kind+"/"+r.Object.Name] = r.Finalizers
	}
	assert.Equal(t, map[string][]string{
		"DatabaseCluster/db1":               {"everest.percona.com/upstream-cluster-cleanup", "foregroundDeletion"},
		"BackupStorage/s3":                  {"everest.percona.com/other"},
		"DatabaseClusterBackup/db1-b1":      {"everest.percona.com/dbb-storage-protection"},
		"PerconaServerMongoDBBackup/db1-b1": {"percona.com/delete-backup"},
	}, finalizers,
	)

	// The init image is pinned, as the provider's field manager.
	cr := f.get(t, psmdbGVK(), f.db, "db1")
	img, _, _ := unstructured.NestedString(cr.Object, "spec", "initImage")
	assert.Equal(t, v1InitImage, img)
	assert.True(t, slices.ContainsFunc(cr.GetManagedFields(), func(m metav1.ManagedFieldsEntry) bool {
		return m.Manager == "provider-"+f.provider && strings.Contains(m.FieldsV1.GetRawString(), "initImage")
	}), "the provider's field manager owns the pin",
	)
	assert.Nil(t, metav1.GetControllerOf(cr), "adopt makes its Instance the controller of the Percona cluster")
	require.Len(t, l.Pins, 1)
	assert.Equal(t, state.PinRecord{Object: l.PerconaCRs[0].ObjRef, Field: "/spec/initImage", Image: v1InitImage, CRVersion: "1.23.1"}, l.Pins[0])

	// OLM and its operator are gone; the providers' CRDs are applied.
	assert.Nil(t, f.get(t, subGVK(), f.db, "percona-server-mongodb-operator"))
	assert.Nil(t, f.get(t, csvGVK(), f.db, "percona-server-mongodb-operator.v1.23.1"))
	assert.Nil(t, f.get(t, ogGVK(), f.db, "everest"))
	assert.Nil(t, f.get(t, deployGVK(), f.db, "percona-server-mongodb-operator"))
	assert.NotNil(t, f.get(t, crdGVK(), "", "widgets.switchover.test"))

	// The releases are gone object by object: CRDs, v1 objects, platform
	// objects and the DB and system namespaces stay.
	assert.Nil(t, f.get(t, cmGVK(), f.sys, "v1-thing"))
	shared := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: "everest-shared"}, shared))
	assert.Equal(t, "v2", shared.Data["from"], "v2 installs anew what both releases render")
	assert.NotNil(t, f.get(t, crdGVK(), "", "databaseclusters.everest.percona.com"))
	db := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.db}, db))
	assert.Nil(t, db.DeletionTimestamp)
	assert.NotContains(t, db.Annotations, helmReleaseNameAnnotation)
	assert.NotContains(t, db.Labels, managedByLabel)
	sysNS := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.sys}, sysNS))
	assert.Equal(t, l.SystemNamespaceUID, sysNS.UID)
	olm := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: f.olmNS}, olm); err == nil {
		assert.NotNil(t, olm.DeletionTimestamp, "the namespace with nothing of its own is deleted")
	}
	mon := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.monNS}, mon))
	assert.Nil(t, mon.DeletionTimestamp, "the namespace with a pod of its own is kept")
	assert.NotContains(t, mon.Annotations, helmReleaseNameAnnotation)
	records, err := helmx.Records(ctx, c, f.sys, f.release)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "2.0.0", records[0].Version, "only v2's record is left under the shared name")
	dbRecords, err := helmx.Records(ctx, c, f.db, "")
	require.NoError(t, err)
	assert.Empty(t, dbRecords)

	// v1's platform objects are left as they are; v2's are created under
	// v2's names, marked as switch's, with the accounts converted and the
	// plan's ConfigMaps. The TLS Secret is handed over in place.
	for _, name := range []string{names.V1(names.Accounts), names.V1(names.JWT)} {
		s := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: name}, s))
		assert.Equal(t, f.release, s.Annotations[helmReleaseNameAnnotation], "%s is v1's, untouched", name)
	}
	v1Accounts := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V1(names.Accounts)}, v1Accounts))
	assert.Equal(t, "true", v1Accounts.Annotations["insecure-password/admin"])
	assert.Contains(t, string(v1Accounts.Data["users.yaml"]), "v1-admin-password")
	tls := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: "my-tls"}, tls))
	assert.NotContains(t, tls.Annotations, helmReleaseNameAnnotation)
	assert.Equal(t, resourcePolicyKeep, tls.Annotations[resourcePolicyAnnotation])
	for _, name := range []string{names.V2(names.JWT), names.V2(names.Blocklist)} {
		assert.Nil(t, f.get(t, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, f.sys, name), "%s isn't carried over", name)
	}
	progress, err := state.NewStore(c, f.sys).Load(ctx)
	require.NoError(t, err)
	v2Accounts := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V2(names.Accounts)}, v2Accounts))
	assert.Equal(t, progress.MigrationID, v2Accounts.Annotations[state.CreatedByAnnotation])
	assert.NotContains(t, v2Accounts.Annotations, "insecure-password/admin")
	users := string(v2Accounts.Data["users.yaml"])
	assert.NotContains(t, users, "v1-admin-password", "v2's accounts hold no plain text")
	assert.Contains(t, users, "$pbkdf2-sha256$i=4096$", "alice's v1 hash, wrapped")
	assert.Contains(t, users, "$pbkdf2-sha256$i=600000$", "admin's password, hashed")
	initial := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V2(names.InitialAdminPassword)}, initial))
	assert.Equal(t, "v1-admin-password", string(initial.Data["password"]))
	v1RBAC := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V1(names.RBAC)}, v1RBAC))
	assert.Equal(t, map[string]string{"enabled": "true", "policy.csv": "v1"}, v1RBAC.Data, "v1's RBAC policy is left as it is")
	rbac := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V2(names.RBAC)}, rbac))
	assert.Equal(t, map[string]string{"enabled": "true", "policy.csv": "v2"}, rbac.Data)
	assert.NotContains(t, rbac.Annotations, helmReleaseNameAnnotation)
	assert.Equal(t, progress.MigrationID, rbac.Annotations[state.CreatedByAnnotation])
	assert.Equal(t, progress.MigrationID, sysNS.Annotations[contract.SwitchedAnnotation])
	assert.Equal(t, common.OriginV1, sysNS.Labels[common.OriginLabel], "telemetry reports a migrated install")
	dbNS := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.db}, dbNS))
	assert.Equal(t, common.ManagedNamespaceValue, dbNS.Labels[common.ManagedNamespaceLabel], "v2 manages the DB namespace")

	// v2 is installed with v1's values, without the platform objects, and
	// with a ClusterIP Service of its own: v1's LoadBalancer is the one
	// kept, so switch makes no second load balancer.
	v2 := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: "v2-server"}, v2))
	assert.Equal(t, "true", v2.Data["tls"])
	assert.Equal(t, "ClusterIP", v2.Data["service"])
	own := &corev1.Service{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: f.sys, Name: names.V2ServerService}, own))
	assert.Equal(t, corev1.ServiceTypeClusterIP, own.Spec.Type)
	assert.Equal(t, f.release, own.Annotations[helmReleaseNameAnnotation])
	assert.Equal(t, f.release, v2.Annotations[helmReleaseNameAnnotation])
	assert.NotNil(t, f.get(t, providerGVK(), "", f.provider))
	require.Len(t, l.V2Releases, 2)
	assert.Equal(t, f.release, l.V2Releases[0].Name)
	assert.Equal(t, "provider-percona-server-mongodb", l.V2Releases[1].Name)
	assert.Equal(t, records[0].Secret.UID, l.V2Releases[0].Records[len(l.V2Releases[0].Records)-1].UID)
}

type schemaGVK = schema.GroupVersionKind

func hookGVK() schemaGVK {
	return schemaGVK{Group: "admissionregistration.k8s.io", Version: "v1", Kind: "ValidatingWebhookConfiguration"}
}

func deployGVK() schemaGVK { return schemaGVK{Group: "apps", Version: "v1", Kind: "Deployment"} }

func cmGVK() schemaGVK { return schemaGVK{Version: "v1", Kind: "ConfigMap"} }
