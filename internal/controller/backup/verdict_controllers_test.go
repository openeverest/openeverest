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
	"context"
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/kube-openapi/pkg/validation/spec"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/api/v2/crds"
	"github.com/openeverest/openeverest/v2/internal/controller/secretcache"
)

// backupTypeConverter types server-side apply on backup objects with their
// CRD schemas, as the API server does.
func backupTypeConverter(t *testing.T) managedfields.TypeConverter { //nolint:ireturn // the fake client takes the interface
	t.Helper()
	models := make(map[string]*spec.Schema)
	for _, plural := range []string{"backupclasses", "backupstorages", "backupstorageclasses"} {
		raw, err := fs.ReadFile(crds.CRDs, "backup.openeverest.io_"+plural+".yaml")
		require.NoError(t, err)
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, yaml.Unmarshal(raw, crd))
		for _, v := range crd.Spec.Versions {
			js, err := json.Marshal(v.Schema.OpenAPIV3Schema)
			require.NoError(t, err)
			s := &spec.Schema{}
			require.NoError(t, json.Unmarshal(js, s))
			s.AddExtension("x-kubernetes-group-version-kind", []any{
				map[string]any{"group": crd.Spec.Group, "version": v.Name, "kind": crd.Spec.Names.Kind},
			})
			models[crd.Spec.Group+"."+v.Name+"."+crd.Spec.Names.Kind] = s
		}
	}
	tc, err := managedfields.NewTypeConverter(models, false)
	require.NoError(t, err)
	return tc
}

func newVerdictTestClient(t *testing.T, objs ...client.Object) client.Client { //nolint:ireturn
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, backupv1.AddToScheme(scheme))
	require.NoError(t, oecorev1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithTypeConverters(backupTypeConverter(t), managedfields.NewDeducedTypeConverter()).
		WithObjects(objs...).
		WithStatusSubresource(&backupv1.BackupClass{}, &backupv1.BackupStorage{}).
		Build()
}

func claimedClass(gen int64) *backupv1.BackupClass {
	class := verdictClass("pbm", gen, backupv1.BackupStorageClassSupport{Name: "s3", AuthModes: []string{"AccessKey"}},
		acceptedAt(1, metav1.ConditionTrue, "Accepted"),
	)
	class.Status.Conditions[0].LastTransitionTime = metav1.Now()
	return class
}

func TestBackupClassReconcile(t *testing.T) {
	t.Parallel()

	c := newVerdictTestClient(t, claimedClass(1))
	r := &BackupClassReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKey{Name: "pbm"}}

	_, err := r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	got := &backupv1.BackupClass{}
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, got))
	require.Len(t, got.Status.Providers, 1)
	assert.Equal(t, backupv1.ReasonProviderNotFound, got.Status.Providers[0].Reason)
	assert.True(t, got.IsAccepted(), "the executor's Accepted condition is kept")

	require.NoError(t, c.Create(t.Context(), &oecorev1.Provider{ObjectMeta: metav1.ObjectMeta{Name: "mongo"}}))
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, got))
	require.Len(t, got.Status.Providers, 1)
	assert.Equal(t, common.CompatibilityCompatible, got.Status.Providers[0].Compatibility)
	assert.True(t, got.IsAccepted())
}

