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

package crds_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/validation"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/crds"
	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
)

// crdDir holds the CRDs controller-gen writes, in the api module.
const crdDir = "../../api/crds"

// TestCRDsPassValidation runs the checks kube-apiserver runs when the CRDs
// are installed, the CEL cost estimator included, so a rule that exceeds the
// cost budget fails here rather than at install time.
func TestCRDsPassValidation(t *testing.T) {
	t.Parallel()

	files, err := fs.Glob(crds.CRDs, "*.openeverest.io_*.yaml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		t.Run(file, func(t *testing.T) {
			t.Parallel()

			raw, err := fs.ReadFile(crds.CRDs, file)
			require.NoError(t, err)
			crd := &apiextensionsv1.CustomResourceDefinition{}
			require.NoError(t, yaml.Unmarshal(raw, crd))
			crd.Status.StoredVersions = []string{crd.Spec.Versions[0].Name}

			internal := &apiextensions.CustomResourceDefinition{}
			require.NoError(t, apiextensionsv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(crd, internal, nil))
			assert.Empty(t, apiextensionsvalidation.ValidateCustomResourceDefinition(t.Context(), internal))
		})
	}
}

// removalRuleCase changes a stored Instance and says what the API server
// must answer.
type removalRuleCase struct {
	name   string
	change func(spec map[string]any)
	// denied is the error the write must fail with, or "" when it must be
	// accepted.
	denied string
}

const (
	notRemoved   = "Forbidden: may not be removed once set"
	notChanged   = "Forbidden: may not be changed or removed once set"
	sizeRequired = "spec.components[engine].storage.size: Required value: is required when type is Persistent"
)

// TestInstanceRemovalRules writes each change as a full update.
func TestInstanceRemovalRules(t *testing.T) {
	t.Parallel()

	tests := []removalRuleCase{
		// Removing a field that sizes a component is denied.
		{name: "removing replicas", change: unset("components", "engine", "replicas"), denied: "spec.components[engine].replicas: " + notRemoved},
		{name: "removing storage", change: unset("components", "engine", "storage"), denied: "spec.components[engine].storage: " + notRemoved},
		{name: "removing storage.size", change: unset("components", "engine", "storage", "size"), denied: sizeRequired},
		{name: "removing storage.storageClass", change: unset("components", "engine", "storage", "storageClass"), denied: "spec.components[engine].storage.storageClass: " + notChanged},
		{name: "changing storage.storageClass", change: set("fast", "components", "engine", "storage", "storageClass"), denied: "spec.components[engine].storage.storageClass: " + notChanged},
		{name: "removing a field of another component", change: unset("components", "proxy", "replicas"), denied: "spec.components[proxy].replicas: " + notRemoved},
		{name: "removing a component's type", change: unset("components", "engine", "type"), denied: "spec.components[engine].type: " + notRemoved},
		{name: "removing storage without changing the type", change: chain(set("proxysql", "components", "proxy", "type"), unset("components", "proxy", "storage")), denied: "spec.components[proxy].storage: " + notRemoved},

		// A write that changes the type may drop or change storage, which
		// can be dead config for the new type.
		{name: "removing storage while changing the type", change: chain(set("haproxy", "components", "proxy", "type"), unset("components", "proxy", "storage"))},
		{name: "changing storage.storageClass while changing the type", change: chain(set("haproxy", "components", "proxy", "type"), set("fast", "components", "proxy", "storage", "storageClass"))},

		// Changing a value is not removing it.
		{name: "scaling up", change: set(int64(5), "components", "engine", "replicas")},
		{name: "scaling down", change: set(int64(1), "components", "engine", "replicas")},
		{name: "growing storage", change: set("20Gi", "components", "engine", "storage", "size")},
		{name: "changing the type", change: set("mongos", "components", "engine", "type")},
		{name: "changing resources", change: set("2", "components", "engine", "resources", "limits", "cpu")},
		{name: "setting a storage class for the first time", change: set("fast", "components", "arbiter", "storage", "storageClass")},

		// resources and schedulingPolicy are free to change, clear or remove.
		{name: "removing resources", change: unset("components", "engine", "resources")},
		{name: "removing schedulingPolicy", change: unset("components", "engine", "schedulingPolicy")},
		{name: "clearing resources with {}", change: set(make(map[string]any), "components", "engine", "resources")},
		{name: "clearing schedulingPolicy with {}", change: set(make(map[string]any), "components", "engine", "schedulingPolicy")},
		{name: "removing resources.limits", change: unset("components", "engine", "resources", "limits")},
		{name: "removing a resource limit", change: unset("components", "engine", "resources", "limits", "cpu")},
		{name: "removing a nodeSelector key", change: unset("components", "engine", "schedulingPolicy", "nodeSelector", "disk")},
		{name: "emptying the tolerations", change: set([]any{}, "components", "engine", "schedulingPolicy", "tolerations")},

		// Not covered by the rules.
		{name: "removing service", change: unset("components", "engine", "service")},
		{name: "removing a component", change: unset("components", "proxy")},
		{name: "removing spec.components", change: unset("components")},
		{name: "adding replicas", change: set(int64(3), "components", "arbiter", "replicas")},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			require.NoError(t, c.Create(t.Context(), obj))
			tt.change(specOf(t, obj))

			assertDenied(t, c.Update(t.Context(), obj), tt.denied)
		})
	}
}

