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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

func TestSplitImage(t *testing.T) {
	t.Parallel()
	for image, want := range map[string][2]string{
		"percona/percona-server-mongodb-operator:1.23.1":                {"percona/percona-server-mongodb-operator", "1.23.1"},
		"docker.io/percona/percona-server-mongodb-operator:1.23.1":      {"percona/percona-server-mongodb-operator", "1.23.1"},
		"registry.local:5000/percona/percona-xtradb-cluster-operator":   {"percona/percona-xtradb-cluster-operator", ""},
		"localhost/percona/percona-postgresql-operator:2.8.0@sha256:ab": {"percona/percona-postgresql-operator", "2.8.0"},
		"docker.io/library/busybox:1.36":                                {"busybox", "1.36"},
	} {
		repo, tag := splitImage(image)
		assert.Equal(t, want, [2]string{repo, tag}, image)
	}
}

func TestOperatorEngine(t *testing.T) {
	t.Parallel()
	pod := func(init, container string) *corev1.Pod {
		p := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: container}}}}
		if init != "" {
			p.Spec.InitContainers = []corev1.Container{{Image: init}}
		}
		return p
	}
	assert.Equal(t, inventory.EnginePSMDB, operatorEngine(pod("", "percona/percona-server-mongodb-operator:1.24.0")))
	assert.Equal(t, inventory.EnginePXC, operatorEngine(pod("", "docker.io/percona/percona-xtradb-cluster-operator:v1.19.0")))
	assert.Empty(t, operatorEngine(pod("percona/percona-server-mongodb-operator:1.23.1", "percona/percona-server-mongodb:7.0")),
		"a database pod runs the operator image as its init container",
	)
	assert.Empty(t, operatorEngine(pod("", "percona/percona-postgresql-operator:2.3.1-ppg16-postgres")),
		"the PostgreSQL operator's repository held database images",
	)
}

func TestIsDatabasePod(t *testing.T) {
	t.Parallel()
	owned := func(kind string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{Kind: kind, Name: "x", UID: "u", Controller: new(true)}}
	}
	db := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: owned("StatefulSet")}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: "percona/percona-server-mongodb:7.0"}}}}
	assert.True(t, isDatabasePod(db))
	job := db.DeepCopy()
	job.OwnerReferences = owned("Job")
	assert.False(t, isDatabasePod(job), "a backup Job's pod")
	bare := db.DeepCopy()
	bare.OwnerReferences = nil
	assert.False(t, isDatabasePod(bare))
	done := db.DeepCopy()
	done.Status.Phase = corev1.PodSucceeded
	assert.False(t, isDatabasePod(done))
	op := db.DeepCopy()
	op.OwnerReferences = owned("ReplicaSet")
	op.Spec.Containers[0].Image = "percona/percona-server-mongodb-operator:1.23.1"
	assert.False(t, isDatabasePod(op), "an operator")
}

func TestCoreValues(t *testing.T) {
	t.Parallel()
	v1 := map[string]any{
		"server": map[string]any{
			"tls":     map[string]any{"enabled": true, "secret": map[string]any{"name": "my-tls"}},
			"service": map[string]any{"type": "LoadBalancer"},
			"image":   "ghcr.io/openeverest/openeverest:1.17.1",
		},
		"ingress":     map[string]any{"enabled": true},
		"telemetry":   false,
		"dbNamespace": map[string]any{"enabled": false},
		"olm":         map[string]any{"install": true},
	}
	got, dropped := coreValues(v1)
	assert.Equal(t, map[string]any{
		"server": map[string]any{
			"tls":     map[string]any{"enabled": true, "secret": map[string]any{"name": "my-tls"}},
			"service": map[string]any{"type": "LoadBalancer"},
		},
		"ingress":   map[string]any{"enabled": true},
		"telemetry": map[string]any{"enabled": false},
	}, got,
	)
	assert.Equal(t, []string{"dbNamespace.enabled", "olm.install", "server.image"}, dropped)

	on, name := serverTLS(v1)
	assert.True(t, on)
	assert.Equal(t, "my-tls", name)
	on, name = serverTLS(nil)
	assert.False(t, on)
	assert.NotEmpty(t, name, "the chart's default name")
}

func TestReleaseAction(t *testing.T) {
	t.Parallel()
	platform := platformObjects("everest-system", "my-tls")
	for _, tc := range []struct {
		ref  kube.ObjRef
		want releaseObjectAction
	}{
		{kube.ObjRef{APIVersion: "apiextensions.k8s.io/v1", Kind: "CustomResourceDefinition", Name: "databaseclusters.everest.percona.com"}, actionKeepCRD},
		{kube.ObjRef{APIVersion: "everest.percona.com/v1alpha1", Kind: "DataImporter", Name: "x"}, actionKeepV1Object},
		{kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: "everest-olm"}, actionNamespace},
		{kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "everest-system", Name: "everest-accounts"}, actionKeepPlatform},
		{kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "everest-system", Name: "my-tls"}, actionKeepPlatform},
		{kube.ObjRef{APIVersion: "v1", Kind: "ConfigMap", Namespace: "everest-system", Name: "everest-rbac"}, actionKeepPlatform},
		{kube.ObjRef{APIVersion: "v1", Kind: "ConfigMap", Namespace: "other", Name: "everest-rbac"}, actionDelete},
		{kube.ObjRef{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "everest-system", Name: "everest-server"}, actionDelete},
		{kube.ObjRef{APIVersion: "apiregistration.k8s.io/v1", Kind: "APIService", Name: "v1.packages.operators.coreos.com"}, actionDelete},
	} {
		assert.Equal(t, tc.want, releaseAction(tc.ref, platform), "%s %s", tc.ref.Kind, tc.ref.Name)
	}
}

