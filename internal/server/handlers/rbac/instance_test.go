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
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
)

func TestRBAC_Instance(t *testing.T) {
	t.Parallel()

	mockInstances := func() *handlers.MockHandler {
		h := &handlers.MockHandler{}
		h.On("ListInstances", mock.Anything, mock.Anything, mock.Anything).Return(
			&corev1alpha1.InstanceList{
				Items: []corev1alpha1.Instance{
					{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "db2", Namespace: "ns1"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "db3", Namespace: "ns1"}},
				},
			}, nil,
		)
		h.On("GetInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(
			&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(
			&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(
			&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(
			&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("DeleteInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil)
		host := "db1.ns1.svc"
		h.On("GetInstanceConnection", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(
			&api.InstanceConnectionDetails{Host: &host},
			nil,
		)
		return h
	}

	t.Run("ListInstances", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			ns      string
			policy  string
			assert  func(list *corev1alpha1.InstanceList) bool
		}{
			{
				desc:    "admin",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"g, bob, role:admin",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 3
				},
			},
			{
				desc:    "all instances on cluster and namespace",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 3
				},
			},
			{
				desc:    "specific instance",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 1 && list.Items[0].Name == "db1"
				},
			},
			{
				desc:    "two specific instances",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"p, role:test, instances, read, prod/ns1/db3",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 2 &&
						slices.ContainsFunc(list.Items, func(i corev1alpha1.Instance) bool { return i.Name == "db1" }) &&
						slices.ContainsFunc(list.Items, func(i corev1alpha1.Instance) bool { return i.Name == "db3" })
				},
			},
			{
				desc:    "wrong cluster",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, staging/ns1/*",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 0
				},
			},
			{
				desc:    "wrong namespace",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns2/*",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 0
				},
			},
			{
				desc:    "all clusters wildcard",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"p, role:test, instances, read, */*/*",
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 3
				},
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"g, bob, role:test",
				),
				assert: func(list *corev1alpha1.InstanceList) bool {
					return len(list.Items) == 0
				},
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				list, err := h.ListInstances(ctx, tc.cluster, tc.ns)
				require.NoError(t, err)
				assert.Condition(t, func() bool {
					return tc.assert(list)
				})
			})
		}
	})

	t.Run("GetInstance", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			ns      string
			name    string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "exact match",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "namespace wildcard",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc:    "wrong cluster",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"p, role:test, instances, read, staging/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "wrong namespace",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns2/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "wrong name",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db2",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				ns:      "ns1",
				name:    "db1",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				result, err := h.GetInstance(ctx, tc.cluster, tc.ns, tc.name)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "db1", result.Name)
				}
			})
		}
	})

	t.Run("CreateInstance", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has create permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "namespace wildcard create",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc:    "has read but not create",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "wrong cluster",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, staging/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				instance := &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
				}
				result, err := h.CreateInstance(ctx, tc.cluster, instance)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "db1", result.Name)
				}
			})
		}
	})

	t.Run("CreateInstance with UserSecretRef", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "create instance and read secret",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, secrets, read, prod/ns1/my-secret",
					"g, bob, role:test",
				),
			},
			{
				desc:    "create instance but no secret read permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"}) //nolint:staticcheck // for testing only
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				instance := &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
					Spec: corev1alpha1.InstanceSpec{
						UserSecretRef: &apicommon.SecretRef{Name: "my-secret"},
					},
				}
				result, err := h.CreateInstance(ctx, tc.cluster, instance)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "db1", result.Name)
				}
			})
		}
	})

	t.Run("CreateInstance with ClusterInstancePreset", func(t *testing.T) {
		t.Parallel()

		testPreset := &corev1alpha1.ClusterInstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: "standard-mysql"},
			Spec: corev1alpha1.ClusterInstancePresetSpec{
				InstanceSpec: corev1alpha1.InstanceSpec{
					ProviderRef: apicommon.ObjectRef{Name: "mysql"},
					Version:     "8.0",
				},
			},
		}

		testCases := []struct {
			desc     string
			cluster  string
			instance *corev1alpha1.Instance
			policy   string
			wantErr  error
			// wantMismatch are the paths a PresetMismatchError names; nil for any other error.
			wantMismatch []string
		}{
			{
				desc:    "admin",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has create",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without preset annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create-from-preset",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create-from-preset without preset annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"spec.version"},
			},
			{
				desc:    "has create-from-preset without preset read permission",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with customization, without preset read permission",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"g, bob, role:developer",
				),
				// A plain 403: a user who cannot read the preset is not told how the instance differs from it.
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with another annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"metadata.annotations[example.com/backup-hook]"},
			},
			{
				desc:    "has create-from-preset with a label and customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"spec.version", "metadata.labels[team]"},
			},
			{
				desc:    "has create with another annotation and a label",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without provider read",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without provider read, with customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, cluster-instance-presets, read, prod/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)

				next := &handlers.MockHandler{}
				next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(tc.instance, nil)
				next.On("GetClusterInstancePreset", mock.Anything, mock.Anything, mock.Anything).
					Return(testPreset, nil)

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				result, err := h.CreateInstance(ctx, tc.cluster, tc.instance)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
					assert.Equal(t, tc.wantMismatch, mismatchPaths(err))
					next.AssertNotCalled(t, "CreateInstance", mock.Anything, mock.Anything, mock.Anything)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.instance.Name, result.Name)
			})
		}
	})

	t.Run("CreateInstance with InstancePreset", func(t *testing.T) {
		t.Parallel()

		testPreset := &corev1alpha1.InstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: "standard-mysql"},
			Spec: corev1alpha1.InstancePresetSpec{
				InstanceSpec: corev1alpha1.InstanceSpec{
					ProviderRef: apicommon.ObjectRef{Name: "mysql"},
					Version:     "8.0",
				},
			},
		}

		testCases := []struct {
			desc     string
			cluster  string
			instance *corev1alpha1.Instance
			policy   string
			wantErr  error
			// wantMismatch are the paths a PresetMismatchError names; nil for any other error.
			wantMismatch []string
		}{
			{
				desc:    "admin",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has create",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without preset annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create-from-preset",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create-from-preset without preset annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"spec.version"},
			},
			{
				desc:    "has create-from-preset without preset read permission",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with customization, without preset read permission",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"g, bob, role:developer",
				),
				// A plain 403: a user who cannot read the preset is not told how the instance differs from it.
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "has create-from-preset with another annotation",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"metadata.annotations[example.com/backup-hook]"},
			},
			{
				desc:    "has create-from-preset with a label and customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create-from-preset, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
				wantErr:      ErrInsufficientPermissions,
				wantMismatch: []string{"spec.version", "metadata.labels[team]"},
			},
			{
				desc:    "has create with another annotation and a label",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0",
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"p, role:developer, providers, read, prod/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without provider read",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "8.0", // Matches preset exactly
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
			},
			{
				desc:    "has create without provider read, with customization",
				cluster: "prod",
				instance: &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: corev1alpha1.InstanceSpec{
						ProviderRef: apicommon.ObjectRef{Name: "mysql"},
						Version:     "9.0", // Different from preset!
					},
				},
				policy: newPolicy(
					"p, role:developer, instances, create, prod/ns1/*",
					"p, role:developer, instance-presets, read, prod/*/*",
					"g, bob, role:developer",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"}) //nolint:staticcheck // for testing only
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)

				next := &handlers.MockHandler{}
				next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(tc.instance, nil)
				next.On("GetInstancePreset", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(testPreset, nil)

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				result, err := h.CreateInstance(ctx, tc.cluster, tc.instance)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
					assert.Equal(t, tc.wantMismatch, mismatchPaths(err))
					next.AssertNotCalled(t, "CreateInstance", mock.Anything, mock.Anything, mock.Anything)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.instance.Name, result.Name)
			})
		}
	})

	t.Run("UpdateInstance", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has update permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "has read but not update",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				instance := &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
				}
				result, err := h.UpdateInstance(ctx, tc.cluster, instance)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "db1", result.Name)
				}
			})
		}
	})

	// A patch is authorised as an update, not as a permission of its own, so
	// read alone must not be enough to patch.
	t.Run("PatchInstance", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			policy  string
			wantErr error
		}{
			{
				desc: "has update permission",
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc: "has read but not update",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := testUserContext(rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)

				h := replay(t, &rbacHandler{
					next:       mockInstances(),
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				result, err := h.PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"spec":{"version":"8.1"}}`))
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, "db1", result.Name)
			})
		}
	})

	t.Run("writes naming monitoring destinations", func(t *testing.T) {
		t.Parallel()

		instance := &corev1alpha1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
			Spec: corev1alpha1.InstanceSpec{
				Monitoring: &corev1alpha1.InstanceMonitoringSpec{Destinations: []corev1alpha1.InstanceMonitoringDestination{
					{Name: "pmm", DestinationRef: apicommon.MonitoringDestinationRef{Name: "pmm-prod"}},
					{Name: "metrics", DestinationRef: apicommon.MonitoringDestinationRef{Name: "prometheus"}},
				}},
			},
		}
		const setDestinations = `{"spec":{"monitoring":{"destinations":[` +
			`{"name":"pmm","destinationRef":{"name":"pmm-prod"}},` +
			`{"name":"metrics","destinationRef":{"name":"prometheus"}}]}}}`

		testCases := []struct {
			desc    string
			verb    string
			patch   string
			stored  []string
			policy  string
			wantErr error
		}{
			{
				desc: "create with read on every destination",
				verb: "create",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/pmm-prod",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
			},
			{
				desc: "create with namespace-wide destination read",
				verb: "create",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc: "create without read on one destination",
				verb: "create",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/pmm-prod",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc: "create with destination read in another namespace",
				verb: "create",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns2/*",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc: "create with destination read but no instance create",
				verb: "create",
				policy: newPolicy(
					"p, role:test, monitoring-destinations, read, prod/ns1/*",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc: "update with read on every destination",
				verb: "update",
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc: "update without destination read",
				verb: "update",
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:   "update keeping an unreadable destination",
				verb:   "update",
				stored: []string{"pmm-prod"},
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
			},
			{
				desc:   "update adding an unreadable destination",
				verb:   "update",
				stored: []string{"prometheus"},
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:   "patch keeping an unreadable destination",
				verb:   "patch",
				patch:  setDestinations,
				stored: []string{"pmm-prod"},
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
			},
			{
				desc:   "patch adding an unreadable destination",
				verb:   "patch",
				patch:  setDestinations,
				stored: []string{"prometheus"},
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				// The patch is merged onto the stored instance before checking,
				// so one that does not decode is rejected as a bad request here.
				desc:  "patch that does not decode is rejected as invalid",
				verb:  "patch",
				patch: `{"spec":{"monitoring":{"destinations":{"name":"pmm"}}}}`,
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: valhandler.ErrInvalidRequest,
			},
			{
				desc:   "update keeping every destination needs no read",
				verb:   "update",
				stored: []string{"prometheus", "pmm-prod"},
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:  "patch setting destinations with read on them",
				verb:  "patch",
				patch: setDestinations,
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/*",
					"g, bob, role:test",
				),
			},
			{
				desc:  "patch setting destinations without read on one",
				verb:  "patch",
				patch: setDestinations,
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"p, role:test, monitoring-destinations, read, prod/ns1/prometheus",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:  "patch leaving destinations untouched",
				verb:  "patch",
				patch: `{"spec":{"version":"8.1"}}`,
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:  "patch removing monitoring",
				verb:  "patch",
				patch: `{"spec":{"monitoring":null}}`,
				policy: newPolicy(
					"p, role:test, instances, update, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
		}

		ctx := testUserContext(rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
				require.NoError(t, err)

				stored := &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}}
				if tc.stored != nil {
					stored.Spec.Monitoring = &corev1alpha1.InstanceMonitoringSpec{}
					for _, ref := range tc.stored {
						stored.Spec.Monitoring.Destinations = append(stored.Spec.Monitoring.Destinations, corev1alpha1.InstanceMonitoringDestination{
							Name: "stored-" + ref, DestinationRef: apicommon.MonitoringDestinationRef{Name: ref},
						})
					}
				}
				next := &handlers.MockHandler{}
				next.On("GetInstance", mock.Anything, "prod", "ns1", "db1").Return(stored, nil)
				next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
				next.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
				next.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				var (
					write string
					args  []any
				)
				switch tc.verb {
				case "create":
					body := instance.DeepCopy()
					_, err = h.CreateInstance(ctx, "prod", body)
					write, args = "CreateInstance", []any{mock.Anything, "prod", body}
				case "update":
					body := instance.DeepCopy()
					_, err = h.UpdateInstance(ctx, "prod", body)
					write, args = "UpdateInstance", []any{mock.Anything, "prod", body}
				case "patch":
					_, err = h.PatchInstance(ctx, "prod", "ns1", "db1", []byte(tc.patch))
					write, args = "PatchInstance", []any{mock.Anything, "prod", "ns1", "db1", mock.MatchedBy(matchesPatchIgnoringPin(tc.patch))}
				}
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
					next.AssertNotCalled(t, write, slices.Repeat([]any{mock.Anything}, len(args))...)
					return
				}
				require.NoError(t, err)
				next.AssertCalled(t, write, args...)
			})
		}
	})

	t.Run("DeleteInstance", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has delete permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, delete, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "has read but not delete",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				err = h.DeleteInstance(ctx, tc.cluster, "ns1", "db1", nil)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
				}
			})
		}
	})

	t.Run("GetInstanceConnection", func(t *testing.T) {
		t.Parallel()

		testCases := []struct {
			desc    string
			cluster string
			policy  string
			wantErr error
		}{
			{
				desc:    "admin",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:admin",
				),
			},
			{
				desc:    "has read-connection permission",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, read-connection, prod/ns1/db1",
					"g, bob, role:test",
				),
			},
			{
				desc:    "read permission alone is not enough",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, read, prod/ns1/db1",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "no permissions",
				cluster: "prod",
				policy: newPolicy(
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
		}

		ctx := context.WithValue(context.Background(), common.UserCtxKey, rbac.User{Subject: "bob"})
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Parallel()
				k8sMock := newConfigMapMock(tc.policy)
				enf, err := rbac.NewAuthorizer(ctx, k8sMock, zap.NewNop().Sugar())
				require.NoError(t, err)
				next := mockInstances()

				h := replay(t, &rbacHandler{
					next:       next,
					log:        zap.NewNop().Sugar(),
					authorizer: enf,
					userGetter: testUserGetter,
				})

				result, err := h.GetInstanceConnection(ctx, tc.cluster, "ns1", "db1")
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
					assert.Equal(t, "db1.ns1.svc", *result.Host)
				}
			})
		}
	})
}

// Writes that point an instance at other resources must also be authorized on
// those resources, but only for references the request adds or changes.
func TestRBAC_InstanceReferences(t *testing.T) {
	t.Parallel()

	const basePolicy = "p, role:test, instances, *, prod/ns1/db1\ng, bob, role:test"

	withStorages := func(storages ...corev1alpha1.InstanceBackupStorage) *corev1alpha1.InstanceBackupSpec {
		return &corev1alpha1.InstanceBackupSpec{ClassRef: apicommon.ObjectRef{Name: "pbm"}, Storages: storages}
	}
	storage := func(name string) corev1alpha1.InstanceBackupStorage {
		return corev1alpha1.InstanceBackupStorage{StorageRef: apicommon.ObjectRef{Name: name}}
	}
	scheduled := func(name string) corev1alpha1.InstanceBackupStorage {
		s := storage(name)
		s.Schedules = []corev1alpha1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}}
		return s
	}
	// engineOn returns an engine component on the given storage class; "" leaves the class unset.
	engineOn := func(class string) map[string]corev1alpha1.ComponentSpec {
		storage := &corev1alpha1.Storage{}
		if class != "" {
			storage.StorageClass = &class
		}
		return map[string]corev1alpha1.ComponentSpec{"engine": {Type: "mysql", Storage: storage}}
	}
	instanceWith := func(spec corev1alpha1.InstanceSpec) *corev1alpha1.Instance {
		spec.ProviderRef = apicommon.ObjectRef{Name: "mysql"}
		return &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}, Spec: spec}
	}
	// stored is what GetInstance returns: already pointing at storage s1 and
	// storage class gp3, which the caller in most cases below cannot read.
	stored := func() *corev1alpha1.Instance {
		return instanceWith(corev1alpha1.InstanceSpec{Version: "8.0", Components: engineOn("gp3"), Backup: withStorages(scheduled("s1"))})
	}

	newHandler := func(t *testing.T, extraPolicy ...string) *replayHandler {
		t.Helper()
		ctx := testUserContext(rbac.User{Subject: "bob"})
		enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(newPolicy(append([]string{basePolicy}, extraPolicy...)...)), zap.NewNop().Sugar())
		require.NoError(t, err)
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
		next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
		next.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
		next.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
		next.On("GetBackup", mock.Anything, mock.Anything, mock.Anything, "backup-1").Return(
			&backupv1alpha1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: "ns1"},
				Spec: backupv1alpha1.BackupSpec{Origin: backupv1alpha1.BackupOrigin{
					Type:        backupv1alpha1.BackupOriginTypeInstance,
					InstanceRef: &apicommon.ObjectRef{Name: "source-db"},
				}},
			},
			nil,
		)
		return replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})
	}

	fromBackup := &backupv1alpha1.DataSource{
		Type:   backupv1alpha1.DataSourceTypeBackup,
		Backup: &backupv1alpha1.DataSourceBackup{BackupRef: apicommon.ObjectRef{Name: "backup-1"}},
	}
	const (
		readProvider  = "p, role:test, providers, read, prod/mysql"
		readClass     = "p, role:test, backup-classes, read, prod/pbm"
		readS1        = "p, role:test, backup-storages, read, prod/ns1/s1"
		readS2        = "p, role:test, backup-storages, read, prod/ns1/s2"
		createBackups = "p, role:test, backups, create, prod/ns1/db1"
		createRestore = "p, role:test, restores, create, prod/ns1/db1"
		readSource    = "p, role:test, backups, read, prod/ns1/source-db"
		connectSource = "p, role:test, instances, read-connection, prod/ns1/source-db"
		readGP3       = "p, role:test, storage-classes, read, prod/gp3"
		readIO2       = "p, role:test, storage-classes, read, prod/io2"
	)

	createCases := []struct {
		desc     string
		spec     corev1alpha1.InstanceSpec
		policy   []string
		wantDeny bool
	}{
		{desc: "provider readable", policy: []string{readProvider}},
		{desc: "provider not readable", wantDeny: true},
		{desc: "storage class readable", spec: corev1alpha1.InstanceSpec{Components: engineOn("gp3")}, policy: []string{readProvider, readGP3}},
		{desc: "storage class not readable", spec: corev1alpha1.InstanceSpec{Components: engineOn("gp3")}, policy: []string{readProvider}, wantDeny: true},
		{desc: "unset storage class needs no grant", spec: corev1alpha1.InstanceSpec{Components: engineOn("")}, policy: []string{readProvider}},
		{desc: "storage readable", spec: corev1alpha1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readClass, readS1}},
		{desc: "storage not readable", spec: corev1alpha1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readClass}, wantDeny: true},
		{desc: "backup class not readable", spec: corev1alpha1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readS1}, wantDeny: true},
		{desc: "schedules with backups create", spec: corev1alpha1.InstanceSpec{Backup: withStorages(scheduled("s1"))}, policy: []string{readProvider, readClass, readS1, createBackups}},
		{desc: "schedules without backups create", spec: corev1alpha1.InstanceSpec{Backup: withStorages(scheduled("s1"))}, policy: []string{readProvider, readClass, readS1}, wantDeny: true},
		{desc: "data source readable", spec: corev1alpha1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore, readSource, connectSource}},
		{desc: "data source from another instance without read-connection", spec: corev1alpha1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore, readSource}, wantDeny: true},
		{desc: "data source without restores create", spec: corev1alpha1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, readSource}, wantDeny: true},
		{desc: "data source backup not readable", spec: corev1alpha1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore}, wantDeny: true},
	}
	for _, tc := range createCases {
		t.Run("CreateInstance/"+tc.desc, func(t *testing.T) {
			t.Parallel()
			_, err := newHandler(t, tc.policy...).CreateInstance(testUserContext(rbac.User{Subject: "bob"}), "prod", instanceWith(tc.spec))
			if tc.wantDeny {
				require.ErrorIs(t, err, ErrInsufficientPermissions)
				return
			}
			require.NoError(t, err)
		})
	}

	updateCases := []struct {
		desc     string
		mutate   func(*corev1alpha1.Instance)
		policy   []string
		wantDeny bool
	}{
		{desc: "untouched unreadable references do not block an unrelated edit", mutate: func(i *corev1alpha1.Instance) { i.Spec.Version = "8.4" }},
		{desc: "changing the storage class requires reading the new one", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Components = engineOn("io2")
		}, wantDeny: true},
		{desc: "changing to a readable storage class", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Components = engineOn("io2")
		}, policy: []string{readIO2}},
		{desc: "a new component naming the stored class still needs read on it", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Components["hidden"] = engineOn("gp3")["engine"]
		}, wantDeny: true},
		{desc: "unsetting the storage class needs no grant", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Components = engineOn("")
		}},
		{desc: "adding a storage requires reading it", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages = append(i.Spec.Backup.Storages, storage("s2"))
		}, wantDeny: true},
		{desc: "adding a readable storage", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages = append(i.Spec.Backup.Storages, storage("s2"))
		}, policy: []string{readS2}},
		{desc: "changing a schedule requires backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages[0].Schedules[0].Cron = "0 * * * *"
		}, wantDeny: true},
		{desc: "changing a schedule with backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages[0].Schedules[0].Cron = "0 * * * *"
		}, policy: []string{createBackups}},
		{desc: "enabling backups with existing schedules requires backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Enabled = true
		}, wantDeny: true},
		{desc: "enabling backups with existing schedules and backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Enabled = true
		}, policy: []string{createBackups}},
		{desc: "removing schedules needs no backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages[0].Schedules = nil
		}},
		{desc: "adding a volume snapshot schedule requires backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages = nil
			i.Spec.Backup.VolumeSnapshot = &corev1alpha1.InstanceBackupVolumeSnapshot{
				Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}},
			}
		}, wantDeny: true},
		{desc: "adding a volume snapshot schedule with backups create", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.Backup.Storages = nil
			i.Spec.Backup.VolumeSnapshot = &corev1alpha1.InstanceBackupVolumeSnapshot{
				Schedules: []corev1alpha1.InstanceVolumeSnapshotSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}},
			}
		}, policy: []string{createBackups}},
		{desc: "adding a data source from another instance without read-connection", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.DataSource = fromBackup
		}, policy: []string{createRestore, readSource}, wantDeny: true},
		{desc: "adding a data source from another instance with read-connection", mutate: func(i *corev1alpha1.Instance) {
			i.Spec.DataSource = fromBackup
		}, policy: []string{createRestore, readSource, connectSource}},
	}
	for _, tc := range updateCases {
		t.Run("UpdateInstance/"+tc.desc, func(t *testing.T) {
			t.Parallel()
			instance := stored()
			tc.mutate(instance)
			_, err := newHandler(t, tc.policy...).UpdateInstance(testUserContext(rbac.User{Subject: "bob"}), "prod", instance)
			if tc.wantDeny {
				require.ErrorIs(t, err, ErrInsufficientPermissions)
				return
			}
			require.NoError(t, err)
		})
	}

	patchCases := []struct {
		desc    string
		patch   string
		wantErr error
	}{
		{desc: "untouched unreadable references do not block an unrelated patch", patch: `{"spec":{"version":"8.4"}}`},
		{
			desc:    "patch changing the storage class",
			patch:   `{"spec":{"components":{"engine":{"storage":{"storageClass":"io2"}}}}}`,
			wantErr: ErrInsufficientPermissions,
		},
		{
			desc:    "patch adding an unreadable storage",
			patch:   `{"spec":{"backup":{"classRef":{"name":"pbm"},"storages":[{"storageRef":{"name":"s1"}},{"storageRef":{"name":"s2"}}]}}}`,
			wantErr: ErrInsufficientPermissions,
		},
		{
			desc:    "patch adding a data source",
			patch:   `{"spec":{"dataSource":{"type":"Backup","backup":{"backupRef":{"name":"backup-1"}}}}}`,
			wantErr: ErrInsufficientPermissions,
		},
		{
			desc:    "patch enabling backups with existing schedules",
			patch:   `{"spec":{"backup":{"enabled":true}}}`,
			wantErr: ErrInsufficientPermissions,
		},
		{desc: "malformed patch", patch: `{"spec":`, wantErr: valhandler.ErrInvalidRequest},
		{desc: "null patch", patch: `null`, wantErr: valhandler.ErrInvalidRequest},
		{desc: "non-object patch", patch: `[]`, wantErr: valhandler.ErrInvalidRequest},
	}
	for _, tc := range patchCases {
		t.Run("PatchInstance/"+tc.desc, func(t *testing.T) {
			t.Parallel()
			_, err := newHandler(t).PatchInstance(testUserContext(rbac.User{Subject: "bob"}), "prod", "ns1", "db1", []byte(tc.patch))
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}

	// The write must be conditional on the version the checks ran against,
	// or a reference added in between would be written unchecked.
	t.Run("writes are pinned to the checked resource version", func(t *testing.T) {
		t.Parallel()
		ctx := testUserContext(rbac.User{Subject: "bob"})
		current := stored()
		current.ResourceVersion = "42"
		newPinned := func() (*replayHandler, *handlers.MockHandler) {
			h := newHandler(t)
			next := &handlers.MockHandler{}
			next.On("GetInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(current, nil)
			next.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(current, nil)
			next.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(current, nil)
			h.SetNext(next)
			return h, next
		}

		h, next := newPinned()
		_, err := h.UpdateInstance(ctx, "prod", stored())
		require.NoError(t, err)
		next.AssertCalled(t, "UpdateInstance", mock.Anything, "prod", mock.MatchedBy(func(i *corev1alpha1.Instance) bool {
			return i.ResourceVersion == "42"
		}))

		h, next = newPinned()
		_, err = h.PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"spec":{"version":"8.4"}}`))
		require.NoError(t, err)
		next.AssertCalled(t, "PatchInstance", mock.Anything, "prod", "ns1", "db1", mock.MatchedBy(func(patch []byte) bool {
			return assert.JSONEq(t, `{"spec":{"version":"8.4"},"metadata":{"resourceVersion":"42"}}`, string(patch))
		}))

		// A version the caller names is theirs to be rejected on, not overwritten.
		h, next = newPinned()
		_, err = h.PatchInstance(ctx, "prod", "ns1", "db1", []byte(`{"metadata":{"resourceVersion":"7"},"spec":{"version":"8.4"}}`))
		require.NoError(t, err)
		next.AssertCalled(t, "PatchInstance", mock.Anything, "prod", "ns1", "db1", mock.MatchedBy(func(patch []byte) bool {
			return assert.JSONEq(t, `{"spec":{"version":"8.4"},"metadata":{"resourceVersion":"7"}}`, string(patch))
		}))
	})

	// A preset-only caller inherits the preset's vetted references, but not
	// a user secret they supply, nor a cluster preset's unvetted data source.
	t.Run("CreateInstance from preset", func(t *testing.T) {
		t.Parallel()
		presetSpec := corev1alpha1.InstanceSpec{
			ProviderRef: apicommon.ObjectRef{Name: "mysql"},
			Components:  engineOn("gp3"),
			Backup:      withStorages(scheduled("s1")),
		}
		for _, action := range []string{rbac.ActionCreateFromPreset, rbac.ActionCreate} {
			for _, tc := range []struct {
				desc     string
				secret   *apicommon.SecretRef
				source   *backupv1alpha1.DataSource
				policy   []string
				wantDeny bool
			}{
				{desc: "pinned storage and storage class need no grant"},
				{desc: "user secret still checked", secret: &apicommon.SecretRef{Name: "creds"}, wantDeny: true},
				// openeverest#3890: with every grant but the secret's, the
				// create checks allow the instance outright but not the copy.
				{desc: "user secret still checked with every other grant", secret: &apicommon.SecretRef{Name: "creds"}, policy: []string{
					"p, role:deployer, backups, create, prod/ns1/*",
					"p, role:deployer, restores, create, prod/ns1/*",
				}, wantDeny: true},
				{desc: "readable user secret", secret: &apicommon.SecretRef{Name: "creds"}, policy: []string{"p, role:deployer, secrets, read, prod/ns1/creds"}},
				{desc: "data source still checked", source: fromBackup, wantDeny: true},
				{desc: "data source without read-connection on the source", source: fromBackup, policy: []string{"p, role:deployer, backups, read, prod/ns1/source-db"}, wantDeny: true},
				{desc: "readable data source", source: fromBackup, policy: []string{
					"p, role:deployer, backups, read, prod/ns1/source-db",
					"p, role:deployer, instances, read-connection, prod/ns1/source-db",
				}},
			} {
				t.Run(action+": "+tc.desc, func(t *testing.T) {
					t.Parallel()
					ctx := testUserContext(rbac.User{Subject: "alice"})
					rules := append(
						[]string{
							"p, role:deployer, instances, " + action + ", prod/ns1/*",
							// Granted so that, with create, the provider isn't what gets denied.
							"p, role:deployer, providers, read, prod/*",
							"p, role:deployer, cluster-instance-presets, read, prod/*",
							"g, alice, role:deployer",
						},
						tc.policy...,
					)
					policy := newPolicy(rules...)
					enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar())
					require.NoError(t, err)

					spec := *presetSpec.DeepCopy()
					spec.UserSecretRef = tc.secret
					spec.DataSource = tc.source
					preset := &corev1alpha1.ClusterInstancePreset{Spec: corev1alpha1.ClusterInstancePresetSpec{InstanceSpec: spec}}
					next := &handlers.MockHandler{}
					next.On("GetClusterInstancePreset", mock.Anything, mock.Anything, mock.Anything).Return(preset, nil)
					next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
					next.On("GetBackup", mock.Anything, mock.Anything, mock.Anything, "backup-1").Return(
						&backupv1alpha1.Backup{
							ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: "ns1"},
							Spec: backupv1alpha1.BackupSpec{Origin: backupv1alpha1.BackupOrigin{
								Type:        backupv1alpha1.BackupOriginTypeInstance,
								InstanceRef: &apicommon.ObjectRef{Name: "source-db"},
							}},
						},
						nil,
					)
					h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

					instance := &corev1alpha1.Instance{
						ObjectMeta: metav1.ObjectMeta{
							Name: "db1", Namespace: "ns1",
							Annotations: map[string]string{common.ClusterInstancePresetAnnotation: "standard"},
						},
						Spec: spec,
					}
					_, err = h.CreateInstance(ctx, "prod", instance)
					if tc.wantDeny {
						require.ErrorIs(t, err, ErrInsufficientPermissions)
						return
					}
					require.NoError(t, err)
				})
			}
		}
	})
}

// matchesPatchIgnoringPin matches a forwarded patch against the one sent,
// ignoring the metadata.resourceVersion that PatchInstance pins onto it.
func matchesPatchIgnoringPin(sent string) func([]byte) bool {
	return func(forwarded []byte) bool {
		var got, want map[string]any
		if json.Unmarshal(forwarded, &got) != nil || json.Unmarshal([]byte(sent), &want) != nil {
			return false
		}
		if metadata, ok := got["metadata"].(map[string]any); ok {
			delete(metadata, "resourceVersion")
			if len(metadata) == 0 {
				delete(got, "metadata")
			}
		}
		return reflect.DeepEqual(got, want)
	}
}