// TestInstanceRemovalRulesMergePatch sends the changes as JSON merge
// patches, which Helm 3, kubectl patch and everestctl instance update send.
func TestInstanceRemovalRulesMergePatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		patch  string
		denied string
	}{
		{name: "replicas: null", patch: `{"spec":{"components":{"engine":{"replicas":null}}}}`, denied: "spec.components[engine].replicas: " + notRemoved},
		{name: "storage.size: null", patch: `{"spec":{"components":{"engine":{"storage":{"size":null}}}}}`, denied: sizeRequired},
		{name: "storageClass: null", patch: `{"spec":{"components":{"engine":{"storage":{"storageClass":null}}}}}`, denied: "spec.components[engine].storage.storageClass: " + notChanged},
		{name: "resources: null", patch: `{"spec":{"components":{"engine":{"resources":null}}}}`},
		{name: "schedulingPolicy: null", patch: `{"spec":{"components":{"engine":{"schedulingPolicy":null}}}}`},
		{name: "resources: {}", patch: `{"spec":{"components":{"engine":{"resources":{}}}}}`},
		{name: "the last resource limit: null", patch: `{"spec":{"components":{"engine":{"resources":{"limits":{"cpu":null,"memory":null},"requests":null}}}}}`},
		{name: "scaling up", patch: `{"spec":{"components":{"engine":{"replicas":5}}}}`},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			require.NoError(t, c.Create(t.Context(), obj))

			assertDenied(t, c.Patch(t.Context(), obj, client.RawPatch(types.MergePatchType, []byte(tt.patch))), tt.denied)
		})
	}
}

// TestInstanceRemovalRulesServerSideApply applies the changes as one field
// manager, as Flux, Argo CD with ServerSideApply=true and kubectl apply
// --server-side do. Applying a spec without a field the manager applied
// before removes it.
func TestInstanceRemovalRulesServerSideApply(t *testing.T) {
	t.Parallel()

	tests := []removalRuleCase{
		{name: "dropping replicas", change: unset("components", "engine", "replicas"), denied: "spec.components[engine].replicas: " + notRemoved},
		{name: "dropping storage.size", change: unset("components", "engine", "storage", "size"), denied: sizeRequired},
		{name: "dropping resources", change: unset("components", "engine", "resources")},
		{name: "dropping schedulingPolicy", change: unset("components", "engine", "schedulingPolicy")},
		{name: "resources: {}", change: set(make(map[string]any), "components", "engine", "resources")},
		{name: "schedulingPolicy: {}", change: set(make(map[string]any), "components", "engine", "schedulingPolicy")},
		{name: "resources: {limits: {}}", change: set(make(map[string]any), "components", "engine", "resources", "limits")},
		{name: "scaling up", change: set(int64(5), "components", "engine", "replicas")},
	}

	c, namespace := apiServerClient(t)
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Apply fills in the object it is given, so each apply gets a
			// manifest of its own.
			manifest := func() *unstructured.Unstructured {
				obj := sizedInstance(namespace)
				obj.SetGenerateName("")
				obj.SetName(fmt.Sprintf("ssa-%d", i))
				return obj
			}
			require.NoError(t, c.Apply(t.Context(), client.ApplyConfigurationFromUnstructured(manifest()), client.FieldOwner("gitops")))
			obj := manifest()
			tt.change(specOf(t, obj))
			want := specOf(t, manifest())
			tt.change(want)

			err := c.Apply(t.Context(), client.ApplyConfigurationFromUnstructured(obj), client.FieldOwner("gitops"))
			assertDenied(t, err, tt.denied)
			if tt.denied != "" {
				return
			}
			// The atomic groups are stored as applied: {} stays {}. The CRD
			// defaults storage.type.
			stored := &unstructured.Unstructured{}
			stored.SetGroupVersionKind(obj.GroupVersionKind())
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), stored))
			assert.Equal(t, withDefaultStorageType(t, want)["components"], specOf(t, stored)["components"])
		})
	}
}

