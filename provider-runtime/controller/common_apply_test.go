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

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/openeverest/openeverest/api/v2/contract"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

const applyTestNamespace = "db"

func applyTestContext(t *testing.T, funcs interceptor.Funcs) *Context {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, oecorev1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, appsv1.AddToScheme(scheme))

	cl := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(funcs).Build()
	in := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "inst", Namespace: applyTestNamespace, UID: "inst-uid"},
	}
	return NewContext(t.Context(), cl, in, "test")
}

func configMap(c *Context, data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: c.ObjectMeta("cm"), Data: data}
}

func getConfigMap(t *testing.T, c *Context) *corev1.ConfigMap {
	t.Helper()
	got := &corev1.ConfigMap{}
	require.NoError(t, c.Get(got, "cm"))
	return got
}

func TestApplyCreatesWithControllerReference(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"})))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "1"}, got.Data)
	require.Len(t, got.OwnerReferences, 1)
	assert.Equal(t, "inst", got.OwnerReferences[0].Name)
	assert.True(t, *got.OwnerReferences[0].Controller)
}

func TestApplyUpdatesAnObjectTheInstanceControls(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	existing := configMap(c, map[string]string{"a": "1"})
	require.NoError(t, controllerutil.SetControllerReference(c.Instance(), existing, c.Client().Scheme()))
	require.NoError(t, c.Client().Create(t.Context(), existing))

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "2"})))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "2"}, got.Data)
	assert.True(t, metav1.IsControlledBy(got, c.Instance()))
}

func TestApplyRefusesAnObjectTheInstanceDoesNotControl(t *testing.T) {
	t.Parallel()
	operator := metav1.OwnerReference{
		APIVersion: "apps/v1", Kind: "Deployment", Name: "operator", UID: "operator-uid", Controller: new(true),
	}
	earlier := metav1.OwnerReference{
		APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance", Name: "inst", UID: "earlier-uid", Controller: new(true),
	}
	other := metav1.OwnerReference{
		APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance", Name: "other", UID: "other-uid", Controller: new(true),
	}
	tests := []struct {
		name       string
		labels     map[string]string
		marker     types.UID
		owners     []metav1.OwnerReference
		controller *metav1.OwnerReference
		unownedFor types.UID
		message    string
	}{
		{
			name:    "no owner",
			message: "ConfigMap db/cm exists and this Instance does not control it; to hand it over, make the Instance its controller owner",
		},
		{
			name: "the Instance as an owner that is not its controller",
			owners: []metav1.OwnerReference{{
				APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance", Name: "inst", UID: "inst-uid",
			}},
			message: "ConfigMap db/cm exists and this Instance does not control it; to hand it over, make the Instance its controller owner",
		},
		{
			name:       "another controller",
			owners:     []metav1.OwnerReference{operator},
			controller: &operator,
			message:    "ConfigMap db/cm exists and is controlled by Deployment operator, not by this Instance",
		},
		{
			name:       "another Instance",
			owners:     []metav1.OwnerReference{other},
			controller: &other,
			message:    "ConfigMap db/cm exists and is controlled by Instance other, not by this Instance",
		},
		{
			name:       "an earlier Instance of the same name",
			owners:     []metav1.OwnerReference{earlier},
			controller: &earlier,
			message:    "ConfigMap db/cm exists and is controlled by an earlier Instance inst (uid earlier-uid), not by this Instance",
		},
		{
			name:    "the labels of this Instance and no marker",
			labels:  map[string]string{InstanceLabel: "inst", contract.ProviderLabel: "test"},
			message: "ConfigMap db/cm exists and this Instance does not control it; to hand it over, make the Instance its controller owner",
		},
		{
			name:       "the marker of an earlier Instance of the same name",
			labels:     map[string]string{InstanceLabel: "inst", contract.ProviderLabel: "test"},
			marker:     "earlier-uid",
			unownedFor: "earlier-uid",
			message:    "ConfigMap db/cm exists and is managed without an owner for another Instance (uid earlier-uid), not for this Instance",
		},
		{
			name:       "the marker of this Instance and another controller",
			owners:     []metav1.OwnerReference{operator},
			controller: &operator,
			marker:     "inst-uid",
			message:    "ConfigMap db/cm exists and is controlled by Deployment operator, not by this Instance",
		},
	}
	applies := map[string]func(*Context, client.Object) error{
		"Apply":               func(c *Context, obj client.Object) error { return c.Apply(obj) },
		"Apply without owner": func(c *Context, obj client.Object) error { return c.Apply(obj, WithoutOwner()) },
	}
	for _, tt := range tests {
		for applyName, apply := range applies {
			t.Run(applyName+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				c := applyTestContext(t, interceptor.Funcs{})
				var annotations map[string]string
				if tt.marker != "" {
					annotations = map[string]string{InstanceUIDAnnotation: string(tt.marker)}
				}
				require.NoError(t, c.Client().Create(t.Context(), &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name: "cm", Namespace: applyTestNamespace,
						Labels: tt.labels, Annotations: annotations, OwnerReferences: tt.owners,
					},
					Data: map[string]string{"a": "theirs"},
				}))

				err := apply(c, configMap(c, map[string]string{"a": "ours"}))

				var notControlled *ResourceNotControlledError
				require.ErrorAs(t, err, &notControlled)
				want := &ResourceNotControlledError{
					GroupVersionKind: corev1.SchemeGroupVersion.WithKind("ConfigMap"),
					Namespace:        applyTestNamespace,
					Name:             "cm",
					Controller:       tt.controller,
					instanceName:     "inst",
					unownedFor:       tt.unownedFor,
				}
				assert.Equal(t, want, notControlled)
				assert.Equal(t, tt.message, err.Error())
				got := getConfigMap(t, c)
				assert.Equal(t, map[string]string{"a": "theirs"}, got.Data, "the object is left as it was")
				assert.Equal(t, tt.owners, got.OwnerReferences)
				assert.Equal(t, annotations, got.Annotations)
			})
		}
	}
}

