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

package reconciler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// admissionTestProvider rejects an even engine replica count, and a version
// change on update.
type admissionTestProvider struct {
	readyTestProvider

	warnings []string
}

func (p *admissionTestProvider) Validate(in controller.ValidationInput) controller.ValidationResult {
	p.calls++
	var errs field.ErrorList
	if r := in.Instance.Spec.Components["engine"].Replicas; r != nil && *r%2 == 0 {
		replicas := field.NewPath("spec", "components").Key("engine").Child("replicas")
		errs = append(errs, field.Invalid(replicas, *r, "must be odd"))
	}
	if in.Old != nil && in.Old.Spec.Version != in.Instance.Spec.Version {
		errs = append(errs, field.Forbidden(field.NewPath("spec", "version"), "may not change"))
	}
	return controller.ValidationResult{Errors: errs, Warnings: p.warnings}
}

func admissionInstance(mutate func(*oecorev1.Instance)) *oecorev1.Instance {
	in := &oecorev1.Instance{
		TypeMeta:   metav1.TypeMeta{APIVersion: oecorev1.GroupVersion.String(), Kind: "Instance"},
		ObjectMeta: metav1.ObjectMeta{Name: "orders", Namespace: "team-a"},
		Spec: oecorev1.InstanceSpec{
			ProviderRef: common.ObjectRef{Name: "test-provider"},
			Version:     "7.0",
			Components:  map[string]oecorev1.ComponentSpec{"engine": {Replicas: new(int32(3))}},
		},
	}
	if mutate != nil {
		mutate(in)
	}
	return in
}

func withReplicas(n int32) func(*oecorev1.Instance) {
	return func(in *oecorev1.Instance) {
		in.Spec.Components["engine"] = oecorev1.ComponentSpec{Replicas: &n}
	}
}

func admissionRequest(t *testing.T, in, old *oecorev1.Instance) admission.Request {
	t.Helper()
	raw := func(o *oecorev1.Instance) runtime.RawExtension {
		if o == nil {
			return runtime.RawExtension{}
		}
		data, err := json.Marshal(o)
		require.NoError(t, err)
		return runtime.RawExtension{Raw: data}
	}
	op := admissionv1.Create
	if old != nil {
		op = admissionv1.Update
	}
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: op,
		Object:    raw(in),
		OldObject: raw(old),
	}}
}

func newInstanceAdmission(p providerAdapter, objs ...client.Object) *instanceAdmission {
	scheme := newTestScheme()
	_ = corev1.AddToScheme(scheme)
	return &instanceAdmission{
		provider: p,
		client:   fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
		decoder:  admission.NewDecoder(scheme),
	}
}

func testProviderCR() *oecorev1.Provider {
	return &oecorev1.Provider{
		ObjectMeta: metav1.ObjectMeta{Name: "test-provider"},
		Spec: oecorev1.ProviderSpec{
			Components: map[string]oecorev1.Component{"engine": {Type: "db"}},
			Versions:   []oecorev1.VersionBundle{{Name: "7.0"}, {Name: "8.0"}},
			Lifecycle:  &oecorev1.ProviderLifecycle{Stop: &oecorev1.ProviderLifecycleStop{}},
		},
	}
}

func withStopped(in *oecorev1.Instance) {
	in.Spec.Lifecycle = &oecorev1.InstanceLifecycleSpec{RunPolicy: oecorev1.InstanceLifecycleRunPolicyStopped}
}

func causeFields(resp admission.Response) []string {
	if resp.Result == nil || resp.Result.Details == nil {
		return nil
	}
	fields := make([]string, 0, len(resp.Result.Details.Causes))
	for _, c := range resp.Result.Details.Causes {
		fields = append(fields, c.Field)
	}
	return fields
}