// TestInstanceStoredEmptyType checks that a stored type "", which typed Go
// clients drop on update, doesn't make every update fail. The CRD no longer
// accepts type "", so a stored one predates it and can't be created here:
// the rule is checked in process.
func TestInstanceStoredEmptyType(t *testing.T) {
	t.Parallel()

	validate := componentTransitionValidator(t)
	old := map[string]any{"type": "", "replicas": int64(3)}
	assert.Empty(t, validate(map[string]any{"replicas": int64(3)}, old))
	assert.NotEmpty(t, validate(map[string]any{"replicas": int64(3)}, map[string]any{"type": "mongod", "replicas": int64(3)}))
}

func TestStorageSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		size   any
		denied string
	}{
		{size: "10Gi"},
		{size: int64(10)},
		{size: nil, denied: sizeRequired},
		{size: "0", denied: "spec.components[engine].storage.size: Invalid value: must be greater than 0"},
		// A spelling of zero the rule misses: provider-runtime refuses it.
		{size: "0m"},
		{size: "0Gi", denied: "must be greater than 0"},
		{size: "-1Gi", denied: "must be greater than 0"},
		{size: int64(0), denied: "must be greater than 0"},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.size), func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			if tt.size == nil {
				unset("components", "engine", "storage", "size")(specOf(t, obj))
			} else {
				set(tt.size, "components", "engine", "storage", "size")(specOf(t, obj))
			}
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestInstanceWithoutStorageSizeStaysEditable checks an Instance stored
// before storage.size was required, with storage: {} as alpha.2 stored it.
// Its own API server is started, as the test swaps the Instance CRD for one
// without the storage rules or a default type to store it. CRD defaults
// also apply on read, so the storage reads back as {type: Persistent}.
// CRD validation ratcheting keeps the Instance editable as long as its
// storage is unchanged, through an unstructured client and through a typed
// Go client, such as the API server's, which omits the zero size. The
// storage may also move to Ephemeral or be removed; once it has a size, it
// may not be removed.
func TestInstanceWithoutStorageSizeStaysEditable(t *testing.T) {
	t.Parallel()

	c, namespace := privateAPIServerClient(t)
	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: "instances.core.openeverest.io"}, crd))
	required := crd.DeepCopy()

	component := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["components"].AdditionalProperties.Schema
	storage := component.Properties["storage"]
	storage.XValidations = nil
	storageType := storage.Properties["type"]
	storageType.Default = nil
	storage.Properties["type"] = storageType
	component.Properties["storage"] = storage
	require.NoError(t, c.Update(t.Context(), crd))

	// The engine's storage has neither a size nor a class.
	unsized := func(name string) *unstructured.Unstructured {
		obj := sizedInstance(namespace)
		obj.SetGenerateName("")
		obj.SetName(name)
		unset("components", "engine", "storage", "size")(specOf(t, obj))
		unset("components", "engine", "storage", "storageClass")(specOf(t, obj))
		return obj
	}
	createUnsized := func(ct *assert.CollectT) {
		assert.NoError(ct, c.Create(t.Context(), unsized("unstructured")))
	}
	require.EventuallyWithT(t, createUnsized, 30*time.Second, 200*time.Millisecond, "the relaxed CRD is served")
	for _, name := range []string{"typed", "old-client", "ephemeral", "removed"} {
		require.NoError(t, c.Create(t.Context(), unsized(name)))
	}

	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: crd.Name}, crd))
	required.ResourceVersion = crd.ResourceVersion
	require.NoError(t, c.Update(t.Context(), required))
	refuseUnsized := func(ct *assert.CollectT) {
		assert.Error(ct, c.Create(t.Context(), unsized("probe")))
	}
	require.EventuallyWithT(t, refuseUnsized, 30*time.Second, 200*time.Millisecond, "the CRD requiring storage.size is served")

	get := func(name string) *unstructured.Unstructured {
		in := &unstructured.Unstructured{}
		in.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind("Instance"))
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, in))
		return in
	}
	update := func(name string, change func(map[string]any)) error {
		in := get(name)
		change(specOf(t, in))
		return c.Update(t.Context(), in)
	}
	stored, _, err := unstructured.NestedMap(specOf(t, get("unstructured")), "components", "engine", "storage")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"type": "Persistent"}, stored, "defaults apply on read")

	require.NoError(t, update("unstructured", set(int64(5), "components", "engine", "replicas")), "storage untouched")
	require.NoError(t, update("unstructured", unset("components", "engine", "resources")), "storage untouched")
	assertDenied(t, update("unstructured", set("fast", "components", "engine", "storage", "storageClass")), sizeRequired)
	require.NoError(t, update("unstructured", set("10Gi", "components", "engine", "storage", "size")), "setting the size")
	assertDenied(t, update("unstructured", unset("components", "engine", "storage")), "spec.components[engine].storage: "+notRemoved)

	// A client that read the Instance before storage.type existed sends
	// storage: {}, which defaulting turns into what is stored.
	require.NoError(t, update("old-client", chain(
		set(int64(5), "components", "engine", "replicas"),
		set(make(map[string]any), "components", "engine", "storage"),
	)))
	require.NoError(t, update("ephemeral", set(map[string]any{"type": "Ephemeral"}, "components", "engine", "storage")))
	require.NoError(t, update("removed", unset("components", "engine", "storage")))

	// A typed Go client omits the zero size, so it writes the storage back
	// unchanged.
	typed := &corev1alpha1.Instance{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: "typed"}, typed))
	engine := typed.Spec.Components["engine"]
	assert.Equal(t, corev1alpha1.StorageTypePersistent, engine.Storage.Type)
	engine.Replicas = new(int32(5))
	typed.Spec.Components["engine"] = engine
	require.NoError(t, c.Update(t.Context(), typed))
	engine.Storage.Size = resource.MustParse("10Gi")
	typed.Spec.Components["engine"] = engine
	require.NoError(t, c.Update(t.Context(), typed))
}