func TestApplyAppliesOverAnObjectHandedOver(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Client().Apply(t.Context(),
		corev1ac.ConfigMap("cm", applyTestNamespace).WithData(map[string]string{"a": "theirs", "operator": "injected"}),
		client.FieldOwner("engine-operator"),
	))
	var notControlled *ResourceNotControlledError
	require.ErrorAs(t, c.Apply(configMap(c, map[string]string{"a": "ours"})), &notControlled)

	// Whoever holds the object hands it over by making the Instance its
	// controller.
	existing := getConfigMap(t, c)
	require.NoError(t, controllerutil.SetControllerReference(c.Instance(), existing, c.Client().Scheme()))
	require.NoError(t, c.Client().Update(t.Context(), existing, client.FieldOwner("handover")))

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "ours"})))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "ours", "operator": "injected"}, got.Data)
	assert.True(t, metav1.IsControlledBy(got, c.Instance()))
}

func TestApplyWithoutOwnerCreatesAnObjectTheInstanceDoesNotOwn(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"}), WithoutOwner()))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "1"}, got.Data)
	assert.Empty(t, got.OwnerReferences, "the object is not deleted with the Instance")
	assert.Equal(t, "inst-uid", got.Annotations[InstanceUIDAnnotation])
	assert.Equal(t, "inst", got.Labels[InstanceLabel])
}

func TestApplyWithoutOwnerUpdatesAnObjectItCreated(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1", "b": "1"}), WithoutOwner()))

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "2"}), WithoutOwner()))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "2"}, got.Data, "fields no longer set are removed, as with Apply")
	assert.Empty(t, got.OwnerReferences)
	assert.Equal(t, "inst-uid", got.Annotations[InstanceUIDAnnotation])
}

func TestApplyWithoutOwnerKeepsTheProvidersAnnotations(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	desired := configMap(c, map[string]string{"a": "1"})
	desired.Annotations = map[string]string{"example.com/note": "kept"}
	given := desired.Annotations

	require.NoError(t, c.Apply(desired, WithoutOwner()))

	assert.Equal(t, map[string]string{"example.com/note": "kept", InstanceUIDAnnotation: "inst-uid"}, getConfigMap(t, c).Annotations)
	assert.Equal(t, map[string]string{"example.com/note": "kept"}, given, "the provider's map is not changed")
}

