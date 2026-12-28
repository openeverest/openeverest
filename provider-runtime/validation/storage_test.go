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

package validation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

const (
	ephemeralUnsupported = `spec.components[engine].storage.type: Unsupported value: "Ephemeral": ` +
		"provider valkey does not support Ephemeral storage for component engine in the standalone topology"
	sizeNotPositive = `spec.components[engine].storage.size: Invalid value: "0": must be greater than 0`
	// ephemeralDeclared declares the storage types the engine accepts.
	ephemeralDeclared = "properties:\n  storage:\n    properties:\n      type: {enum: [Persistent, Ephemeral]}\n      size: {}\n      storageClass: {}"
)

// storageProvider returns a provider named valkey whose standalone topology,
// the default one, declares the engine's supportedFields as the YAML
// supportedFields, or nothing when it is empty.
func storageProvider(t *testing.T, supportedFields string) *v1alpha1.Provider {
	t.Helper()
	member := v1alpha1.TopologyComponent{}
	if supportedFields != "" {
		member.SupportedFields = &common.ParametersSchema{}
		schema := "openAPIV3Schema:\n  " + strings.ReplaceAll(supportedFields, "\n", "\n  ")
		require.NoError(t, yaml.Unmarshal([]byte(schema), member.SupportedFields))
	}
	return &v1alpha1.Provider{Spec: v1alpha1.ProviderSpec{
		ComponentTypes:  map[string]v1alpha1.ComponentType{"valkey": {}, "valkey-sentinel": {}},
		Components:      map[string]v1alpha1.Component{"engine": {Type: "valkey"}},
		DefaultTopology: "standalone",
		Topologies: map[string]v1alpha1.Topology{
			"standalone": {Components: map[string]v1alpha1.TopologyComponent{"engine": member}},
		},
	}}
}

// storageInstance returns a standalone valkey Instance whose engine has
// storage.
func storageInstance(storage *v1alpha1.Storage) *v1alpha1.Instance {
	return &v1alpha1.Instance{Spec: v1alpha1.InstanceSpec{
		ProviderRef: common.ObjectRef{Name: "valkey"},
		Topology:    &v1alpha1.TopologySpec{Type: "standalone"},
		Components:  map[string]v1alpha1.ComponentSpec{"engine": {Storage: storage}},
	}}
}

func sized(size string) *v1alpha1.Storage {
	return &v1alpha1.Storage{Size: resource.MustParse(size)}
}

func typed(storageType v1alpha1.StorageType, size string) *v1alpha1.Storage {
	s := &v1alpha1.Storage{Type: storageType}
	if size != "" {
		s.Size = resource.MustParse(size)
	}
	return s
}

func TestRun_StorageSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		storage *v1alpha1.Storage
		want    []string
	}{
		{name: "a positive size", storage: sized("10Gi")},
		{name: "a positive size of type Persistent", storage: typed(v1alpha1.StorageTypePersistent, "1")},
		{name: "no storage", storage: nil},
		// The spellings of zero the CRD's rule lets through.
		{name: "0m", storage: sized("0m"), want: []string{sizeNotPositive}},
		{name: "0.0", storage: sized("0.0"), want: []string{sizeNotPositive}},
		{name: "00", storage: sized("00"), want: []string{sizeNotPositive}},
		{name: "0Pi", storage: sized("0Pi"), want: []string{sizeNotPositive}},
		{name: "a negative size", storage: sized("-1Gi"), want: []string{
			`spec.components[engine].storage.size: Invalid value: "-1Gi": must be greater than 0`,
		}},
		// Stored before the size was required, or by a client that skipped
		// CRD defaulting.
		{name: "no size", storage: &v1alpha1.Storage{}, want: []string{sizeNotPositive}},
		{name: "no size of type Persistent", storage: typed(v1alpha1.StorageTypePersistent, ""), want: []string{sizeNotPositive}},
		{name: "Ephemeral needs no size", storage: typed(v1alpha1.StorageTypeEphemeral, "")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Run(t.Context(), &recordingValidator{}, controller.ValidationInput{
				Instance: storageInstance(tc.storage),
				Provider: storageProvider(t, ephemeralDeclared),
			})

			assert.Equal(t, tc.want, errorStrings(res.Errors))
		})
	}
}