func TestBackupStorageReconcile_Verdicts(t *testing.T) {
	t.Parallel()

	storageClass := &backupv1.BackupStorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: "s3"},
		Spec: backupv1.BackupStorageClassSpec{
			AuthModes: []common.AuthMode{{Name: "AccessKey", Credentials: &common.CredentialKeys{Required: []string{"key"}}}},
		},
	}
	storage := verdictStorage(`{}`, nil)
	storage.Spec.Parameters = nil
	creds := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, Data: map[string][]byte{"key": []byte("v")}}
	other := verdictClass("swift", 1, backupv1.BackupStorageClassSupport{Name: "swift.example.com", AuthModes: []string{"Token"}},
		acceptedAt(1, metav1.ConditionTrue, "Accepted"),
	)
	other.UID = "uid-swift"
	other.Status.Conditions[0].LastTransitionTime = metav1.Now()
	c := newVerdictTestClient(t, storageClass, storage, creds, claimedClass(1), other)
	r := &BackupStorageReconciler{Client: c, APIReader: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(storage)}

	_, err := r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	got := &backupv1.BackupStorage{}
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, got))
	cond := meta.FindStatusCondition(got.Status.Conditions, backupv1.BackupStorageConditionAccepted)
	require.NotNil(t, cond)
	require.Equal(t, metav1.ConditionTrue, cond.Status, cond.Message)
	require.Len(t, got.Status.BackupClasses, 2)
	assert.Equal(t, "pbm", got.Status.BackupClasses[0].Name)
	assert.Equal(t, common.CompatibilityCompatible, got.Status.BackupClasses[0].Compatibility)
	assert.Equal(t, "swift", got.Status.BackupClasses[1].Name)
	assert.Equal(t, backupv1.ReasonBackupStorageClassUnsupported, got.Status.BackupClasses[1].Reason)

	pbm := &backupv1.BackupClass{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: "pbm"}, pbm))
	assert.Equal(t, common.CompatibilityCompatible, backupv1.CurrentVerdict(got, pbm, storageClassFrom(t, c)).Compatibility,
		"the published verdict is current",
	)

	// A class whose claim is stale loses its verdict.
	pbm.Status.Conditions[0].ObservedGeneration = 0
	require.NoError(t, c.Status().Update(t.Context(), pbm))
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, c.Get(t.Context(), req.NamespacedName, got))
	require.Len(t, got.Status.BackupClasses, 1)
	assert.Equal(t, "swift", got.Status.BackupClasses[0].Name)
}

func storageClassFrom(t *testing.T, c client.Client) *backupv1.BackupStorageClass {
	t.Helper()
	sc := &backupv1.BackupStorageClass{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: "s3"}, sc))
	return sc
}

// The cache holds only labelled Secrets (secretcache): a storage reads an
// unlabelled one from the API server, and reads it again after
// secretcache.Resync, since no event of the cache follows its changes.
func TestBackupStorageReadsSecretsTheCacheDoesNotHold(t *testing.T) {
	t.Parallel()

	storageClass := &backupv1.BackupStorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: "s3"},
		Spec: backupv1.BackupStorageClassSpec{
			AuthModes: []common.AuthMode{{Name: "AccessKey", Credentials: &common.CredentialKeys{Required: []string{"key"}}}},
		},
	}
	creds := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, Data: map[string][]byte{"key": []byte("v")}}
	for _, tc := range []struct {
		name       string
		cached     bool
		wantResult ctrl.Result
	}{
		{name: "labelled, in the cache", cached: true, wantResult: ctrl.Result{}},
		{name: "unlabelled, only on the API server", cached: false, wantResult: ctrl.Result{RequeueAfter: secretcache.Resync}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			storage := verdictStorage(`{}`, nil)
			storage.Spec.Parameters = nil
			objects := []client.Object{storageClass.DeepCopy(), storage}
			if tc.cached {
				objects = append(objects, creds.DeepCopy())
			}
			cached := newVerdictTestClient(t, objects...)
			live := newVerdictTestClient(t, creds.DeepCopy())
			r := &BackupStorageReconciler{Client: cached, APIReader: live}
			req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(storage)}

			result, err := r.Reconcile(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, tc.wantResult, result)
			got := &backupv1.BackupStorage{}
			require.NoError(t, cached.Get(t.Context(), req.NamespacedName, got))
			cond := meta.FindStatusCondition(got.Status.Conditions, backupv1.BackupStorageConditionAccepted)
			require.NotNil(t, cond)
			assert.Equal(t, metav1.ConditionTrue, cond.Status, cond.Message)
		})
	}
}

