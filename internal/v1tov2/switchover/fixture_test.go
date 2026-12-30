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
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/release"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/ledger"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

// Kinds of the fixture.
func dcGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseCluster"}
}

func dcbGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "DatabaseClusterBackup"}
}

func bsGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "BackupStorage"}
}

func psmdbGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}
}

func psmdbBkGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDBBackup"}
}

func subGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "Subscription"}
}

func csvGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "ClusterServiceVersion"}
}

func ipGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "InstallPlan"}
}

func ogGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1", Kind: "OperatorGroup"}
}

// testCRD is the CRD a test provider chart bundles.
const testCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.switchover.test
spec:
  group: switchover.test
  names: {kind: Widget, listKind: WidgetList, plural: widgets, singular: widget}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              size: {type: integer, description: "added by the new operator"}
`

var crdsOnce sync.Once //nolint:gochecknoglobals // the CRDs are the envtest's, shared by the tests

// installCRDs installs the CRDs of the kinds of the fixture, once.
func installCRDs(t *testing.T, cfg *rest.Config, c client.Client) {
	t.Helper()
	crdsOnce.Do(func() {
		crds := []struct {
			gvk    schema.GroupVersionKind
			plural string
			scope  string
			status bool
		}{
			{dcGVK(), "databaseclusters", "Namespaced", false},
			{dcbGVK(), "databaseclusterbackups", "Namespaced", false},
			{bsGVK(), "backupstorages", "Namespaced", false},
			{psmdbGVK(), "perconaservermongodbs", "Namespaced", true},
			{psmdbBkGVK(), "perconaservermongodbbackups", "Namespaced", false},
			{subGVK(), "subscriptions", "Namespaced", false},
			{csvGVK(), "clusterserviceversions", "Namespaced", false},
			{ipGVK(), "installplans", "Namespaced", false},
			{ogGVK(), "operatorgroups", "Namespaced", false},
			{providerGVK(), "providers", "Cluster", false},
		}
		for _, crd := range crds {
			version := map[string]any{
				"name": crd.gvk.Version, "served": true, "storage": true,
				"schema": map[string]any{"openAPIV3Schema": map[string]any{
					"type": "object", "x-kubernetes-preserve-unknown-fields": true,
				}},
			}
			if crd.status {
				version["subresources"] = map[string]any{"status": make(map[string]any)}
			}
			u := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "apiextensions.k8s.io/v1",
				"kind":       "CustomResourceDefinition",
				"metadata":   map[string]any{"name": crd.plural + "." + crd.gvk.Group},
				"spec": map[string]any{
					"group": crd.gvk.Group,
					"names": map[string]any{
						"kind": crd.gvk.Kind, "listKind": crd.gvk.Kind + "List",
						"plural": crd.plural, "singular": strings.ToLower(crd.gvk.Kind),
					},
					"scope":    crd.scope,
					"versions": []any{version},
				},
			}}
			if err := c.Create(t.Context(), u); err != nil && !apierrors.IsAlreadyExists(err) {
				require.NoError(t, err)
			}
		}
		for _, crd := range crds {
			require.Eventually(t, func() bool {
				l := &unstructured.UnstructuredList{}
				l.SetGroupVersionKind(crd.gvk.GroupVersion().WithKind(crd.gvk.Kind + "List"))
				return c.List(t.Context(), l) == nil
			}, 30*time.Second, 200*time.Millisecond, "the CRD of %s", crd.gvk.Kind,
			)
		}
		brokenAPIService(t, cfg, c)
	})
}

// staleGroup is the group of an APIService whose Service doesn't exist,
// as a metrics-server left behind leaves: discovery fails for it, in every
// test, from before any switch starts, which switch must leave as it is.
const staleGroup = "metrics.switchover.test"

// brokenAPIService registers an APIService served by a Service that
// doesn't exist, and waits until discovery fails for its group.
func brokenAPIService(t *testing.T, cfg *rest.Config, c client.Client) {
	t.Helper()
	a := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiregistration.k8s.io/v1",
		"kind":       "APIService",
		"metadata":   map[string]any{"name": "v1beta1." + staleGroup},
		"spec": map[string]any{
			"group": staleGroup, "version": "v1beta1", "groupPriorityMinimum": int64(100), "versionPriority": int64(100),
			"insecureSkipTLSVerify": true, "service": map[string]any{"namespace": "default", "name": "missing-metrics"},
		},
	}}
	if err := c.Create(t.Context(), a); err != nil && !apierrors.IsAlreadyExists(err) {
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		groups, err := failedGroups(cfg)
		return err == nil && slices.Contains(groups, staleGroup+"/v1beta1")
	}, time.Minute, 200*time.Millisecond, "discovery to fail for %s", staleGroup,
	)
}

// fixture is a v1 installation in envtest, as prepare leaves it: the
// objects, the ledger, the plan, the lockfile and the charts.
type fixture struct {
	cfg     *rest.Config
	c       client.Client
	sys, db string
	// olmNS is a namespace the release renders that holds nothing else,
	// monNS one that holds a Pod of its own.
	olmNS, monNS string
	// release is the name of the v1 release, and of the v2 one.
	release  string
	provider string
	workdir  string
	ledger   *state.Ledger
	plan     *planfile.Plan
	lock     *planfile.Lock
	// decoy is set when everest-server was replaced, since prepare, by
	// another Deployment of that name: v2's.
	decoy bool
	// server is v1's server Service, as created.
	server *corev1.Service
	// saved is what a child process restores the fixture from.
	saved savedFixture
}

// savedFixture is what restores a fixture in another process; the plan
// and the lockfile are in the work directory.
type savedFixture struct {
	Sys      string `json:"sys"`
	DB       string `json:"db"`
	OLMNS    string `json:"olmNs"`
	MonNS    string `json:"monNs"`
	Release  string `json:"release"`
	Provider string `json:"provider"`
	Workdir  string `json:"workdir"`
	Decoy    bool   `json:"decoy"`
}

func (f *fixture) save() savedFixture {
	return savedFixture{
		Sys: f.sys, DB: f.db, OLMNS: f.olmNS, MonNS: f.monNS, Release: f.release, Provider: f.provider,
		Workdir: f.workdir, Decoy: f.decoy,
	}
}

// restore sets the fixture up from f.saved, in a child process.
func (f *fixture) restore(t *testing.T, cfg *rest.Config) {
	t.Helper()
	s := f.saved
	f.cfg, f.c = cfg, kubetest.Client(t, cfg)
	f.sys, f.db, f.olmNS, f.monNS, f.release, f.provider, f.workdir, f.decoy =
		s.Sys, s.DB, s.OLMNS, s.MonNS, s.Release, s.Provider, s.Workdir, s.Decoy
	var err error
	f.lock, _, err = planfile.ReadLock(f.workdir)
	require.NoError(t, err)
	f.plan, _, err = planfile.ReadPlan(f.workdir)
	require.NoError(t, err)
}

func randName(prefix string) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func (f *fixture) create(t *testing.T, obj client.Object) kube.ObjRef {
	t.Helper()
	require.NoError(t, f.c.Create(t.Context(), obj), "create %s", obj.GetName())
	gvk, err := apiutil(f.c, obj)
	require.NoError(t, err)
	obj.GetObjectKind().SetGroupVersionKind(gvk)
	return kube.RefOf(obj)
}

// runOperator stands for the Percona operator of the cluster ref until the
// test ends: it reports the cluster ready, and reconciled at its latest
// generation, as an operator does once it acted on a change of its spec.
func (f *fixture) runOperator(t *testing.T, ref kube.ObjRef) {
	t.Helper()
	ctx, c := t.Context(), f.c
	report := func() bool {
		u := objectOf(ref)
		if err := c.Get(ctx, client.ObjectKeyFromObject(u), u); err != nil {
			return apierrors.IsNotFound(err)
		}
		gen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
		st, _, _ := unstructured.NestedString(u.Object, "status", "state")
		if gen == u.GetGeneration() && st == "ready" {
			return false
		}
		_ = unstructured.SetNestedField(u.Object, map[string]any{
			"state": "ready", "observedGeneration": u.GetGeneration(),
		}, "status",
		)
		_ = c.Status().Update(ctx, u)
		return false
	}
	require.Eventually(t, func() bool {
		report()
		u := objectOf(ref)
		_ = c.Get(ctx, client.ObjectKeyFromObject(u), u)
		st, _, _ := unstructured.NestedString(u.Object, "status", "state")
		return st == "ready"
	}, 10*time.Second, 50*time.Millisecond,
	)
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if report() {
					return
				}
			}
		}
	}()
}

func apiutil(c client.Client, obj client.Object) (schema.GroupVersionKind, error) {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u.GroupVersionKind(), nil
	}
	return c.GroupVersionKindFor(obj)
}

func object(gvk schema.GroupVersionKind, ns, name string, fields map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: fields}
	if u.Object == nil {
		u.Object = make(map[string]any)
	}
	u.SetGroupVersionKind(gvk)
	u.SetNamespace(ns)
	u.SetName(name)
	return u
}

func controllerRef(ref kube.ObjRef) metav1.OwnerReference {
	return metav1.OwnerReference{APIVersion: ref.APIVersion, Kind: ref.Kind, Name: ref.Name, UID: ref.UID, Controller: new(true), BlockOwnerDeletion: new(true)}
}

const (
	v1InitImage = "docker.io/percona/percona-server-mongodb-operator:1.23.1"
	v1OpImage   = "docker.io/percona/percona-server-mongodb-operator:1.23.1"
)

// newFixture builds a fixture.
func newFixture(t *testing.T, cfg *rest.Config, decoy bool) *fixture {
	t.Helper()
	c := kubetest.Client(t, cfg)
	installCRDs(t, cfg, c)
	f := &fixture{
		cfg: cfg, c: c, decoy: decoy,
		sys: kubetest.Namespace(t, c), db: kubetest.Namespace(t, c),
		release: randName("rel"), provider: randName("psmdb"),
		workdir: t.TempDir(),
	}
	ctx := t.Context()
	l := &state.Ledger{}
	sysNS := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.sys}, sysNS))
	l.SystemNamespaceUID = sysNS.UID

	// The DB namespace, as v1's DB namespace release renders it.
	dbNS := &corev1.Namespace{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: f.db}, dbNS))
	dbNS.Annotations = map[string]string{helmReleaseNameAnnotation: f.db, helmReleaseNamespaceAnnotation: f.db}
	dbNS.Labels = map[string]string{managedByLabel: helmManagedBy}
	require.NoError(t, c.Update(ctx, dbNS))
	dbNSRef := kube.ObjRef{APIVersion: "v1", Kind: "Namespace", Name: f.db, UID: dbNS.UID}

	// v1 objects.
	dc := f.create(t, object(dcGVK(), f.db, "db1", map[string]any{
		"metadata": map[string]any{"finalizers": []any{"everest.percona.com/upstream-cluster-cleanup", "foregroundDeletion", "example.com/keep"}},
		"spec":     map[string]any{"engine": map[string]any{"type": "psmdb"}},
	}))
	bs := f.create(t, object(bsGVK(), f.db, "s3", map[string]any{
		"metadata": map[string]any{"finalizers": []any{inUseProtection, "everest.percona.com/other"}},
	}))
	// v1's finalizer that keeps the backup's files when it is deleted,
	// which only v1's operator removes.
	dcb := f.create(t, object(dcbGVK(), f.db, "db1-b1", map[string]any{
		"metadata": map[string]any{
			"ownerReferences": []any{map[string]any{
				"apiVersion": dc.APIVersion, "kind": dc.Kind, "name": dc.Name, "uid": string(dc.UID),
			}},
			"finalizers": []any{"everest.percona.com/dbb-storage-protection"},
		},
	}))
	l.V1Objects = []kube.ObjRef{dc, bs, dcb}

	// The Percona cluster, which v1's DatabaseCluster controls, its backup,
	// its StatefulSet and a pod.
	psmdb := f.create(t, object(psmdbGVK(), f.db, "db1", map[string]any{
		"metadata": map[string]any{"ownerReferences": []any{map[string]any{
			"apiVersion": dc.APIVersion, "kind": dc.Kind, "name": dc.Name, "uid": string(dc.UID), "controller": true,
		}}},
		"spec": map[string]any{"crVersion": "1.23.1", "image": "percona/percona-server-mongodb:7.0"},
	}))
	l.PerconaCRs = []state.PerconaCRRecord{{ObjRef: psmdb, Engine: "psmdb"}}
	f.runOperator(t, psmdb)
	bk := object(psmdbBkGVK(), f.db, "db1-b1", map[string]any{"metadata": map[string]any{"finalizers": []any{"percona.com/delete-backup"}}})
	bk.SetOwnerReferences([]metav1.OwnerReference{controllerRef(dcb)})
	f.create(t, bk)
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.db, Name: "db1-rs0", OwnerReferences: []metav1.OwnerReference{controllerRef(psmdb)}},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db1"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "db1"}},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "mongo-init", Image: v1InitImage}},
					Containers:     []corev1.Container{{Name: "mongod", Image: "percona/percona-server-mongodb:7.0"}},
				},
			},
		},
	}
	stsRef := f.create(t, sts)
	sts.Status = appsv1.StatefulSetStatus{Replicas: 1, CurrentRevision: "db1-rs0-1", UpdateRevision: "db1-rs0-1"}
	require.NoError(t, c.Status().Update(ctx, sts))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.db, Name: "db1-rs0-0", OwnerReferences: []metav1.OwnerReference{controllerRef(stsRef)}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "mongod", Image: "percona/percona-server-mongodb:7.0"}}},
	}
	f.create(t, pod)
	pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "mongod", RestartCount: 2, Ready: true}}}
	require.NoError(t, c.Status().Update(ctx, pod))
	// A pod in the DB namespace that is no cluster's: the snapshot leaves
	// it out.
	f.create(t, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.db, Name: "catalog-0", OwnerReferences: []metav1.OwnerReference{controllerRef(stsRef)}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "registry", Image: "quay.io/operatorhubio/catalog:latest"}}},
	})

	// Secrets v1 objects own: everest-secrets-<name>, and the storage's
	// credentials.
	f.create(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: f.db, Name: "everest-secrets-db1",
		OwnerReferences: []metav1.OwnerReference{controllerRef(dc), {APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "other-uid"}},
	}})
	creds := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: f.db, Name: "s3-creds", OwnerReferences: []metav1.OwnerReference{controllerRef(bs)},
	}}
	f.create(t, creds)

	// OLM, and the operator it installed.
	sub := f.create(t, object(subGVK(), f.db, "percona-server-mongodb-operator", nil))
	csv := f.create(t, object(csvGVK(), f.db, "percona-server-mongodb-operator.v1.23.1", nil))
	ip := f.create(t, object(ipGVK(), f.db, "install-abcde", nil))
	og := f.create(t, object(ogGVK(), f.db, "everest", nil))
	op := f.create(t, deployment(f.db, "percona-server-mongodb-operator", v1OpImage, map[string]string{"olm.owner": csv.Name}))
	l.OLM = []state.OLMRecord{{
		Namespace:      f.db,
		Subscriptions:  []state.SubscriptionRecord{{ObjRef: sub, InstalledCSV: csv.Name}},
		CSVs:           []kube.ObjRef{csv},
		InstallPlans:   []kube.ObjRef{ip},
		OperatorGroups: []kube.ObjRef{og},
		Deployments:    []kube.ObjRef{op},
	}}

	// The v1 control plane.
	helm := map[string]string{helmReleaseNameAnnotation: f.release, helmReleaseNamespaceAnnotation: f.sys}
	// fixtureUsers are v1's accounts: admin's generated password in plain
	// text, and alice's hash.
	const fixtureUsers = "admin:\n  passwordHash: v1-admin-password\n  enabled: true\nalice:\n  passwordHash: v1-alice-hash\n  enabled: true\n"
	operator := f.create(t, deployment(f.sys, "everest-operator", "ghcr.io/openeverest/openeverest-operator:1.17.1", nil))
	server := f.create(t, deployment(f.sys, "everest-server", "ghcr.io/openeverest/openeverest:1.17.1", nil))
	l.Workloads = []state.WorkloadRecord{{ObjRef: operator, Replicas: 1}, {ObjRef: server, Replicas: 1}}
	svc := f.create(t, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "everest-operator-webhook-service"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 443}}},
	})
	ignore, sideEffects := admissionregistrationv1.Ignore, admissionregistrationv1.SideEffectClassNone
	hook := f.create(t, &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "everest-operator-" + f.sys},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name:                    "v.everest.percona.com",
			ClientConfig:            admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{Namespace: f.sys, Name: svc.Name}},
			Rules:                   []admissionregistrationv1.RuleWithOperations{{Operations: []admissionregistrationv1.OperationType{"UPDATE"}, Rule: admissionregistrationv1.Rule{APIGroups: []string{"switchover.test"}, APIVersions: []string{"v1"}, Resources: []string{"nothings"}}}},
			FailurePolicy:           &ignore,
			SideEffects:             &sideEffects,
			AdmissionReviewVersions: []string{"v1"},
		}},
	})
	l.Webhooks = []kube.ObjRef{hook}

	// The platform objects, rendered by v1's release.
	platformObjs := []client.Object{
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: f.sys, Name: names.V1(names.Accounts), Labels: map[string]string{managedByLabel: helmManagedBy},
				Annotations: map[string]string{
					helmReleaseNameAnnotation: f.release, helmReleaseNamespaceAnnotation: f.sys, "insecure-password/admin": "true",
				},
			},
			Data: map[string][]byte{"users.yaml": []byte(fixtureUsers)},
		},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: names.V1(names.JWT), Annotations: helm}, Data: map[string][]byte{"id_rsa": []byte("v1-key")}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "my-tls", Annotations: helm}, Data: map[string][]byte{"tls.crt": []byte("crt"), "tls.key": []byte("key")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: names.V1(names.RBAC), Annotations: helm}, Data: map[string]string{"enabled": "true", "policy.csv": "v1"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: names.V1(names.Settings), Annotations: helm}, Data: map[string]string{"oidc.config": "v1"}},
		// The server's Service, whose address must stay.
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "everest", Annotations: helm, Labels: map[string]string{managedByLabel: helmManagedBy}},
			Spec: corev1.ServiceSpec{
				Type:     corev1.ServiceTypeLoadBalancer,
				Ports:    []corev1.ServicePort{{Name: "http", Port: 8080}},
				Selector: map[string]string{"app.kubernetes.io/name": "everest-server"},
			},
		},
	}
	objects := make([]kube.ObjRef, 0, 16)
	objects = append(objects, operator, server, svc)
	for _, o := range platformObjs {
		objects = append(objects, f.create(t, o))
		if svc, ok := o.(*corev1.Service); ok {
			f.server = svc.DeepCopy()
		}
	}
	objects = append(objects, f.create(t, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "v1-thing", Annotations: helm}}))
	// An object both releases render.
	objects = append(objects, f.create(t, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.sys, Name: "everest-shared", Annotations: helm},
		Data:       map[string]string{"from": "v1"},
	}))
	// A CRD and a v1 object the release renders, which stay.
	crd := &unstructured.Unstructured{}
	crd.SetGroupVersionKind(crdGVK())
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "databaseclusters.everest.percona.com"}, crd))
	objects = append(objects, kube.RefOf(crd), dc)
	// Namespaces the release renders besides the system one.
	f.olmNS, f.monNS = randName("olm"), randName("mon")
	for _, name := range []string{f.olmNS, f.monNS} {
		objects = append(objects, f.create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: helm}}))
	}
	objects = append(objects, f.create(t, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: f.olmNS, Name: "olm-config", Annotations: helm}}))
	f.create(t, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.monNS, Name: "vmagent"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "vmagent", Image: "victoriametrics/vmagent"}}},
	})

	// The release records.
	// prepare exports the namespaces, as they are.
	for _, name := range []string{f.sys, f.db, f.olmNS, f.monNS} {
		ns := &corev1.Namespace{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: name}, ns))
		b, err := json.Marshal(ns)
		require.NoError(t, err)
		require.NoError(t, state.WriteFile(filepath.Join(f.workdir, exportNamespacesDir, name+".yaml"), b))
	}
	mainRecord := f.v1Record(t, f.sys, f.release, "openeverest", "1.17.1", map[string]any{
		"server": map[string]any{
			"tls":     map[string]any{"enabled": true, "secret": map[string]any{"name": "my-tls"}},
			"service": map[string]any{"type": "LoadBalancer"},
		},
		"dbNamespace": map[string]any{"enabled": false},
		"telemetry":   false,
	})
	dbRecord := f.v1Record(t, f.db, f.db, helmx.DBNamespaceChart, "1.17.1", nil)
	l.V1Releases = []state.ReleaseRecord{
		{Name: f.release, Namespace: f.sys, Revision: 1, Chart: "openeverest", Version: "1.17.1", Status: "deployed", Records: []kube.ObjRef{mainRecord}, Objects: objects},
		{Name: f.db, Namespace: f.db, Revision: 1, Chart: helmx.DBNamespaceChart, Version: "1.17.1", Status: "deployed", Records: []kube.ObjRef{dbRecord}, Objects: []kube.ObjRef{dbNSRef, og}},
	}

	if decoy {
		// v2's everest-server replaced v1's since prepare.
		require.NoError(t, c.Delete(ctx, objectOf(server)))
		f.create(t, deployment(f.sys, "everest-server", "ghcr.io/openeverest/openeverest:2.0.0", nil))
	}

	// The plan and the lockfile, with the charts.
	f.plan = &planfile.Plan{
		Databases: []planfile.DatabasePlan{{
			Namespace: f.db, Name: "db1", Engine: "psmdb", Instance: planfile.InstancePath(f.db, "db1"),
			Handover:     []kube.ObjRef{psmdb},
			InitImagePin: &planfile.PinPlan{Field: "/spec/initImage", Image: v1InitImage},
		}},
		Secrets: planfile.Secrets{Changes: []planfile.SecretChange{{
			Namespace: f.db, Name: "s3-creds", Labels: map[string]string{"openeverest.io/credentials": "s3"},
			RemoveOwnerReferences: []metav1.OwnerReference{controllerRef(bs)}, Storages: []string{"s3"},
		}}},
		PlatformConfigMaps: []*unstructured.Unstructured{
			object(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, f.sys, names.V2(names.RBAC),
				map[string]any{"data": map[string]any{"enabled": "true", "policy.csv": "v2"}},
			),
			object(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, f.sys, names.V2(names.Settings),
				map[string]any{"data": map[string]any{"oidc.config": "v1"}},
			),
		},
	}
	f.lock = &planfile.Lock{
		SchemaVersion: planfile.LockSchemaVersion,
		Core:          f.chart(t, "openeverest", "2.0.0", "", coreTemplates()),
		Extensions: []planfile.ChartLock{
			f.chart(t, "provider-percona-server-mongodb", "0.7.0", f.provider, providerTemplates(f.provider)),
		},
		V1: planfile.V1Lock{Version: "1.17.1", DBNamespaces: []string{f.db}},
	}
	f.lock.Core.Release = f.release
	f.lock.Extensions[0].Extension = "psmdb"
	f.lock.Extensions[0].OperatorVersion = "1.24.0"
	f.ledger = l
	// Through the files, as switch reads them.
	planSHA, err := planfile.WritePlan(f.workdir, f.plan)
	require.NoError(t, err)
	f.lock.PlanSHA256 = planSHA
	require.NoError(t, planfile.WriteLock(f.workdir, f.lock))
	f.plan, _, err = planfile.ReadPlan(f.workdir)
	require.NoError(t, err)

	// What prepare leaves: the progress record and the ledger.
	store := state.NewStore(c, f.sys)
	_, err = store.Update(ctx, func(p *state.Progress) error {
		p.MigrationID = "m-" + f.sys
		p.State = state.StatePrepared
		ph := p.Phase(state.PhasePrepare)
		ph.State = state.StepDone
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, f.ledgerStore(c).Save(ctx, l))
	return f
}

func (f *fixture) ledgerStore(c client.Client) *state.LedgerStore {
	return state.NewLedgerStore(state.NewBlobStore(c, f.sys), state.NewStore(c, f.sys), f.workdir)
}

func deployment(ns, name, image string, labels map[string]string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To[int32](1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: image}}},
			},
		},
	}
}

// v1Record creates the record Secret of revision 1 of a deployed v1
// release.
func (f *fixture) v1Record(t *testing.T, ns, name, chartName, version string, config map[string]any) kube.ObjRef {
	t.Helper()
	rel := &release.Release{
		Name: name, Namespace: ns, Version: 1, Config: config,
		Info:  &release.Info{Status: release.StatusDeployed},
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: chartName, Version: version, AppVersion: version, APIVersion: chart.APIVersionV2}},
	}
	data, err := helmx.EncodeRecord(rel)
	require.NoError(t, err)
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: ns, Name: helmx.RecordName(name, 1),
			Labels: map[string]string{"owner": "helm", "name": name, "status": "deployed", "version": "1"},
		},
		Type: "helm.sh/release.v1",
		Data: map[string][]byte{"release": data},
	}
	ref := f.create(t, sec)
	// prepare exports it, verbatim.
	b, err := json.Marshal(sec)
	require.NoError(t, err)
	require.NoError(t, state.WriteFile(filepath.Join(f.workdir, exportReleasesDir, ns, name, "v1.json"), b))
	return ref
}

func coreTemplates() []*chart.File {
	return []*chart.File{
		{Name: "templates/accounts.yaml", Data: []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: everest-accounts\nstringData:\n  users.yaml: chart-default\n")},
		{Name: "templates/jwt.yaml", Data: []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: everest-jwt\nstringData:\n  id_rsa: chart-key\n")},
		{Name: "templates/tls.yaml", Data: []byte("{{- if .Values.server.tls.enabled }}\napiVersion: v1\nkind: Secret\nmetadata:\n  name: {{ .Values.server.tls.secret.name }}\n{{- end }}\n")},
		{Name: "templates/rbac.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-rbac\ndata:\n  enabled: \"false\"\n")},
		{Name: "templates/settings.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-settings\n")},
		{Name: "templates/shared.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: everest-shared\ndata:\n  from: v2\n")},
		{Name: "templates/server.yaml", Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: v2-server\ndata:\n  tls: {{ .Values.server.tls.enabled | quote }}\n  service: {{ .Values.server.service.type }}\n")},
		{Name: "templates/service.yaml", Data: []byte("apiVersion: v1\nkind: Service\nmetadata:\n  name: openeverest-server\n  labels:\n    app.kubernetes.io/name: openeverest\n" +
			"spec:\n  type: {{ .Values.server.service.type }}\n  ports:\n  - name: http\n    port: 8080\n  selector:\n    app.kubernetes.io/name: openeverest-server\n")},
	}
}

func providerTemplates(provider string) []*chart.File {
	return []*chart.File{
		{Name: "templates/provider.yaml", Data: []byte("apiVersion: core.openeverest.io/v1\nkind: Provider\nmetadata:\n  name: " + provider + "\n")},
	}
}

// chart writes a chart to the work directory, and returns its lock.
func (f *fixture) chart(t *testing.T, name, version, provider string, templates []*chart.File) planfile.ChartLock {
	t.Helper()
	values := "server:\n  tls:\n    enabled: false\n    secret:\n      name: everest-server-tls\n  service:\n    type: ClusterIP\n"
	ch := &chart.Chart{
		Metadata:  &chart.Metadata{APIVersion: chart.APIVersionV2, Name: name, Version: version, AppVersion: version, Type: "application"},
		Raw:       []*chart.File{{Name: chartutil.ValuesfileName, Data: []byte(values)}},
		Templates: templates,
	}
	vals, err := chartutil.ReadValues([]byte(values))
	require.NoError(t, err)
	ch.Values = vals
	if provider != "" {
		ch.Files = []*chart.File{{Name: "crds/widgets.yaml", Data: []byte(testCRD)}}
	}
	dir := filepath.Join(f.workdir, planfile.ChartsDir)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path, err := chartutil.Save(ch, dir)
	require.NoError(t, err)
	sum, err := state.FileSHA256(path)
	require.NoError(t, err)
	rel, err := filepath.Rel(f.workdir, path)
	require.NoError(t, err)
	return planfile.ChartLock{Release: name, Chart: name, Version: version, File: filepath.ToSlash(rel), ArchiveSHA256: sum, ProviderName: provider}
}

// stepsContext returns the context of the steps over c.
func (f *fixture) stepsContext(c client.Client, cfg *rest.Config, out *bytes.Buffer) *steps.Context {
	return &steps.Context{
		Client: c, REST: cfg,
		Ledger:   f.ledgerStore(c),
		Progress: state.NewStore(c, f.sys),
		Plan:     f.plan, Lock: f.lock, Workdir: f.workdir,
		Out: steps.NewPrinter(out, false, nil),
	}
}

// testSwitcher returns the switcher of the fixture, with short waits.
func (f *fixture) testSwitcher() *switcher {
	return &switcher{
		o: Options{
			SystemNamespace: f.sys, InstallTimeout: time.Minute, ReadyTimeout: 30 * time.Second,
			Poll: 50 * time.Millisecond, PinSettle: 300 * time.Millisecond, Settle: 300 * time.Millisecond,
		},
		olmGrace: 500 * time.Millisecond,
		// envtest runs no pod: the fixture's runOperator stands for the
		// operators, whose Deployments the unit tests check.
		operatorsCheck: func(context.Context, *steps.Context, *state.Ledger) ([]string, error) { return nil, nil },
	}
}

// testSteps returns the steps of switch for envtest, which runs no
// controller: no Deployment ever becomes available, so the checks of the
// installs don't apply.
func (f *fixture) testSteps() []steps.Step {
	list := f.testSwitcher().stepList()
	for i := range list {
		switch list[i].ID {
		case ledger.StepInstallCore, ledger.StepInstallProviders:
			list[i].Verify = nil
		}
	}
	return list
}

func (f *fixture) get(t *testing.T, gvk schema.GroupVersionKind, ns, name string) *unstructured.Unstructured {
	t.Helper()
	u, err := kube.Get(t.Context(), f.c, gvk, ns, name)
	if apierrors.IsNotFound(err) {
		return nil
	}
	require.NoError(t, err)
	return u
}