func TestRun_StorageTypeOptIn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		supportedFields string
		storage         *v1alpha1.Storage
		// noTopology leaves spec.topology.type unset, so the provider's
		// default topology runs.
		noTopology bool
		want       []string
	}{
		// Persistent, the default, is accepted whatever is declared.
		{name: "Persistent with nothing declared", storage: typed(v1alpha1.StorageTypePersistent, "1Gi")},
		{name: "Persistent with storage declared whole", supportedFields: "properties:\n  storage: {}", storage: typed(v1alpha1.StorageTypePersistent, "1Gi")},
		{
			name:            "Persistent with size and storageClass declared but not type",
			supportedFields: "properties:\n  storage:\n    properties:\n      size: {}\n      storageClass: {}",
			storage:         &v1alpha1.Storage{Type: v1alpha1.StorageTypePersistent, Size: resource.MustParse("1Gi"), StorageClass: new("fast")},
		},
		{
			name:            "Persistent with an enum that lists only Ephemeral",
			supportedFields: "properties:\n  storage:\n    properties:\n      type: {enum: [Ephemeral]}\n      size: {}",
			storage:         typed(v1alpha1.StorageTypePersistent, "1Gi"),
		},

		// Ephemeral must be listed.
		{name: "Ephemeral with nothing declared", storage: typed(v1alpha1.StorageTypeEphemeral, ""), want: []string{ephemeralUnsupported}},
		{
			name:            "Ephemeral with storage declared whole",
			supportedFields: "properties:\n  storage: {}",
			storage:         typed(v1alpha1.StorageTypeEphemeral, ""),
			want:            []string{ephemeralUnsupported},
		},
		{
			name:            "Ephemeral with size and storageClass declared but not type",
			supportedFields: "properties:\n  storage:\n    properties:\n      size: {}\n      storageClass: {}",
			storage:         typed(v1alpha1.StorageTypeEphemeral, ""),
			want:            []string{ephemeralUnsupported},
		},
		{
			name:            "Ephemeral with an enum without it",
			supportedFields: "properties:\n  storage:\n    properties:\n      type: {enum: [Persistent]}\n      size: {}",
			storage:         typed(v1alpha1.StorageTypeEphemeral, ""),
			want:            []string{ephemeralUnsupported},
		},
		{name: "Ephemeral with an enum with it", supportedFields: ephemeralDeclared, storage: typed(v1alpha1.StorageTypeEphemeral, "")},
		{name: "Ephemeral in the default topology", supportedFields: ephemeralDeclared, storage: typed(v1alpha1.StorageTypeEphemeral, ""), noTopology: true},

		// A type added to the API later is refused until the provider lists it.
		{
			name:            "a type the enum does not list",
			supportedFields: ephemeralDeclared,
			storage:         typed("Tiered", ""),
			want: []string{
				`spec.components[engine].storage.type: Unsupported value: "Tiered": ` +
					"provider valkey does not support Tiered storage for component engine in the standalone topology",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			in := storageInstance(tc.storage)
			if tc.noTopology {
				in.Spec.Topology = nil
			}
			res := Run(t.Context(), &recordingValidator{}, controller.ValidationInput{
				Instance: in,
				Provider: storageProvider(t, tc.supportedFields),
			})

			assert.Equal(t, tc.want, errorStrings(res.Errors))
		})
	}
}