func TestInstanceAdmission(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		in          *oecorev1.Instance
		old         *oecorev1.Instance
		noProvider  bool
		wantAllowed bool
		wantCauses  []string
		wantCalls   int
	}{
		{
			name:        "valid create",
			in:          admissionInstance(nil),
			wantAllowed: true,
			wantCalls:   1,
		},
		{
			name:       "create cannot be stopped",
			in:         admissionInstance(withStopped),
			wantCauses: []string{"spec.lifecycle.runPolicy"},
		},
		{
			name:       "provider rule",
			in:         admissionInstance(withReplicas(2)),
			wantCauses: []string{"spec.components[engine].replicas"},
			wantCalls:  1,
		},
		{
			name:       "catalog error, before Validate",
			in:         admissionInstance(func(in *oecorev1.Instance) { in.Spec.Version = "9.0" }),
			wantCauses: []string{"spec.version"},
		},
		{
			name:        "another provider's Instance",
			in:          admissionInstance(func(in *oecorev1.Instance) { in.Spec.ProviderRef.Name = "other" }),
			wantAllowed: true,
		},
		{
			name: "Instance being deleted",
			in: admissionInstance(func(in *oecorev1.Instance) {
				now := metav1.Now()
				in.DeletionTimestamp = &now
				in.Finalizers = []string{instanceFinalizer.name()}
				in.Spec.Version = "9.0"
			}),
			wantAllowed: true,
		},
		{
			name:        "missing Provider",
			in:          admissionInstance(withReplicas(2)),
			noProvider:  true,
			wantAllowed: true,
		},
		{
			name:        "update keeps an error the stored Instance had",
			in:          admissionInstance(withReplicas(4)),
			old:         admissionInstance(withReplicas(2)),
			wantAllowed: true,
			wantCalls:   2,
		},
		{
			name:       "update introduces an error",
			in:         admissionInstance(withReplicas(2)),
			old:        admissionInstance(nil),
			wantCauses: []string{"spec.components[engine].replicas"},
			wantCalls:  2,
		},
		{
			name:       "update sees the previous Instance",
			in:         admissionInstance(func(in *oecorev1.Instance) { in.Spec.Version = "8.0" }),
			old:        admissionInstance(nil),
			wantCauses: []string{"spec.version"},
			wantCalls:  2,
		},
		{
			name:        "update stops alone",
			in:          admissionInstance(withStopped),
			old:         admissionInstance(nil),
			wantAllowed: true,
			wantCalls:   1,
		},
		{
			name:       "update changes a stopped Instance",
			in:         admissionInstance(func(in *oecorev1.Instance) { withStopped(in); withReplicas(5)(in) }),
			old:        admissionInstance(withStopped),
			wantCauses: []string{"spec.components"},
			wantCalls:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &admissionTestProvider{}
			var objs []client.Object
			if !tc.noProvider {
				objs = append(objs, testProviderCR())
			}
			a := newInstanceAdmission(p, objs...)

			resp := a.Handle(t.Context(), admissionRequest(t, tc.in, tc.old))

			assert.Equal(t, tc.wantAllowed, resp.Allowed)
			assert.Equal(t, tc.wantCalls, p.calls)
			if tc.wantAllowed {
				return
			}
			require.NotNil(t, resp.Result)
			assert.Equal(t, int32(http.StatusUnprocessableEntity), resp.Result.Code)
			assert.Equal(t, metav1.StatusReasonInvalid, resp.Result.Reason)
			assert.Equal(t, tc.wantCauses, causeFields(resp))
		})
	}
}