func TestApplyWithoutOwnerAppliesOverAnObjectHandedOver(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Client().Apply(t.Context(),
		corev1ac.ConfigMap("cm", applyTestNamespace).WithData(map[string]string{"a": "theirs"}),
		client.FieldOwner("someone"),
	))
	var notControlled *ResourceNotControlledError
	require.ErrorAs(t, c.Apply(configMap(c, map[string]string{"a": "ours"}), WithoutOwner()), &notControlled)

	// Whoever holds the object hands it over by marking it with the
	// Instance's UID.
	require.NoError(t, c.Client().Apply(t.Context(),
		corev1ac.ConfigMap("cm", applyTestNamespace).WithAnnotations(map[string]string{InstanceUIDAnnotation: "inst-uid"}),
		client.FieldOwner("handover"),
	))

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "ours"}), WithoutOwner()))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "ours"}, got.Data)
	assert.Empty(t, got.OwnerReferences)
}

func TestApplyWithoutOwnerNeedsTheInstancesUID(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	c.Instance().UID = ""

	require.ErrorContains(t, c.Apply(configMap(c, map[string]string{"a": "1"}), WithoutOwner()), "has no UID")

	exists, err := c.Exists(&corev1.ConfigMap{}, "cm")
	require.NoError(t, err)
	assert.False(t, exists, "nothing is written")
}

func TestApplyDoesNotAcceptAnEmptyMarkerForAnInstanceWithoutUID(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	c.Instance().UID = ""
	require.NoError(t, c.Client().Create(t.Context(), &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: "cm", Namespace: applyTestNamespace,
			Annotations: map[string]string{InstanceUIDAnnotation: ""},
		},
	}))

	var notControlled *ResourceNotControlledError
	require.ErrorAs(t, c.Apply(configMap(c, map[string]string{"a": "1"})), &notControlled)
}

// cnpgCluster builds a CloudNativePG Cluster the way provider-cloudnative-pg
// does, as a kind the scheme does not know.
func cnpgCluster(c *Context, instances int64) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("postgresql.cnpg.io/v1")
	u.SetKind("Cluster")
	meta := c.ObjectMeta(c.Name())
	u.SetName(meta.Name)
	u.SetNamespace(meta.Namespace)
	u.SetLabels(meta.Labels)
	u.Object["spec"] = map[string]any{"instances": instances}
	return u
}

func getCNPGCluster(t *testing.T, c *Context) *unstructured.Unstructured {
	t.Helper()
	got := &unstructured.Unstructured{}
	got.SetAPIVersion("postgresql.cnpg.io/v1")
	got.SetKind("Cluster")
	require.NoError(t, c.Get(got, c.Name()))
	return got
}

// TestApplyRetainsAnObjectAcrossSyncs reproduces provider-cloudnative-pg's
// storageReclaimPolicy: Retain, where the Cluster must have no owner
// reference to the Instance so that a foreground deletion of the Instance
// doesn't delete it, and its volumes, before Cleanup keeps them
// (TestClusterOwnership in that repository).
func TestApplyRetainsAnObjectAcrossSyncs(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	// The steps run in order on the same Cluster.
	steps := []struct {
		name      string
		opts      []ApplyOption
		owned     bool
		instances int64
	}{
		{name: "created with Retain", opts: []ApplyOption{WithoutOwner()}, instances: 1},
		{name: "synced again with Retain", opts: []ApplyOption{WithoutOwner()}, instances: 2},
		{name: "synced a third time with Retain", opts: []ApplyOption{WithoutOwner()}, instances: 3},
		{name: "switched to Delete", owned: true, instances: 3},
		{name: "synced again with Delete", owned: true, instances: 4},
		// TestClusterOwnership/switched_to_retain in provider-cloudnative-pg.
		{name: "switched to Retain", opts: []ApplyOption{WithoutOwner()}, instances: 4},
		{name: "synced again after the switch to Retain", opts: []ApplyOption{WithoutOwner()}, instances: 5},
	}
	for _, step := range steps {
		require.NoError(t, c.Apply(cnpgCluster(c, step.instances), step.opts...), step.name)
		got := getCNPGCluster(t, c)
		spec, ok := got.Object["spec"].(map[string]any)
		require.True(t, ok, "%s: the spec is kept: %v", step.name, got.Object)
		assert.Equal(t, step.instances, spec["instances"], step.name)
		assert.Equal(t, step.owned, metav1.IsControlledBy(got, c.Instance()), step.name)
		if step.owned {
			assert.Len(t, got.GetOwnerReferences(), 1, step.name)
			assert.NotContains(t, got.GetAnnotations(), InstanceUIDAnnotation, step.name)
		} else {
			assert.Empty(t, got.GetOwnerReferences(), "%s: the Instance's deletion does not take the Cluster", step.name)
			assert.Equal(t, "inst-uid", got.GetAnnotations()[InstanceUIDAnnotation], step.name)
		}
	}

	// An Instance recreated under the same name, after the garbage collector
	// left the unowned Cluster behind, does not take it over.
	recreatedInstance := &oecorev1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "inst", Namespace: applyTestNamespace, UID: "recreated-uid"},
	}
	recreated := NewContext(t.Context(), c.Client(), recreatedInstance, "test")
	for name, opts := range map[string][]ApplyOption{"Apply": nil, "Apply without owner": {WithoutOwner()}} {
		var notControlled *ResourceNotControlledError
		require.ErrorAs(t, recreated.Apply(cnpgCluster(recreated, 9), opts...), &notControlled, name)
		assert.Equal(t, types.UID("inst-uid"), notControlled.unownedFor, name)
	}
	spec, ok := getCNPGCluster(t, c).Object["spec"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(5), spec["instances"], "the Cluster is left as it was")
}

