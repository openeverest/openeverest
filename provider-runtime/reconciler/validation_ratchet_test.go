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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func TestReconcile_ValidationRatchet(t *testing.T) {
	t.Parallel()
	memory := field.NewPath("spec", "components").Key("proxy").Child("resources", "limits", "memory")
	newRule := field.ErrorList{field.Invalid(memory, "512Mi", "must be at least 1G")}
	const errMessage = `spec.components[proxy].resources.limits.memory: Invalid value: "512Mi": must be at least 1G`
	// The stored Instance is at generation 2.
	condition := func(condType string, status metav1.ConditionStatus, reason string, generation int64) metav1.Condition {
		return metav1.Condition{
			Type: condType, Status: status, Reason: reason, ObservedGeneration: generation,
			LastTransitionTime: metav1.Now(),
		}
	}
	synced := func(generation int64) metav1.Condition {
		return condition(oecorev1.ConditionSynced, metav1.ConditionTrue, oecorev1.ReasonSynced, generation)
	}
	outdated := func(generation int64) metav1.Condition {
		return condition(oecorev1.ConditionSpecOutdated, metav1.ConditionTrue, oecorev1.ReasonNoLongerValid, generation)
	}

	tests := []struct {
		name         string
		stored       []metav1.Condition
		validateErrs field.ErrorList
		// wantSynced is whether the provider's Sync runs.
		wantSynced bool
		wantReady  string
		// wantOutdated is the SpecOutdated reason, empty when it is absent.
		wantOutdated string
	}{
		{
			name:         "a generation never synced is rejected",
			validateErrs: newRule,
			wantReady:    oecorev1.ReasonValidationFailed,
		},
		{
			name:         "a generation synced before is still applied",
			stored:       []metav1.Condition{synced(2)},
			validateErrs: newRule,
			wantSynced:   true,
			wantReady:    oecorev1.ReasonReady,
			wantOutdated: oecorev1.ReasonNoLongerValid,
		},
		{
			name:         "a new generation is rejected, and the notice gives way to the stall",
			stored:       []metav1.Condition{synced(1), outdated(1)},
			validateErrs: newRule,
			wantReady:    oecorev1.ReasonValidationFailed,
		},
		{
			name: "a generation applied in spite of the rules stays applied while Sync fails",
			stored: []metav1.Condition{
				condition(oecorev1.ConditionSynced, metav1.ConditionFalse, oecorev1.ReasonReconcileError, 2),
				outdated(2),
			},
			validateErrs: newRule,
			wantSynced:   true,
			wantReady:    oecorev1.ReasonReady,
			wantOutdated: oecorev1.ReasonNoLongerValid,
		},
		{
			// Synced False does not prove the generation passed validation:
			// it also records failures before the provider is called.
			name:         "a generation whose Sync failed is not known to be accepted",
			stored:       []metav1.Condition{condition(oecorev1.ConditionSynced, metav1.ConditionFalse, oecorev1.ReasonReconcileError, 2)},
			validateErrs: newRule,
			wantReady:    oecorev1.ReasonValidationFailed,
		},
		{
			name:         "the notice clears once the spec passes",
			stored:       []metav1.Condition{synced(2), outdated(2)},
			wantSynced:   true,
			wantReady:    oecorev1.ReasonReady,
			wantOutdated: oecorev1.ReasonPassesValidation,
		},
		{
			name:       "a spec that passes gets no notice",
			stored:     []metav1.Condition{synced(2)},
			wantSynced: true,
			wantReady:  oecorev1.ReasonReady,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := &readyTestProvider{status: controller.Ready(), validateErrs: tc.validateErrs}
			in := readyTestInstance(func(in *oecorev1.Instance) { in.Status.Conditions = tc.stored })
			r := newReadyTestReconciler(p, readyTestProviderObject(), in)

			got, err := reconcileAndGet(t, r)
			require.NoError(t, err)
			ready := metav1.ConditionFalse
			if tc.wantReady == oecorev1.ReasonReady {
				ready = metav1.ConditionTrue
			}
			requireReady(t, got, ready, tc.wantReady)
			if tc.wantSynced {
				assert.Equal(t, 1, p.syncs)
			} else {
				assert.Zero(t, p.syncs)
			}

			c := meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionSpecOutdated)
			if tc.wantOutdated == "" {
				assert.Nil(t, c, "SpecOutdated must be absent")
				return
			}
			require.NotNil(t, c, "SpecOutdated missing")
			assert.Equal(t, tc.wantOutdated, c.Reason)
			assert.Equal(t, got.Generation, c.ObservedGeneration)
			if tc.wantOutdated == oecorev1.ReasonNoLongerValid {
				assert.Equal(t, metav1.ConditionTrue, c.Status)
				assert.Contains(t, c.Message, errMessage)
				assert.Equal(t, metav1.ConditionFalse, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionStalled).Status)
			} else {
				assert.Equal(t, metav1.ConditionFalse, c.Status)
			}
		})
	}
}