// TestStorageType creates an Instance with each storage and checks what
// the API server stores. A missing type is stored as Persistent, which
// requires a size; Ephemeral refuses a size and a class.
func TestStorageType(t *testing.T) {
	t.Parallel()

	const ephemeralForbids = "Forbidden: may not be set when type is Ephemeral"
	tests := []struct {
		name    string
		storage map[string]any
		// stored is the storage.type the API server stores.
		stored string
		denied string
	}{
		{name: "a size", storage: map[string]any{"size": "10Gi"}, stored: "Persistent"},
		{name: "Persistent with a size", storage: map[string]any{"type": "Persistent", "size": "10Gi"}, stored: "Persistent"},
		{name: "Ephemeral", storage: map[string]any{"type": "Ephemeral"}, stored: "Ephemeral"},
		{name: "storage: {}", storage: make(map[string]any), denied: sizeRequired},
		{name: "Persistent without a size", storage: map[string]any{"type": "Persistent"}, denied: sizeRequired},
		{name: "a class alone", storage: map[string]any{"storageClass": "fast"}, denied: sizeRequired},
		{
			name:    "Ephemeral with a size",
			storage: map[string]any{"type": "Ephemeral", "size": "1Gi"},
			denied:  "spec.components[engine].storage.size: " + ephemeralForbids,
		},
		{
			name:    "Ephemeral with a class",
			storage: map[string]any{"type": "Ephemeral", "storageClass": "fast"},
			denied:  "spec.components[engine].storage.storageClass: " + ephemeralForbids,
		},
		{name: "an unknown type", storage: map[string]any{"type": "Tiered", "size": "1Gi"}, denied: `spec.components.engine.storage.type: Unsupported value: "Tiered"`},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			set(tt.storage, "components", "engine", "storage")(specOf(t, obj))
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
			if tt.denied != "" {
				return
			}
			got, _, err := unstructured.NestedString(specOf(t, obj), "components", "engine", "storage", "type")
			require.NoError(t, err)
			assert.Equal(t, tt.stored, got)
		})
	}
}