// TestInstanceAdmissionStorage checks the storage rules provider-runtime
// adds to the CRD's at admission: an Instance stored before storage.size
// was required stays editable while its storage is unchanged, and a change
// of storage type is refused.
func TestInstanceAdmissionStorage(t *testing.T) {
	t.Parallel()
	withStorage := func(storage *oecorev1.Storage, replicas int32) func(*oecorev1.Instance) {
		return func(in *oecorev1.Instance) {
			in.Spec.Components["engine"] = oecorev1.ComponentSpec{Replicas: &replicas, Storage: storage}
		}
	}
	unsized := &oecorev1.Storage{}
	sized := &oecorev1.Storage{Size: resource.MustParse("10Gi")}
	recordedPersistent := func(in *oecorev1.Instance) {
		in.Status.Components = []oecorev1.ComponentStatus{{
			Name: "engine", Storage: &oecorev1.ComponentStorageStatus{Type: oecorev1.StorageTypePersistent},
		}}
	}
	ephemeral := &oecorev1.Storage{Type: oecorev1.StorageTypeEphemeral}

	tests := []struct {
		name        string
		in          *oecorev1.Instance
		old         *oecorev1.Instance
		wantAllowed bool
		wantCauses  []string
	}{
		{
			name:       "create without a size",
			in:         admissionInstance(withStorage(unsized, 3)),
			wantCauses: []string{"spec.components[engine].storage.size"},
		},
		{
			name:        "update of an Instance stored without a size",
			in:          admissionInstance(withStorage(unsized, 5)),
			old:         admissionInstance(withStorage(unsized, 3)),
			wantAllowed: true,
		},
		{
			name:       "update that drops the size",
			in:         admissionInstance(withStorage(unsized, 3)),
			old:        admissionInstance(withStorage(sized, 3)),
			wantCauses: []string{"spec.components[engine].storage.size"},
		},
		{
			name:        "update that sets the size",
			in:          admissionInstance(withStorage(sized, 3)),
			old:         admissionInstance(withStorage(unsized, 3)),
			wantAllowed: true,
		},
		{
			name:       "update from Persistent to Ephemeral",
			in:         admissionInstance(withStorage(ephemeral, 3)),
			old:        admissionInstance(withStorage(sized, 3)),
			wantCauses: []string{"spec.components[engine].storage.type"},
		},
		{
			name:       "update from Ephemeral to Persistent",
			in:         admissionInstance(withStorage(sized, 3)),
			old:        admissionInstance(withStorage(ephemeral, 3)),
			wantCauses: []string{"spec.components[engine].storage.type"},
		},
		{
			name:        "update from a storage stored without a size to Ephemeral",
			in:          admissionInstance(withStorage(ephemeral, 3)),
			old:         admissionInstance(withStorage(unsized, 3)),
			wantAllowed: true,
		},
		{
			name:        "setting back the recorded type after a change got in while the webhook was down",
			in:          admissionInstance(withStorage(sized, 3)),
			old:         admissionInstance(all(withStorage(ephemeral, 3), recordedPersistent)),
			wantAllowed: true,
		},
		{
			name:       "an update that keeps a change that got in while the webhook was down",
			in:         admissionInstance(withStorage(ephemeral, 5)),
			old:        admissionInstance(all(withStorage(ephemeral, 3), recordedPersistent)),
			wantCauses: []string{"spec.components[engine].storage.type"},
		},
	}
	provider := testProviderCR()
	provider.Spec.DefaultTopology = "standalone"
	provider.Spec.Topologies = map[string]oecorev1.Topology{"standalone": {Components: map[string]oecorev1.TopologyComponent{
		"engine": {SupportedFields: &common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
			Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"replicas": {},
				"storage": {Properties: map[string]apiextensionsv1.JSONSchemaProps{
					"size": {},
					"type": {Enum: []apiextensionsv1.JSON{{Raw: []byte(`"Persistent"`)}, {Raw: []byte(`"Ephemeral"`)}}},
				}},
			},
		}}},
	}}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newInstanceAdmission(&admissionTestProvider{}, provider.DeepCopy())

			resp := a.Handle(t.Context(), admissionRequest(t, tc.in, tc.old))

			assert.Equal(t, tc.wantAllowed, resp.Allowed)
			assert.Equal(t, tc.wantCauses, causeFields(resp))
		})
	}
}