// TestApplyWithoutOwnerReleasesAnObjectTheInstanceOwns covers an owner
// reference to the Instance that Apply's field manager did not add, which
// leaving it out does not remove: the Cluster's own in
// provider-cloudnative-pg's TestClusterOwnership/switched_to_retain fixture,
// or one added with kubectl to hand the object over.
func TestApplyWithoutOwnerReleasesAnObjectTheInstanceOwns(t *testing.T) {
	t.Parallel()
	other := metav1.OwnerReference{APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "other-uid"}
	tests := []struct {
		name   string
		marker bool
		owners []metav1.OwnerReference
	}{
		{
			name: "as its controller",
			owners: []metav1.OwnerReference{other, {
				APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance", Name: "inst", UID: "inst-uid",
				Controller: new(true), BlockOwnerDeletion: new(true),
			}},
		},
		{
			name:   "as an owner that is not its controller, on an object it manages",
			marker: true,
			owners: []metav1.OwnerReference{other, {
				APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance", Name: "inst", UID: "inst-uid",
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := applyTestContext(t, interceptor.Funcs{})
			seeded := cnpgCluster(c, 1)
			seeded.SetOwnerReferences(tt.owners)
			if tt.marker {
				seeded.SetAnnotations(map[string]string{InstanceUIDAnnotation: "inst-uid"})
			}
			require.NoError(t, c.Client().Create(t.Context(), seeded))

			require.NoError(t, c.Apply(cnpgCluster(c, 2), WithoutOwner()))

			got := getCNPGCluster(t, c)
			assert.Equal(t, []metav1.OwnerReference{other}, got.GetOwnerReferences(), "only the owner reference to the Instance is removed")
			assert.Equal(t, "inst-uid", got.GetAnnotations()[InstanceUIDAnnotation])
			assert.Equal(t, map[string]any{"instances": int64(2)}, got.Object["spec"])

			require.NoError(t, c.Apply(cnpgCluster(c, 3), WithoutOwner()), "the next sync")
			assert.Equal(t, []metav1.OwnerReference{other}, getCNPGCluster(t, c).GetOwnerReferences())
		})
	}
}

func TestApplyWithoutOwnerRefusesAnOwnerReferenceToTheInstance(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	desired := configMap(c, map[string]string{"a": "1"})
	require.NoError(t, controllerutil.SetControllerReference(c.Instance(), desired, c.Client().Scheme()))

	require.ErrorContains(t, c.Apply(desired, WithoutOwner()), "sets an owner reference to the Instance")

	exists, err := c.Exists(&corev1.ConfigMap{}, "cm")
	require.NoError(t, err)
	assert.False(t, exists, "nothing is written")
}

func TestApplyKeepsTheSpecOfAnUnregisteredUnstructuredKind(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	_, err := c.Client().Scheme().New(schema.GroupVersionKind{Group: "postgresql.cnpg.io", Version: "v1", Kind: "Cluster"})
	require.True(t, runtime.IsNotRegisteredError(err), "the kind is not in the scheme")

	require.NoError(t, c.Apply(cnpgCluster(c, 1)))
	assert.Equal(t, map[string]any{"instances": int64(1)}, getCNPGCluster(t, c).Object["spec"], "Apply creates it with its spec")

	require.NoError(t, c.Apply(cnpgCluster(c, 2)))
	assert.Equal(t, map[string]any{"instances": int64(2)}, getCNPGCluster(t, c).Object["spec"], "Apply updates its spec")

	require.NoError(t, c.ApplyShared(cnpgCluster(c, 3)))
	assert.Equal(t, map[string]any{"instances": int64(3)}, getCNPGCluster(t, c).Object["spec"], "ApplyShared updates its spec")
}

func TestApplyReadsOwnersWithTheAPIReader(t *testing.T) {
	t.Parallel()
	var cachedReads int
	c := applyTestContext(t, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			cachedReads++
			return cl.Get(ctx, key, obj, opts...)
		},
	})
	apiServer := fake.NewClientBuilder().
		WithScheme(c.Client().Scheme()).
		WithObjects(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: applyTestNamespace}}).
		Build()
	c.SetAPIReader(apiServer)

	var notControlled *ResourceNotControlledError
	require.ErrorAs(t, c.Apply(configMap(c, map[string]string{"a": "1"})), &notControlled)
	assert.Zero(t, cachedReads, "the client, and so its cache, is not read")
}