// TestStorageTypeChanges checks what the CRD lets a stored storage become.
// It has no rule on a change of type: the provider decides, and
// provider-runtime refuses one by default.
func TestStorageTypeChanges(t *testing.T) {
	t.Parallel()

	ephemeral := map[string]any{"type": "Ephemeral"}
	tests := []removalRuleCase{
		{name: "removing an Ephemeral storage", change: unset("components", "proxy", "storage"), denied: "spec.components[proxy].storage: " + notRemoved},
		{name: "Ephemeral to Persistent", change: set(map[string]any{"size": "2Gi"}, "components", "proxy", "storage")},
		{name: "Persistent to Ephemeral", change: set(ephemeral, "components", "arbiter", "storage")},
		// Ephemeral storage has no class, so moving to it removes the class.
		{name: "Persistent with a class to Ephemeral", change: set(ephemeral, "components", "engine", "storage"), denied: "spec.components[engine].storage.storageClass: " + notChanged},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			set(ephemeral, "components", "proxy", "storage")(specOf(t, obj))
			require.NoError(t, c.Create(t.Context(), obj))
			tt.change(specOf(t, obj))

			assertDenied(t, c.Update(t.Context(), obj), tt.denied)
		})
	}
}

// TestStorageTypeDefaultIsNotOwned checks that applying a storage without a
// type leaves the defaulted type to no field manager, so a later apply that
// sets it changes it.
func TestStorageTypeDefaultIsNotOwned(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	obj := sizedInstance(namespace)
	obj.SetGenerateName("")
	obj.SetName("ssa-storage-type")
	require.NoError(t, c.Apply(t.Context(), client.ApplyConfigurationFromUnstructured(obj), client.FieldOwner("gitops")))

	stored := &unstructured.Unstructured{}
	stored.SetGroupVersionKind(obj.GroupVersionKind())
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), stored))
	storageType, _, err := unstructured.NestedString(specOf(t, stored), "components", "engine", "storage", "type")
	require.NoError(t, err)
	assert.Equal(t, "Persistent", storageType)

	var owned map[string]any
	for _, entry := range stored.GetManagedFields() {
		if entry.Manager == "gitops" {
			require.NotNil(t, entry.FieldsV1)
			require.NoError(t, json.Unmarshal(entry.FieldsV1.GetRawBytes(), &owned))
		}
	}
	require.NotNil(t, owned, "gitops owns fields")
	storage, _, err := unstructured.NestedMap(owned, "f:spec", "f:components", "f:engine", "f:storage")
	require.NoError(t, err)
	assert.Contains(t, storage, "f:size")
	assert.NotContains(t, storage, "f:type")
}

func TestInstanceTypeMayNotBeEmpty(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	obj := sizedInstance(namespace)
	set("", "components", "engine", "type")(specOf(t, obj))
	err := c.Create(t.Context(), obj)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec.components.engine.type: Invalid value")
}