func TestRun_StorageTypeChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		old  *v1alpha1.Instance
		in   *v1alpha1.Instance
		want []string
	}{
		{
			name: "Persistent to Ephemeral",
			old:  storageInstance(sized("10Gi")),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
			want: []string{
				"spec.components[engine].storage.type: Forbidden: " +
					"storage.type cannot change from Persistent to Ephemeral: set it back to Persistent",
			},
		},
		{
			name: "Ephemeral to Persistent",
			old:  storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
			in:   storageInstance(typed(v1alpha1.StorageTypePersistent, "10Gi")),
			want: []string{
				"spec.components[engine].storage.type: Forbidden: " +
					"storage.type cannot change from Ephemeral to Persistent: set it back to Ephemeral",
			},
		},
		{
			name: "a missing type is Persistent",
			old:  storageInstance(sized("10Gi")),
			in:   storageInstance(typed(v1alpha1.StorageTypePersistent, "20Gi")),
		},
		{
			name: "Ephemeral stays Ephemeral",
			old:  storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
		},
		{
			name: "in the write that changes the component's type",
			old:  withComponentType(storageInstance(sized("10Gi")), "valkey"),
			in:   withComponentType(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), "valkey-sentinel"),
		},
		// alpha.2 had no type, so its storage: {} may move to Ephemeral.
		{
			name: "a storage stored without a size",
			old:  storageInstance(&v1alpha1.Storage{}),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
		},
		{
			name: "a storage of type Persistent stored without a size",
			old:  storageInstance(typed(v1alpha1.StorageTypePersistent, "")),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
		},
		{
			name: "a storage added to a component",
			old:  storageInstance(nil),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
		},
		{
			name: "a component added",
			old:  &v1alpha1.Instance{Spec: v1alpha1.InstanceSpec{ProviderRef: common.ObjectRef{Name: "valkey"}}},
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := storageProvider(t, ephemeralDeclared+"\n  type: {}")
			res := Run(t.Context(), &recordingValidator{}, controller.ValidationInput{Instance: tc.in, Old: tc.old, Provider: provider})
			assert.Equal(t, tc.want, errorStrings(res.Errors))

			// Without the stored Instance, as at reconcile, nothing compares.
			res = Run(t.Context(), &recordingValidator{}, controller.ValidationInput{Instance: tc.in, Provider: provider})
			assert.Empty(t, res.Errors)
		})
	}
}

// withRecordedPersistent records, in in's status, that the engine's storage
// is Persistent for componentType, as the reconciler does before the
// provider is called.
func withRecordedPersistent(in *v1alpha1.Instance, componentType string) *v1alpha1.Instance {
	in.Status.Components = []v1alpha1.ComponentStatus{{
		Name: "engine", Type: componentType, Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent},
	}}
	return in
}

// TestRun_StorageTypeChangeRecorded checks that admission compares a write
// with the storage type the stored Instance's status records before its
// spec, so a type that got in while the webhook was down can be set back,
// and that the record keeps the exemption of a write that changes the
// component's type.
func TestRun_StorageTypeChangeRecorded(t *testing.T) {
	t.Parallel()
	const keptEphemeral = "spec.components[engine].storage.type: Forbidden: " +
		"storage.type cannot change from Persistent to Ephemeral: set it back to Persistent"

	tests := []struct {
		name string
		old  *v1alpha1.Instance
		in   *v1alpha1.Instance
		want []string
	}{
		{
			name: "setting back the recorded type after a change got in",
			old:  withRecordedPersistent(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), ""),
			in:   storageInstance(sized("10Gi")),
		},
		{
			name: "keeping a change that got in",
			old:  withRecordedPersistent(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), ""),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
			want: []string{keptEphemeral},
		},
		{
			name: "a change from the recorded type, which the stored spec still has",
			old:  withRecordedPersistent(storageInstance(sized("10Gi")), ""),
			in:   storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")),
			want: []string{keptEphemeral},
		},
		{
			name: "in the write that changes the component's type from the recorded one",
			old:  withRecordedPersistent(withComponentType(storageInstance(sized("10Gi")), "valkey"), "valkey"),
			in:   withComponentType(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), "valkey-sentinel"),
		},
		{
			name: "after a change of the component's type got in",
			old:  withRecordedPersistent(withComponentType(storageInstance(sized("10Gi")), "valkey-sentinel"), "valkey"),
			in:   withComponentType(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), "valkey-sentinel"),
		},
		{
			name: "storage added back to a component that still has a record",
			old:  withRecordedPersistent(withComponentType(storageInstance(nil), "valkey"), "valkey"),
			in:   withComponentType(storageInstance(typed(v1alpha1.StorageTypeEphemeral, "")), "valkey"),
			want: []string{keptEphemeral},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := storageProvider(t, ephemeralDeclared+"\n  type: {}")
			res := Run(t.Context(), &recordingValidator{}, controller.ValidationInput{Instance: tc.in, Old: tc.old, Provider: provider})
			assert.Equal(t, tc.want, errorStrings(res.Errors))
		})
	}
}

