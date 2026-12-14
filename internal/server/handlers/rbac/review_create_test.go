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

package rbac

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// newCreateModePresets returns the presets of the create mode tests: the
// instance preset small in prod/team-b, and the cluster preset standard.
func newCreateModePresets() *fakePresets {
	spec := corev1alpha1.InstanceSpec{Version: "8.0"}
	return &fakePresets{
		instancePresets: []corev1alpha1.InstancePreset{
			{ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "small"}, Spec: corev1alpha1.InstancePresetSpec{InstanceSpec: spec}},
		},
		clusterPresets: []corev1alpha1.ClusterInstancePreset{
			{ObjectMeta: metav1.ObjectMeta{Name: "standard"}, Spec: corev1alpha1.ClusterInstancePresetSpec{InstanceSpec: spec}},
		},
	}
}

func TestReview_CreateMode(t *testing.T) {
	t.Parallel()

	presetOnly := []string{
		"p, alice, instances, create-from-preset, prod/*/*",
		"p, alice, instance-presets, read, prod/*/*",
	}
	tests := []struct {
		name    string
		policy  []string
		params  map[string]string
		presets func(*fakePresets)
		want    *api.SelfAccessReviewCreate
	}{
		{
			name:   "full, any name",
			policy: []string{"p, alice, instances, create, prod/dev/*"},
			params: params("cluster", "prod", "namespace", "dev"),
			want:   &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeFull, Names: createNames(api.SelfAccessReviewCreateNamesAny)},
		},
		{
			name:   "full, with the names the grants allow",
			policy: []string{"p, alice, instances, create, prod/dev/team-*", "p, alice, instances, *, prod/*/legacy"},
			params: params("cluster", "prod", "namespace", "dev"),
			want: &api.SelfAccessReviewCreate{
				Mode: api.SelfAccessReviewCreateModeFull, Names: createNames(api.SelfAccessReviewCreateNamesRestricted), Patterns: &[]string{"legacy", "team-*"},
			},
		},
		{
			name:   "presets only, from an instance preset in the namespace",
			policy: presetOnly,
			params: params("cluster", "prod", "namespace", "team-b"),
			want:   &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModePresetOnly, Names: createNames(api.SelfAccessReviewCreateNamesAny)},
		},
		{
			name:   "presets only, from a cluster preset",
			policy: []string{"p, alice, instances, create-from-preset, prod/dev/*", "p, alice, cluster-instance-presets, read, prod/*"},
			params: params("cluster", "prod", "namespace", "dev"),
			want:   &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModePresetOnly, Names: createNames(api.SelfAccessReviewCreateNamesAny)},
		},
		{
			name:   "none, with no preset the caller may read",
			policy: presetOnly,
			params: params("cluster", "prod", "namespace", "dev"),
			want:   &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone},
		},
		{
			name:   "none, without a grant to create",
			policy: []string{"p, alice, instances, read, prod/*/*"},
			params: params("cluster", "prod", "namespace", "dev"),
			want:   &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone},
		},
		{
			name:    "unknown, when the presets can't be read",
			policy:  presetOnly,
			params:  params("cluster", "prod", "namespace", "team-b"),
			presets: func(f *fakePresets) { f.err = errors.New("the API server is unavailable") },
		},
		{
			name:   "not given for an item that names a preset",
			policy: presetOnly,
			params: params("cluster", "prod", "namespace", "team-b", "instancePreset", "small"),
		},
		{
			name:   "not given without a namespace",
			policy: []string{"p, alice, instances, create, prod/*/*"},
			params: params("cluster", "prod"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			presets := newCreateModePresets()
			if tt.presets != nil {
				tt.presets(presets)
			}
			authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(newPolicy(tt.policy...)), zap.NewNop().Sugar())
			require.NoError(t, err)
			r := &reviewer{authorizer: authorizer, user: rbac.User{Subject: "alice"}, presets: presets}
			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "x", Operation: "createInstance", Params: &tt.params}).answer
			require.NotNil(t, got.Scope, "%+v", got.Error)
			assert.Equal(t, tt.want, got.Create)
		})
	}

	t.Run("not given for a bound item", func(t *testing.T) {
		t.Parallel()
		authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(newPolicy("p, alice, instances, create, prod/*/*")), zap.NewNop().Sugar())
		require.NoError(t, err)
		r := &reviewer{authorizer: authorizer, user: rbac.User{Subject: "alice"}, presets: newCreateModePresets()}
		got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "x", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "name", "db")}).answer
		require.NotNil(t, got.Decision)
		assert.Nil(t, got.Create)
	})
}

// The presets of a cluster are read once however many items ask a create
// mode there.
func TestReview_CreateModeReadsPresetsOnce(t *testing.T) {
	t.Parallel()

	presets := newCreateModePresets()
	policy := newPolicy(
		"p, alice, instances, create-from-preset, prod/*/*",
		"p, alice, instance-presets, read, prod/*/*",
	)
	authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	r := &reviewer{authorizer: authorizer, user: rbac.User{Subject: "alice"}, presets: presets}
	items := make([]api.SelfAccessReviewItem, 0, 3)
	for _, namespace := range []string{"dev", "team-a", "team-b"} {
		items = append(items, api.SelfAccessReviewItem{Id: namespace, Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", namespace)})
	}
	for _, result := range r.reviewAll(t.Context(), items) {
		require.NotNil(t, result.answer.Create, "%s: %+v", result.answer.Id, result.answer.Error)
	}
	assert.Equal(t, int32(1), presets.instanceLists.Load())
	assert.Equal(t, int32(1), presets.clusterLists.Load())
}