func TestApplyStopsWhenTheOwnerCannotBeRead(t *testing.T) {
	t.Parallel()
	var applied bool
	c := applyTestContext(t, interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, key.Name, errors.New("no get"))
		},
		Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			applied = true
			return cl.Apply(ctx, obj, opts...)
		},
	})

	for name, apply := range map[string]func(client.Object) error{
		"Apply":               func(obj client.Object) error { return c.Apply(obj) },
		"Apply without owner": func(obj client.Object) error { return c.Apply(obj, WithoutOwner()) },
		"ApplyShared":         c.ApplyShared,
	} {
		err := apply(configMap(c, map[string]string{"a": "1"}))
		assert.True(t, apierrors.IsForbidden(err), "%s: %v", name, err)
	}
	assert.False(t, applied)
}

func TestApplySharedWritesIntoAnObjectSomeoneElseCreated(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Client().Apply(t.Context(),
		corev1ac.Secret("users", applyTestNamespace).WithData(map[string][]byte{"USER": []byte("operator")}),
		client.FieldOwner("engine-operator"),
	))
	users := func() *corev1.Secret {
		t.Helper()
		got := &corev1.Secret{}
		require.NoError(t, c.Get(got, "users"))
		return got
	}

	require.NoError(t, c.ApplyShared(&corev1.Secret{
		ObjectMeta: c.ObjectMeta("users"),
		Data:       map[string][]byte{"TOKEN": []byte("token")},
	}))

	got := users()
	assert.Equal(t, map[string][]byte{"USER": []byte("operator"), "TOKEN": []byte("token")}, got.Data)
	assert.Empty(t, got.OwnerReferences, "the Instance is not made an owner")

	require.NoError(t, c.ApplyShared(&corev1.Secret{ObjectMeta: c.ObjectMeta("users")}))
	assert.Equal(t, map[string][]byte{"USER": []byte("operator")}, users().Data, "only the key the provider stopped setting is removed")
}

func TestApplySharedDoesNotCreate(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	err := c.ApplyShared(&corev1.Secret{ObjectMeta: c.ObjectMeta("users"), Data: map[string][]byte{"TOKEN": []byte("token")}})

	require.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err), "the provider can wait for the object: %v", err)
	exists, err := c.Exists(&corev1.Secret{}, "users")
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestApplySharedKeepsTheInstancesOwnerReference(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"})))

	require.NoError(t, c.ApplyShared(configMap(c, map[string]string{"a": "2"})))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "2"}, got.Data)
	assert.True(t, metav1.IsControlledBy(got, c.Instance()), "an object Apply created is still deleted with the Instance")
}

func TestApplySharedKeepsTheMarkOfAnObjectAppliedWithoutOwner(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"}), WithoutOwner()))

	require.NoError(t, c.ApplyShared(configMap(c, map[string]string{"a": "2"})))

	got := getConfigMap(t, c)
	assert.Equal(t, map[string]string{"a": "2"}, got.Data)
	assert.Empty(t, got.OwnerReferences)
	assert.Equal(t, "inst-uid", got.Annotations[InstanceUIDAnnotation])
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "3"}), WithoutOwner()), "the Instance still manages it")
}

func TestApplyPreservesFieldsOwnedByAnotherManager(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"})))
	require.NoError(t, c.Client().Apply(t.Context(),
		corev1ac.ConfigMap("cm", applyTestNamespace).WithData(map[string]string{"operator": "injected"}),
		client.FieldOwner("engine-operator"),
	))

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "2"})))

	assert.Equal(t, map[string]string{"a": "2", "operator": "injected"}, getConfigMap(t, c).Data)
}