// TestRecordedStorageTypes checks the storage types the reconciler holds an
// Instance to: the recorded ones, but for a component without storage now,
// without a record, or that the Instance gives another type than the one
// recorded with it.
func TestRecordedStorageTypes(t *testing.T) {
	t.Parallel()
	in := &v1alpha1.Instance{Spec: v1alpha1.InstanceSpec{Components: map[string]v1alpha1.ComponentSpec{
		"engine":    {Type: "valkey", Storage: typed(v1alpha1.StorageTypeEphemeral, "")},
		"untyped":   {Storage: sized("1Gi")},
		"retyped":   {Type: "valkey-sentinel", Storage: typed(v1alpha1.StorageTypeEphemeral, "")},
		"stateless": {Type: "valkey"},
		"new":       {Type: "valkey", Storage: sized("1Gi")},
	}}}
	recorded := []v1alpha1.ComponentStatus{
		{Name: "engine", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
		{Name: "untyped", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
		{Name: "retyped", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
		{Name: "stateless", Type: "valkey", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
		{Name: "new", Replicas: new(int32(1))},
		{Name: "removed", Storage: &v1alpha1.ComponentStorageStatus{Type: v1alpha1.StorageTypePersistent}},
	}

	got := RecordedStorageTypes(in, recorded)

	want := map[string]v1alpha1.StorageType{
		"engine":  v1alpha1.StorageTypePersistent,
		"untyped": v1alpha1.StorageTypePersistent,
	}
	assert.Equal(t, want, got)
	assert.Empty(t, RecordedStorageTypes(in, nil))
}

func withComponentType(in *v1alpha1.Instance, componentType string) *v1alpha1.Instance {
	engine := in.Spec.Components["engine"]
	engine.Type = componentType
	in.Spec.Components["engine"] = engine
	return in
}

// TestCheckStorageTypes calls the guard as the reconciler can, with the
// types the status records.
func TestCheckStorageTypes(t *testing.T) {
	t.Parallel()
	path := field.NewPath("spec", "components")
	in := &v1alpha1.Instance{Spec: v1alpha1.InstanceSpec{Components: map[string]v1alpha1.ComponentSpec{
		"engine":    {Storage: typed(v1alpha1.StorageTypeEphemeral, "")},
		"replica":   {Storage: sized("1Gi")},
		"sentinel":  {Storage: typed(v1alpha1.StorageTypeEphemeral, "")},
		"stateless": {},
	}}}

	errs := CheckStorageTypes(path, in, map[string]v1alpha1.StorageType{
		"engine":    v1alpha1.StorageTypePersistent,
		"replica":   "",
		"stateless": v1alpha1.StorageTypePersistent,
	})

	want := []string{
		"spec.components[engine].storage.type: Forbidden: " +
			"storage.type cannot change from Persistent to Ephemeral: set it back to Persistent",
	}
	assert.Equal(t, want, errorStrings(errs))
	assert.Empty(t, CheckStorageTypes(path, in, nil))
}

func TestDeclaresStorageType(t *testing.T) {
	t.Parallel()
	declared := func(schema string) *common.ParametersSchema {
		if schema == "" {
			return nil
		}
		s := &common.ParametersSchema{}
		require.NoError(t, yaml.Unmarshal([]byte("openAPIV3Schema:\n  "+strings.ReplaceAll(schema, "\n", "\n  ")), s))
		return s
	}

	tests := []struct {
		name     string
		schema   string
		accepted []v1alpha1.StorageType
	}{
		{name: "nothing declared", accepted: []v1alpha1.StorageType{v1alpha1.StorageTypePersistent}},
		{name: "storage declared whole", schema: "properties:\n  storage: {}", accepted: []v1alpha1.StorageType{v1alpha1.StorageTypePersistent}},
		{
			name:     "type declared without an enum",
			schema:   "properties:\n  storage:\n    properties:\n      type: {}",
			accepted: []v1alpha1.StorageType{v1alpha1.StorageTypePersistent},
		},
		{
			name:     "Ephemeral listed",
			schema:   ephemeralDeclared,
			accepted: []v1alpha1.StorageType{v1alpha1.StorageTypePersistent, v1alpha1.StorageTypeEphemeral},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var accepted []v1alpha1.StorageType
			for _, storageType := range []v1alpha1.StorageType{v1alpha1.StorageTypePersistent, v1alpha1.StorageTypeEphemeral, "Tiered"} {
				if DeclaresStorageType(declared(tc.schema), storageType) {
					accepted = append(accepted, storageType)
				}
			}
			assert.Equal(t, tc.accepted, accepted)
		})
	}
}