// TestInstanceRemovalRulesSkipCreate checks that the rules, which compare
// with the stored object, never deny a new Instance, whichever fields it
// leaves out.
func TestInstanceRemovalRulesSkipCreate(t *testing.T) {
	t.Parallel()

	c, namespace := apiServerClient(t)
	for name, spec := range map[string]map[string]any{
		"no components":     {"providerRef": map[string]any{"name": "percona-server-mongodb"}},
		"a bare component":  {"providerRef": map[string]any{"name": "percona-server-mongodb"}, "components": map[string]any{"engine": make(map[string]any)}},
		"every field given": sizedSpec(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			obj := instanceObject(namespace, spec)
			require.NoError(t, c.Create(t.Context(), obj))
		})
	}
}

// TestPresetsHaveNoTransitionRules checks that make generate strips the rules
// that read oldSelf and the defaults from the preset CRDs, and that a preset,
// which nothing reconciles from, takes every change an Instance refuses.
func TestPresetsHaveNoTransitionRules(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"core.openeverest.io_instancepresets.yaml", "core.openeverest.io_clusterinstancepresets.yaml"} {
		raw, err := fs.ReadFile(crds.CRDs, file)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "oldSelf", file)
		assert.NotContains(t, string(raw), "default:", file)
	}

	c, namespace := apiServerClient(t)
	for _, kind := range []string{"InstancePreset", "ClusterInstancePreset"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			preset := sizedSpec()
			set("replicaSet", "topology", "type")(preset)
			obj := instanceObject(namespace, preset)
			obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind(kind))
			if kind == "ClusterInstancePreset" {
				obj.SetNamespace("")
			}
			require.NoError(t, c.Create(t.Context(), obj))
			spec := specOf(t, obj)
			unset("components", "engine", "replicas")(spec)
			set("fast", "components", "engine", "storage", "storageClass")(spec)
			unset("components", "proxy", "storage")(spec)
			set("sharded", "topology", "type")(spec)
			require.NoError(t, c.Update(t.Context(), obj))
		})
	}
}

// sizedSpec returns a spec that sets every field the removal rules cover.
func sizedSpec() map[string]any {
	return map[string]any{
		"providerRef": map[string]any{"name": "percona-server-mongodb"},
		"components": map[string]any{
			"engine": map[string]any{
				"type":     "mongod",
				"replicas": int64(3),
				"storage":  map[string]any{"size": "10Gi", "storageClass": "standard"},
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "500m"},
					"limits":   map[string]any{"cpu": "1", "memory": "2Gi"},
				},
				"schedulingPolicy": map[string]any{
					"nodeSelector": map[string]any{"disk": "ssd", "zone": "a"},
					"tolerations":  []any{map[string]any{"key": "dedicated", "operator": "Exists"}},
				},
				"service": map[string]any{"serviceType": "ClusterIP"},
			},
			"proxy": map[string]any{
				"type":     "proxysql",
				"replicas": int64(2),
				"storage":  map[string]any{"size": "2Gi", "storageClass": "standard"},
			},
			"arbiter": map[string]any{"type": "mongod", "storage": map[string]any{"size": "1Gi"}},
		},
	}
}

// withDefaultStorageType returns spec with the storage.type the CRD
// defaults set on every storage that has none.
func withDefaultStorageType(t *testing.T, spec map[string]any) map[string]any {
	t.Helper()
	components, ok := spec["components"].(map[string]any)
	if !ok {
		return spec
	}
	for _, component := range components {
		storage, ok := component.(map[string]any)["storage"].(map[string]any)
		if ok && storage["type"] == nil {
			storage["type"] = "Persistent"
		}
	}
	return spec
}

func sizedInstance(namespace string) *unstructured.Unstructured {
	return instanceObject(namespace, sizedSpec())
}

func instanceObject(namespace string, spec map[string]any) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	obj.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind("Instance"))
	obj.SetNamespace(namespace)
	obj.SetGenerateName("removal-")
	return obj
}

func specOf(t *testing.T, obj *unstructured.Unstructured) map[string]any {
	t.Helper()
	spec, ok := obj.Object["spec"].(map[string]any)
	require.True(t, ok)
	return spec
}

// assertDenied checks that err is the denial want, or nil when want is "".
func assertDenied(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		require.NoError(t, err)
		return
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), want)
}