// TestInstanceAdmissionRatchetsUndeclaredEphemeral checks that an
// Instance stored with Ephemeral storage stays editable when its provider
// no longer declares it, while the change away from it is still refused.
func TestInstanceAdmissionRatchetsUndeclaredEphemeral(t *testing.T) {
	t.Parallel()
	ephemeral := func(replicas int32) func(*oecorev1.Instance) {
		return func(in *oecorev1.Instance) {
			in.Spec.Components["engine"] = oecorev1.ComponentSpec{
				Replicas: &replicas, Storage: &oecorev1.Storage{Type: oecorev1.StorageTypeEphemeral},
			}
		}
	}
	sized := func(in *oecorev1.Instance) {
		in.Spec.Components["engine"] = oecorev1.ComponentSpec{
			Replicas: new(int32(3)), Storage: &oecorev1.Storage{Size: resource.MustParse("10Gi")},
		}
	}
	a := newInstanceAdmission(&admissionTestProvider{}, testProviderCR())

	resp := a.Handle(t.Context(), admissionRequest(t, admissionInstance(ephemeral(5)), admissionInstance(ephemeral(3))))
	assert.True(t, resp.Allowed)

	resp = a.Handle(t.Context(), admissionRequest(t, admissionInstance(ephemeral(3)), nil))
	assert.False(t, resp.Allowed)
	assert.Equal(t, []string{"spec.components[engine].storage.type"}, causeFields(resp))

	// The stored Instance's error is on storage.type too, but not the same
	// kind of error, so the ratchet keeps the refused change.
	resp = a.Handle(t.Context(), admissionRequest(t, admissionInstance(sized), admissionInstance(ephemeral(3))))
	assert.False(t, resp.Allowed)
	require.NotNil(t, resp.Result)
	assert.Contains(t, resp.Result.Message, "storage.type cannot change from Ephemeral to Persistent")
}

// TestInstanceAdmissionTopology checks that the webhook refuses an update that
// changes the topology an Instance runs, its status.topology.type or, before
// one is recorded, its own type or the Provider's defaultTopology, the same
// way under dry run.
func TestInstanceAdmissionTopology(t *testing.T) {
	t.Parallel()

	provider := testProviderCR()
	topology := oecorev1.Topology{Components: map[string]oecorev1.TopologyComponent{"engine": {}}}
	provider.Spec.Topologies = map[string]oecorev1.Topology{"replicaSet": topology, "sharded": topology}
	provider.Spec.DefaultTopology = "replicaSet"
	// instance returns an Instance whose spec sets specType and whose status
	// records recorded; empty means unset.
	instance := func(specType, recorded string) *oecorev1.Instance {
		return admissionInstance(func(in *oecorev1.Instance) {
			if specType != "" {
				in.Spec.Topology = &oecorev1.TopologySpec{Type: specType}
			}
			if recorded != "" {
				in.Status.Topology = &oecorev1.TopologyStatus{Type: recorded}
			}
		})
	}

	tests := []struct {
		name        string
		in, old     *oecorev1.Instance
		wantAllowed bool
	}{
		{
			name: "a change of the recorded topology",
			in:   instance("replicaSet", "sharded"),
			old:  instance("sharded", "sharded"),
		},
		{
			name:        "removing the type, which keeps the recorded topology",
			in:          instance("", "sharded"),
			old:         instance("sharded", "sharded"),
			wantAllowed: true,
		},
		{
			name:        "setting back a type that got in while the webhook was down",
			in:          instance("sharded", "sharded"),
			old:         instance("replicaSet", "sharded"),
			wantAllowed: true,
		},
		{
			name:        "first set to the default",
			in:          instance("replicaSet", ""),
			old:         instance("", ""),
			wantAllowed: true,
		},
		{
			name: "first set to another topology than the default",
			in:   instance("sharded", ""),
			old:  instance("", ""),
		},
		{
			name: "never reconciled: an update that keeps a type other than the default",
			in: admissionInstance(func(in *oecorev1.Instance) {
				in.Spec.Topology = &oecorev1.TopologySpec{Type: "sharded"}
				withReplicas(5)(in)
			}),
			old:         instance("sharded", ""),
			wantAllowed: true,
		},
		{
			name: "never reconciled: removing a type other than the default",
			in:   instance("", ""),
			old:  instance("sharded", ""),
		},
	}

	for _, tc := range tests {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, dry run %t", tc.name, dryRun), func(t *testing.T) {
				t.Parallel()
				p := &admissionTestProvider{}
				a := newInstanceAdmission(p, provider.DeepCopy())
				req := admissionRequest(t, tc.in, tc.old)
				req.DryRun = &dryRun

				resp := a.Handle(t.Context(), req)

				assert.Equal(t, tc.wantAllowed, resp.Allowed, "%v", resp.Result)
				if !tc.wantAllowed {
					assert.Equal(t, []string{"spec.topology.type"}, causeFields(resp))
				}
			})
		}
	}
}