func TestFinalizers(t *testing.T) {
	t.Parallel()
	assert.True(t, v1Finalizer("DatabaseCluster", "everest.percona.com/upstream-cluster-cleanup"))
	assert.True(t, v1Finalizer("DatabaseCluster", "foregroundDeletion"))
	assert.False(t, v1Finalizer("BackupStorage", inUseProtection))
	assert.False(t, v1Finalizer("DatabaseCluster", "example.com/other"))
	assert.True(t, backupFinalizer("PerconaServerMongoDBBackup", "percona.com/delete-backup"))
	assert.True(t, backupFinalizer("PerconaXtraDBClusterBackup", "delete-backup"))
	assert.False(t, backupFinalizer("PerconaServerMongoDBBackup", "percona.com/other"))
}

func TestActions(t *testing.T) {
	t.Parallel()
	hook := kube.ObjRef{APIVersion: "admissionregistration.k8s.io/v1", Kind: "ValidatingWebhookConfiguration", Name: "everest-operator"}
	server := kube.ObjRef{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "everest-system", Name: "everest-server", UID: "s"}
	sub := kube.ObjRef{APIVersion: "operators.coreos.com/v1alpha1", Kind: "Subscription", Namespace: "db", Name: "psmdb"}
	psmdb := kube.ObjRef{APIVersion: "psmdb.percona.com/v1", Kind: "PerconaServerMongoDB", Namespace: "db", Name: "db1", UID: "p"}
	accounts := kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "everest-system", Name: "everest-accounts"}
	dbNS := kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: "db"}
	olmNS := kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: "everest-olm"}
	record := kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "everest-system", Name: "sh.helm.release.v1.everest.v1"}
	got := Actions(ActionsInput{
		Ledger: &state.Ledger{
			Webhooks:   []kube.ObjRef{hook},
			Workloads:  []state.WorkloadRecord{{ObjRef: server, Replicas: 1}},
			OLM:        []state.OLMRecord{{Namespace: "db", Subscriptions: []state.SubscriptionRecord{{ObjRef: sub}}}},
			PerconaCRs: []state.PerconaCRRecord{{ObjRef: psmdb, Engine: "psmdb"}},
			V1Releases: []state.ReleaseRecord{{
				Name: "everest", Namespace: "everest-system",
				Objects: []kube.ObjRef{server, accounts, dbNS, olmNS}, Records: []kube.ObjRef{record},
			}},
		},
		Plan: &planfile.Plan{Databases: []planfile.DatabasePlan{{
			Namespace: "db", Name: "db1", Engine: "psmdb",
			InitImagePin: &planfile.PinPlan{Field: "/spec/initImage", Image: "percona/percona-server-mongodb-operator:1.23.1"},
		}}},
		Lock:            &planfile.Lock{V1: planfile.V1Lock{DBNamespaces: []string{"db"}}, Extensions: []planfile.ChartLock{{Chart: "provider-percona-server-mongodb", Version: "0.7.0"}}},
		SystemNamespace: "everest-system",
	})
	type key struct {
		step string
		verb planfile.Verb
		name string
	}
	keys := make([]key, 0, len(got))
	for _, a := range got {
		assert.Equal(t, state.PhaseSwitch, a.Phase)
		assert.NotEmpty(t, a.Why)
		keys = append(keys, key{a.Step, a.Verb, a.Object.Name})
	}
	for _, want := range []key{
		{StepFreezeV1, planfile.VerbDelete, "everest-operator"},
		{StepFreezeV1, planfile.VerbScale, "everest-server"},
		{StepPinInitImages, planfile.VerbPatch, "db1"},
		{StepRemoveOLM, planfile.VerbDelete, "psmdb"},
		{StepRemoveV1Release, planfile.VerbDelete, "everest-server"},
		{StepRemoveV1Release, planfile.VerbPatch, "db"},
		{StepRemoveV1Release, planfile.VerbDelete, "everest-olm"},
		{StepRemoveV1Release, planfile.VerbDelete, "sh.helm.release.v1.everest.v1"},
	} {
		assert.Contains(t, keys, want)
	}
	for _, a := range got {
		if a.Step == StepRemoveV1Release {
			assert.NotEqual(t, "everest-accounts", a.Object.Name, "the platform objects are handed over, not deleted")
		}
	}
}

func TestNoControllers(t *testing.T) {
	t.Parallel()
	cr := func(name string, owners ...metav1.OwnerReference) *unstructured.Unstructured {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(psmdbGVK())
		u.SetNamespace("db")
		u.SetName(name)
		u.SetUID(types.UID(name + "-uid"))
		u.SetOwnerReferences(owners)
		return u
	}
	free := cr("free", metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "cm", UID: "cm-uid"})
	controlled := cr("controlled", metav1.OwnerReference{APIVersion: "apps/v1", Kind: "Deployment", Name: "other", UID: "d-uid", Controller: new(true)})
	c := fake.NewClientBuilder().WithObjects(free, controlled).Build()
	record := func(u *unstructured.Unstructured) state.PerconaCRRecord {
		return state.PerconaCRRecord{ObjRef: kube.RefOf(u), Engine: "psmdb"}
	}
	gone := record(cr("gone"))

	require.NoError(t, noControllers(t.Context(), c, []state.PerconaCRRecord{record(free), gone}))
	err := noControllers(t.Context(), c, []state.PerconaCRRecord{record(free), record(controlled)})
	require.ErrorIs(t, err, report.ErrVerification)
	assert.Contains(t, err.Error(), "db/controlled (by Deployment other)")
}