// TestReconcile_ProviderUpgradeAddsARule follows an Instance through a
// provider release that adds a rule it breaks, and the next change to it.
//
//nolint:tparallel,paralleltest // the subtests continue one story, in order
func TestReconcile_ProviderUpgradeAddsARule(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	st := newStatusTest(t, p, readyTestProviderObject(), readyTestInstance(nil))
	got, _ := st.pass()
	requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)

	replicas := field.NewPath("spec", "components").Key("engine").Child("replicas")
	p.validateErrs = field.ErrorList{field.Invalid(replicas, 2, "must be odd")}

	t.Run("the stored generation keeps being applied", func(t *testing.T) {
		got, res := st.pass()
		requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)
		requireCondition(t, got, oecorev1.ConditionSpecOutdated, metav1.ConditionTrue, oecorev1.ReasonNoLongerValid)
		assert.Equal(t, 2, p.syncs)
		assert.Zero(t, res.RequeueAfter)
	})

	t.Run("a change that keeps the error is not applied", func(t *testing.T) {
		st.editSpec()
		got, _ := st.pass()
		requireStatus(t, got, wantStatus{
			phase: testProvisioned, available: metav1.ConditionTrue,
			ready: metav1.ConditionFalse, reason: oecorev1.ReasonValidationFailed,
			message: "spec.components[engine].replicas: Invalid value: 2: must be odd",
			stalled: true, attention: true,
		})
		assert.Nil(t, meta.FindStatusCondition(got.Status.Conditions, oecorev1.ConditionSpecOutdated))
		assert.Equal(t, 2, p.syncs)
	})

	t.Run("the fix is applied", func(t *testing.T) {
		p.validateErrs = nil
		st.editSpec()
		got, _ := st.pass()
		requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)
		assert.Equal(t, 3, p.syncs)
	})
}

// TestReconcile_StoredWithoutStorageSize follows an Instance stored before
// storage.size was required. The generation the provider synced keeps being
// applied, with a SpecOutdated notice, and a change to it needs the size.
func TestReconcile_StoredWithoutStorageSize(t *testing.T) {
	t.Parallel()
	p := &readyTestProvider{status: controller.Ready()}
	provider := readyTestProviderObject()
	provider.Spec.Components = map[string]oecorev1.Component{"engine": {Type: "db"}}
	in := readyTestInstance(func(in *oecorev1.Instance) {
		in.Spec.Components = map[string]oecorev1.ComponentSpec{"engine": {Storage: &oecorev1.Storage{}}}
		in.Status.Conditions = []metav1.Condition{{
			Type: oecorev1.ConditionSynced, Status: metav1.ConditionTrue, Reason: oecorev1.ReasonSynced,
			ObservedGeneration: in.Generation, LastTransitionTime: metav1.Now(),
		}}
	})
	st := newStatusTest(t, p, provider, in)

	got, _ := st.pass()
	requireReady(t, got, metav1.ConditionTrue, oecorev1.ReasonReady)
	c := requireCondition(t, got, oecorev1.ConditionSpecOutdated, metav1.ConditionTrue, oecorev1.ReasonNoLongerValid)
	assert.Contains(t, c.Message, `spec.components[engine].storage.size: Invalid value: "0": must be greater than 0`)
	assert.Equal(t, 1, p.syncs)

	st.editSpec()
	got, _ = st.pass()
	requireReady(t, got, metav1.ConditionFalse, oecorev1.ReasonValidationFailed)
	assert.Equal(t, 1, p.syncs)
}