func TestInstanceAdmissionWarnings(t *testing.T) {
	t.Parallel()
	p := &admissionTestProvider{warnings: []string{"spec.components[engine].version: version 6.0 is deprecated"}}
	a := newInstanceAdmission(p, testProviderCR())

	resp := a.Handle(t.Context(), admissionRequest(t, admissionInstance(nil), nil))
	assert.True(t, resp.Allowed)
	assert.Equal(t, p.warnings, resp.Warnings)

	resp = a.Handle(t.Context(), admissionRequest(t, admissionInstance(withReplicas(2)), nil))
	assert.False(t, resp.Allowed)
	assert.Equal(t, p.warnings, resp.Warnings, "a denial carries the warnings too")
}

func TestInstanceAdmissionWarnsOnRemovedResourcesOrSchedulingPolicy(t *testing.T) {
	t.Parallel()
	limits := &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}}
	policy := &common.SchedulingPolicy{NodeSelector: map[string]string{"disk": "ssd"}}
	components := func(specs map[string]oecorev1.ComponentSpec) func(*oecorev1.Instance) {
		return func(in *oecorev1.Instance) { in.Spec.Components = specs }
	}
	set := oecorev1.ComponentSpec{Replicas: new(int32(3)), Resources: limits, SchedulingPolicy: policy}
	bare := oecorev1.ComponentSpec{Replicas: new(int32(3))}
	empty := oecorev1.ComponentSpec{
		Replicas: new(int32(3)), Resources: &corev1.ResourceRequirements{}, SchedulingPolicy: &common.SchedulingPolicy{},
	}

	tests := []struct {
		name         string
		old          *oecorev1.Instance
		in           *oecorev1.Instance
		wantWarnings []string
	}{
		{
			name: "create",
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": bare})),
		},
		{
			name: "both removed",
			old:  admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": set, "proxy": set})),
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": bare, "proxy": set})),
			wantWarnings: []string{
				"spec.components[engine].resources was removed, so the component runs with no requests or limits",
				"spec.components[engine].schedulingPolicy was removed, so the provider's default placement applies",
			},
		},
		{
			name: "components in name order",
			old:  admissionInstance(components(map[string]oecorev1.ComponentSpec{"proxy": {Resources: limits}, "engine": {SchedulingPolicy: policy}})),
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"proxy": {}, "engine": {}})),
			wantWarnings: []string{
				"spec.components[engine].schedulingPolicy was removed, so the provider's default placement applies",
				"spec.components[proxy].resources was removed, so the component runs with no requests or limits",
			},
		},
		{
			name: "set to empty, which means none",
			old:  admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": set})),
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": empty})),
		},
		{
			name: "changed",
			old:  admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": bare})),
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": set})),
		},
		{
			name: "the whole component removed",
			old:  admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": bare, "proxy": set})),
			in:   admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": bare})),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newInstanceAdmission(&admissionTestProvider{}, testProviderCR())

			resp := a.Handle(t.Context(), admissionRequest(t, tc.in, tc.old))
			require.True(t, resp.Allowed, "%v", resp.Result)
			assert.Equal(t, tc.wantWarnings, resp.Warnings)
		})
	}

	t.Run("a denial carries the warning too", func(t *testing.T) {
		t.Parallel()
		a := newInstanceAdmission(&admissionTestProvider{}, testProviderCR())
		old := admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": set}))
		in := admissionInstance(components(map[string]oecorev1.ComponentSpec{"engine": {Replicas: new(int32(2))}}))

		resp := a.Handle(t.Context(), admissionRequest(t, in, old))
		assert.False(t, resp.Allowed)
		assert.Len(t, resp.Warnings, 2)
	})
}