// countStatusApplies counts the status applies made through c.
func countStatusApplies(t *testing.T, c client.Client) (client.Client, *int) { //nolint:ireturn // the reconciler takes the interface
	t.Helper()
	w, ok := c.(client.WithWatch)
	require.True(t, ok)
	applies := new(int)
	return interceptor.NewClient(w, interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, sub string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			*applies++
			return c.SubResource(sub).Apply(ctx, obj, opts...)
		},
	}), applies
}

// A storage that reads a Secret the cache does not hold is reconciled
// every secretcache.Resync, mostly with nothing changed: it then writes no
// status. A change of Accepted, of its observedGeneration or of a verdict
// is still written.
func TestBackupStorageWritesStatusOnlyWhenItChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	storageClass := &backupv1.BackupStorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: "s3"},
		Spec: backupv1.BackupStorageClassSpec{
			AuthModes: []common.AuthMode{{Name: "AccessKey", Credentials: &common.CredentialKeys{Required: []string{"key"}}}},
		},
	}
	storage := verdictStorage(`{}`, nil)
	storage.Spec.Parameters = nil
	cached, applies := countStatusApplies(t, newVerdictTestClient(t, storageClass, storage, claimedClass(1)))
	live := newVerdictTestClient(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"}, Data: map[string][]byte{"key": []byte("v")},
	})
	r := &BackupStorageReconciler{Client: cached, APIReader: live}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(storage)}
	reconcile := func() *backupv1.BackupStorage {
		t.Helper()
		result, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
		require.Equal(t, ctrl.Result{RequeueAfter: secretcache.Resync}, result)
		got := &backupv1.BackupStorage{}
		require.NoError(t, cached.Get(ctx, req.NamespacedName, got))
		return got
	}
	accepted := func(bs *backupv1.BackupStorage) metav1.Condition {
		t.Helper()
		cond := meta.FindStatusCondition(bs.Status.Conditions, backupv1.BackupStorageConditionAccepted)
		require.NotNil(t, cond)
		return *cond
	}

	first := reconcile()
	require.Equal(t, 1, *applies)
	require.Equal(t, metav1.ConditionTrue, accepted(first).Status, accepted(first).Message)
	require.Len(t, first.Status.BackupClasses, 1)

	again := reconcile()
	assert.Equal(t, 1, *applies, "a requeue with nothing changed writes no status")
	assert.Equal(t, first.ResourceVersion, again.ResourceVersion)
	assert.Equal(t, accepted(first), accepted(again))

	// The Secret the cache does not hold loses its key: no event says so,
	// the requeue finds it.
	secret := &corev1.Secret{}
	require.NoError(t, live.Get(ctx, client.ObjectKey{Namespace: "ns", Name: "creds"}, secret))
	secret.Data = map[string][]byte{"other": []byte("x")}
	require.NoError(t, live.Update(ctx, secret))
	broken := reconcile()
	assert.Equal(t, 2, *applies)
	assert.Equal(t, metav1.ConditionFalse, accepted(broken).Status)
	reconcile()
	assert.Equal(t, 2, *applies)

	// A new Accepted class adds a verdict.
	other := verdictClass("swift", 1, backupv1.BackupStorageClassSupport{Name: "swift.example.com", AuthModes: []string{"Token"}},
		acceptedAt(1, metav1.ConditionTrue, "Accepted"),
	)
	other.UID = "uid-swift"
	other.Status.Conditions[0].LastTransitionTime = metav1.Now()
	require.NoError(t, cached.Create(ctx, other))
	require.NoError(t, cached.Status().Update(ctx, other))
	verdicts := reconcile()
	assert.Equal(t, 3, *applies)
	assert.Len(t, verdicts.Status.BackupClasses, 2)

	verdicts.Generation++
	require.NoError(t, cached.Update(ctx, verdicts))
	bumped := reconcile()
	assert.Equal(t, 4, *applies)
	assert.Equal(t, verdicts.Generation, accepted(bumped).ObservedGeneration)
	reconcile()
	assert.Equal(t, 4, *applies)
}