func TestApplyRemovesFieldsNoLongerSet(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1", "b": "2"})))
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"})))

	assert.Equal(t, map[string]string{"a": "1"}, getConfigMap(t, c).Data)
}

func TestApplyRejectsObjectFromGet(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})
	require.NoError(t, c.Apply(configMap(c, map[string]string{"a": "1"})))

	existing := getConfigMap(t, c)
	existing.Data["a"] = "changed"

	require.ErrorContains(t, c.Apply(existing), "freshly built object")
	assert.Equal(t, "1", getConfigMap(t, c).Data["a"])
}

func TestApplyBodyOmitsStatusAndNulls(t *testing.T) {
	t.Parallel()
	var body map[string]any
	c := applyTestContext(t, interceptor.Funcs{
		Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			data, err := json.Marshal(obj)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &body))
			return cl.Apply(ctx, obj, opts...)
		},
	})

	// A StatefulSet serializes an empty status and a null spec.selector.
	require.NoError(t, c.Apply(&appsv1.StatefulSet{
		ObjectMeta: c.ObjectMeta("sts"),
		Spec:       appsv1.StatefulSetSpec{ServiceName: "svc"},
	}))

	require.NotNil(t, body)
	assert.NotContains(t, body, "status")
	spec, ok := body["spec"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, spec, "selector")
}

func TestApplyBodyDropsOnlyImplicitEmptyStructs(t *testing.T) {
	t.Parallel()
	var body map[string]any
	c := applyTestContext(t, interceptor.Funcs{
		Apply: func(ctx context.Context, cl client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			data, err := json.Marshal(obj)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &body))
			return cl.Apply(ctx, obj, opts...)
		},
	})

	require.NoError(t, c.Apply(&appsv1.StatefulSet{
		ObjectMeta: c.ObjectMeta("sts"),
		Spec: appsv1.StatefulSetSpec{
			ServiceName: "svc",
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "c", Image: "img"}},
				Volumes: []corev1.Volume{{
					Name:         "v",
					VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
				}},
			}},
		},
	}))

	template := nested(t, body, "spec", "template")
	assert.NotContains(t, template, "metadata", "empty value ObjectMeta is dropped")
	podSpec := nested(t, template, "spec")
	container := firstItem(t, podSpec, "containers")
	assert.NotContains(t, container, "resources", "empty value struct is dropped")
	volume := firstItem(t, podSpec, "volumes")
	assert.Equal(t, make(map[string]any), volume["emptyDir"], "empty pointer struct is kept")
}

func nested(t *testing.T, m map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, k := range keys {
		next, ok := m[k].(map[string]any)
		require.True(t, ok, "missing object at %q", k)
		m = next
	}
	return m
}

func firstItem(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	list, ok := m[key].([]any)
	require.True(t, ok, "missing list at %q", key)
	require.NotEmpty(t, list)
	item, ok := list[0].(map[string]any)
	require.True(t, ok, "first %q item is not an object", key)
	return item
}

func TestPruneNulls(t *testing.T) {
	t.Parallel()

	got := map[string]any{
		"keep":  "value",
		"drop":  nil,
		"empty": make(map[string]any),
		"nested": map[string]any{
			"drop": nil,
			"keep": false,
		},
		"list": []any{
			map[string]any{"drop": nil, "keep": int64(0)},
			"item",
		},
	}
	pruneNulls(got)

	assert.Equal(
		t,
		map[string]any{
			"keep":   "value",
			"empty":  make(map[string]any),
			"nested": map[string]any{"keep": false},
			"list": []any{
				map[string]any{"keep": int64(0)},
				"item",
			},
		},
		got,
	)
}

// The runtime marks the objects it creates as managed by OpenEverest. The
// label is informational: nothing selects by it.
func TestObjectMetaLabels(t *testing.T) {
	t.Parallel()
	c := applyTestContext(t, interceptor.Funcs{})

	meta := c.ObjectMeta("cm")

	assert.Equal(t, "cm", meta.Name)
	assert.Equal(t, applyTestNamespace, meta.Namespace)
	assert.Equal(t, "openeverest", meta.Labels["app.kubernetes.io/managed-by"])
	assert.Equal(t, "test", meta.Labels[contract.ProviderLabel])
}