// admissionBackupProvider is admissionTestProvider with backups.
type admissionBackupProvider struct {
	admissionTestProvider
}

func (p *admissionBackupProvider) SyncBackup(*controller.Context, *backupv1.Backup) (controller.BackupExecutionStatus, error) {
	return controller.BackupExecutionStatus{}, nil
}

func (p *admissionBackupProvider) SyncRestore(*controller.Context, *backupv1.Restore) (controller.RestoreExecutionStatus, error) {
	return controller.RestoreExecutionStatus{}, nil
}

func (p *admissionBackupProvider) CleanupBackup(*controller.Context, *backupv1.Backup) (bool, error) {
	return true, nil
}

func (p *admissionBackupProvider) CleanupRestore(*controller.Context, *backupv1.Restore) (bool, error) {
	return true, nil
}

func TestInstanceAdmissionBackupClass(t *testing.T) {
	t.Parallel()
	limited := func() *backupv1.BackupClass {
		bc := compatibleBackupClass()
		bc.Spec.ProviderManaged.Limits = &backupv1.BackupClassLimits{MaxStorages: new(int32(1))}
		return bc
	}
	ours := func(c common.Compatibility, reason string) *backupv1.BackupClass {
		return judged(testBackupClass(backupv1.BackupExecutionModeProviderManaged, "test-provider"), "test-provider", c, reason)
	}
	otherProvider := func() *backupv1.BackupClass {
		return judged(testBackupClass(backupv1.BackupExecutionModeProviderManaged, "other"), "other", common.CompatibilityCompatible, "")
	}
	stale := func() *backupv1.BackupClass {
		bc := compatibleBackupClass()
		bc.Generation = 2
		return bc
	}
	storages := func() []client.Object {
		return []client.Object{
			testBackupStorage("s3-a", "keys", metav1.ConditionTrue), testBackupStorage("s3-b", "keys", metav1.ConditionTrue), testSecret("keys"),
		}
	}

	tests := []struct {
		name         string
		in           *oecorev1.Instance
		old          *oecorev1.Instance
		class        *backupv1.BackupClass
		wantAllowed  bool
		wantCauses   []string
		wantWarnings []string
	}{
		{
			name:        "compatible class",
			in:          admissionInstance(withBackup(true, "s3-a")),
			class:       limited(),
			wantAllowed: true,
		},
		{
			// Only the published verdict decides: a mode this runtime does
			// not know is no reason to reject.
			name:        "compatible class of an execution mode the runtime does not know",
			in:          admissionInstance(withBackup(true, "s3-a")),
			class:       judged(testBackupClass(otherMode), "test-provider", common.CompatibilityCompatible, ""),
			wantAllowed: true,
		},
		{
			name:        "pending class",
			in:          admissionInstance(withBackup(true, "s3-a")),
			class:       ours(common.CompatibilityPending, backupv1.ReasonClassNotAccepted),
			wantAllowed: true,
			wantWarnings: []string{
				"backup class pbm is pending for provider test-provider, which holds the instance until it is compatible: ClassNotAccepted",
			},
		},
		{
			name:        "class not judged yet",
			in:          admissionInstance(withBackup(true, "s3-a")),
			class:       testBackupClass(backupv1.BackupExecutionModeProviderManaged, "test-provider"),
			wantAllowed: true,
			wantWarnings: []string{
				"backup class pbm is pending for provider test-provider, which holds the instance until it is compatible: " +
					`VerdictPending: BackupClass "pbm" has not been judged for Provider "test-provider" at generation 1 yet`,
			},
		},
		{
			name:        "verdict for an older generation",
			in:          admissionInstance(withBackup(true, "s3-a")),
			class:       stale(),
			wantAllowed: true,
			wantWarnings: []string{
				"backup class pbm is pending for provider test-provider, which holds the instance until it is compatible: " +
					`VerdictPending: the verdict on BackupClass "pbm" for Provider "test-provider" predates generation 2 of the class`,
			},
		},
		{
			name:       "incompatible class",
			in:         admissionInstance(withBackup(true, "s3-a")),
			class:      ours(common.CompatibilityIncompatible, backupv1.ReasonSpecDrift),
			wantCauses: []string{"spec.backup.classRef.name"},
		},
		{
			name:       "class of another provider",
			in:         admissionInstance(withBackup(true, "s3-a")),
			class:      otherProvider(),
			wantCauses: []string{"spec.backup.classRef.name"},
		},
		{
			name:       "more storages than the class allows",
			in:         admissionInstance(withBackup(true, "s3-a", "s3-b")),
			class:      limited(),
			wantCauses: []string{"spec.backup.storages"},
		},
		{
			name: "schedule parameters do not match the class schema",
			in: admissionInstance(func(in *oecorev1.Instance) {
				withBackup(true, "s3-a")(in)
				in.Spec.Backup.Storages[0].Schedules = []oecorev1.InstanceBackupSchedule{{
					Name: "nightly", Enabled: true, Cron: "0 0 * * *",
					Parameters: &runtime.RawExtension{Raw: []byte(`{"type":"invalid"}`)},
				}}
			}),
			class: func() *backupv1.BackupClass {
				bc := compatibleBackupClass()
				bc.Spec.ParametersSchema.OpenAPIV3Schema = &apiextensionsv1.JSONSchemaProps{
					Type:     "object",
					Required: []string{"type"},
					Properties: map[string]apiextensionsv1.JSONSchemaProps{
						"type": {
							Type: "string",
							Enum: []apiextensionsv1.JSON{{Raw: []byte(`"full"`)}},
						},
					},
				}
				return bc
			}(),
			wantCauses: []string{"spec.backup.storages[0].schedules[0].parameters"},
		},
		{
			name:         "missing class",
			in:           admissionInstance(withBackup(true, "s3-a")),
			wantAllowed:  true,
			wantWarnings: []string{"backup class pbm not found"},
		},
		{
			name:        "backups off",
			in:          admissionInstance(withBackup(false, "s3-a")),
			class:       otherProvider(),
			wantAllowed: true,
		},
		{
			name:        "update keeps an incompatibility the stored Instance had",
			in:          admissionInstance(func(in *oecorev1.Instance) { withBackup(true, "s3-a")(in); withReplicas(5)(in) }),
			old:         admissionInstance(withBackup(true, "s3-a")),
			class:       otherProvider(),
			wantAllowed: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := append(storages(), testProviderCR())
			if tc.class != nil {
				objs = append(objs, tc.class)
			}
			a := newInstanceAdmission(&admissionBackupProvider{}, objs...)

			resp := a.Handle(t.Context(), admissionRequest(t, tc.in, tc.old))

			assert.Equal(t, tc.wantAllowed, resp.Allowed)
			assert.Equal(t, tc.wantCauses, causeFields(resp))
			assert.Equal(t, tc.wantWarnings, resp.Warnings)
		})
	}
}