// componentTransitionValidator returns a function that runs the CEL rules
// of the Instance CRD's component schema on an update from old to obj, as
// the API server does.
func componentTransitionValidator(t *testing.T) func(obj, old map[string]any) field.ErrorList {
	t.Helper()
	schema := crdSchemaAt(t, "core.openeverest.io_instances.yaml", []string{"spec", "components", "{}"})
	internal := &apiextensions.JSONSchemaProps{}
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(&schema, internal, nil))
	structural, err := structuralschema.NewStructural(internal)
	require.NoError(t, err)
	validator := cel.NewValidator(structural, false, celconfig.PerCallLimit)
	return func(obj, old map[string]any) field.ErrorList {
		errs, _ := validator.Validate(t.Context(), field.NewPath("spec", "components").Key("engine"), structural, obj, old, celconfig.RuntimeCELCostBudget)
		return errs
	}
}

// chain returns a change that applies changes in order.
func chain(changes ...func(map[string]any)) func(map[string]any) {
	return func(spec map[string]any) {
		for _, change := range changes {
			change(spec)
		}
	}
}

// unset returns a change that removes the field at path under spec.
func unset(path ...string) func(map[string]any) {
	return func(spec map[string]any) {
		unstructured.RemoveNestedField(spec, path...)
	}
}

// set returns a change that sets the field at path under spec.
func set(value any, path ...string) func(map[string]any) {
	return func(spec map[string]any) {
		if err := unstructured.SetNestedField(spec, value, path...); err != nil {
			panic(err)
		}
	}
}

// The tests that need an API server share one, started by the first and
// serving the CRDs of api/crds. They are skipped unless
// KUBEBUILDER_ASSETS is set, as make test does.
type testAPIServer struct {
	once sync.Once
	env  *envtest.Environment
	cfg  *rest.Config
	err  error
}

var sharedAPIServer testAPIServer //nolint:gochecknoglobals // one API server per test binary

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedAPIServer.env != nil {
		_ = sharedAPIServer.env.Stop()
	}
	os.Exit(code)
}

// apiServerClient returns a client of the shared API server and a
// namespace of its own.
func apiServerClient(t *testing.T) (client.Client, string) { //nolint:ireturn // the client interface is what tests use
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: run make test")
	}
	s := &sharedAPIServer
	s.once.Do(func() {
		s.env = &envtest.Environment{
			CRDDirectoryPaths:     []string{crdDir},
			ErrorIfCRDPathMissing: true,
		}
		s.cfg, s.err = s.env.Start()
	})
	require.NoError(t, s.err)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	require.NoError(t, extensionsv1alpha1.AddToScheme(scheme))
	c, err := client.New(s.cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "test-"}}
	require.NoError(t, c.Create(t.Context(), ns))
	return c, ns.Name
}

// privateAPIServerClient starts an API server for the test alone, for a
// test that changes a CRD, and returns a client of it, which also knows
// CRDs, and a namespace.
func privateAPIServerClient(t *testing.T) (client.Client, string) { //nolint:ireturn // the client interface is what tests use
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: run make test")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{crdDir},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { _ = env.Stop() })
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: "test-"}}
	require.NoError(t, c.Create(t.Context(), ns))
	return c, ns.Name
}

// crdSchemaAt walks a generated CRD schema: "[]" steps into list items,
// "{}" into map values, anything else into a property.
func crdSchemaAt(t *testing.T, crdFile string, path []string) apiextensionsv1.JSONSchemaProps {
	t.Helper()

	raw, err := fs.ReadFile(crds.CRDs, crdFile)
	require.NoError(t, err)
	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, yaml.Unmarshal(raw, crd))
	require.Len(t, crd.Spec.Versions, 1)

	schema := *crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	for _, step := range path {
		switch step {
		case "[]":
			require.NotNil(t, schema.Items, "%s: no list items before %v", crdFile, path)
			schema = *schema.Items.Schema
		case "{}":
			require.NotNil(t, schema.AdditionalProperties, "%s: no map values before %v", crdFile, path)
			schema = *schema.AdditionalProperties.Schema
		default:
			child, ok := schema.Properties[step]
			require.True(t, ok, "%s: no property %q in %v", crdFile, step, path)
			schema = child
		}
	}

	return schema
}