func TestInstanceAdmissionIncompatibleClassMessage(t *testing.T) {
	t.Parallel()
	bc := testBackupClass(backupv1.BackupExecutionModeProviderManaged, "test-provider")
	bc.Status.Providers = []common.ProviderVerdict{{
		Name: "test-provider", Compatibility: common.CompatibilityIncompatible, ClassGeneration: 1,
		Reason: backupv1.ReasonSpecDrift, Message: "spec.backupImport differs",
	}}
	a := newInstanceAdmission(&admissionBackupProvider{}, testProviderCR(), bc)

	resp := a.Handle(t.Context(), admissionRequest(t, admissionInstance(withBackup(true)), nil))

	assert.False(t, resp.Allowed)
	require.NotNil(t, resp.Result)
	require.NotNil(t, resp.Result.Details)
	require.Len(t, resp.Result.Details.Causes, 1)
	assert.Equal(t,
		`Invalid value: "pbm": is incompatible with provider test-provider: SpecDrift: spec.backupImport differs`,
		resp.Result.Details.Causes[0].Message,
	)
}

// admissionReferenceProvider is admissionTestProvider with ValidateReferences.
type admissionReferenceProvider struct {
	admissionTestProvider

	referenceErrs field.ErrorList
	referencesErr error
}

func (p *admissionReferenceProvider) ValidateReferences(*controller.Context) (field.ErrorList, error) {
	return p.referenceErrs, p.referencesErr
}

func TestInstanceAdmissionReferenceWarnings(t *testing.T) {
	t.Parallel()
	userSecret := field.NewPath("spec", "userSecretRef", "name")
	withUserSecret := func(in *oecorev1.Instance) { in.Spec.UserSecretRef = &common.SecretRef{Name: "orders-users"} }

	tests := []struct {
		name         string
		provider     *admissionReferenceProvider
		objs         []client.Object
		wantWarnings []string
	}{
		{
			name:         "missing user Secret",
			provider:     &admissionReferenceProvider{},
			wantWarnings: []string{"secret orders-users named by spec.userSecretRef not found in team-a"},
		},
		{
			name: "contents the provider rejects",
			provider: &admissionReferenceProvider{referenceErrs: field.ErrorList{
				field.Invalid(userSecret, "orders-users", `missing "MONGODB_BACKUP_USER"`),
			}},
			objs:         []client.Object{testSecret("orders-users")},
			wantWarnings: []string{`spec.userSecretRef.name: Invalid value: "orders-users": missing "MONGODB_BACKUP_USER"`},
		},
		{
			name:     "a check that could not run",
			provider: &admissionReferenceProvider{referencesErr: errors.New("connection refused")},
			objs:     []client.Object{testSecret("orders-users")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newInstanceAdmission(tc.provider, append(tc.objs, testProviderCR())...)

			resp := a.Handle(t.Context(), admissionRequest(t, admissionInstance(withUserSecret), nil))

			assert.True(t, resp.Allowed, "admission never rejects on the contents of another object")
			assert.Equal(t, tc.wantWarnings, resp.Warnings)
		})
	}
}

func TestCheckAdmissionCert(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.ErrorContains(t, checkAdmissionCert(dir), "serving certificate is missing")

	for _, name := range []string{"tls.crt", "tls.key"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600))
	}
	require.NoError(t, checkAdmissionCert(dir))
}

// webhookTestProvider has a name of its own, as controller names are unique
// per process.
type webhookTestProvider struct {
	readinessTestProvider
}

func (p *webhookTestProvider) Name() string { return "webhook-test" }

func TestWithAdmissionRegistersTheWebhook(t *testing.T) {
	dir := t.TempDir()
	kc := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kc, []byte(unreachableKubeconfig), 0o600))
	t.Setenv("KUBECONFIG", kc)
	certDir := filepath.Join(dir, "certs")
	require.NoError(t, os.Mkdir(certDir, 0o700))
	withCertDir := func(o *reconcilerOptions) { o.admissionCertDir = certDir }

	_, err := New(t.Context(), &webhookTestProvider{}, WithMetrics("0"), withCertDir)
	require.ErrorContains(t, err, "serving certificate is missing")

	for _, name := range []string{"tls.crt", "tls.key"} {
		require.NoError(t, os.WriteFile(filepath.Join(certDir, name), []byte("x"), 0o600))
	}
	r, err := New(t.Context(), &webhookTestProvider{}, WithMetrics("0"), withCertDir)
	require.NoError(t, err)

	mux := r.GetManager().GetWebhookServer().WebhookMux()
	_, pattern := mux.Handler(httptest.NewRequestWithContext(t.Context(), http.MethodPost, AdmissionPath, nil))
	assert.Equal(t, AdmissionPath, pattern)
}
