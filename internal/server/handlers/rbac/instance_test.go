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

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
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
			&oecorev1.InstanceList{
				Items: []oecorev1.Instance{
					{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "db2", Namespace: "ns1"}},
					{ObjectMeta: metav1.ObjectMeta{Name: "db3", Namespace: "ns1"}},
				},
			}, nil,
		)
		h.On("GetInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(
			&oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(
			&oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(
			&oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
			nil,
		)
		h.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(
			&oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}},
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
			assert  func(list *oecorev1.InstanceList) bool
		}{
			{
				desc:    "admin",
				cluster: "prod",
				ns:      "ns1",
				policy: newPolicy(
					"g, bob, role:admin",
				),
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
					return len(list.Items) == 2 &&
						slices.ContainsFunc(list.Items, func(i oecorev1.Instance) bool { return i.Name == "db1" }) &&
						slices.ContainsFunc(list.Items, func(i oecorev1.Instance) bool { return i.Name == "db3" })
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
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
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
				assert: func(list *oecorev1.InstanceList) bool {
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

				instance := &oecorev1.Instance{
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
				desc:    "create instance and use secret",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, secrets, use, prod/ns1/my-secret",
					"g, bob, role:test",
				),
			},
			{
				// read returns no Secret data, so it is not enough to seed
				// the instance's credentials from the Secret.
				desc:    "create instance and read secret without use",
				cluster: "prod",
				policy: newPolicy(
					"p, role:test, instances, create, prod/ns1/db1",
					"p, role:test, secrets, read, prod/ns1/my-secret",
					"g, bob, role:test",
				),
				wantErr: ErrInsufficientPermissions,
			},
			{
				desc:    "create instance but no secret permission",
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

				instance := &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
					Spec: oecorev1.InstanceSpec{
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

		testPreset := &oecorev1.ClusterInstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: "standard-mysql"},
			Spec: oecorev1.ClusterInstancePresetSpec{
				InstanceSpec: oecorev1.InstanceSpec{
					ProviderRef: apicommon.ObjectRef{Name: "mysql"},
					Version:     "8.0",
				},
			},
		}

		testCases := []struct {
			desc     string
			cluster  string
			instance *oecorev1.Instance
			policy   string
			wantErr  error
			// wantMismatch are the paths a PresetMismatchError names; nil for any other error.
			wantMismatch []string
		}{
			{
				desc:    "admin",
				cluster: "prod",
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/cluster-instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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

		testPreset := &oecorev1.InstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: "standard-mysql"},
			Spec: oecorev1.InstancePresetSpec{
				InstanceSpec: oecorev1.InstanceSpec{
					ProviderRef: apicommon.ObjectRef{Name: "mysql"},
					Version:     "8.0",
				},
			},
		}

		testCases := []struct {
			desc     string
			cluster  string
			instance *oecorev1.Instance
			policy   string
			wantErr  error
			// wantMismatch are the paths a PresetMismatchError names; nil for any other error.
			wantMismatch []string
		}{
			{
				desc:    "admin",
				cluster: "prod",
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "db1",
						Namespace: "ns1",
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql", "example.com/backup-hook": "x"},
						Labels:      map[string]string{"team": "a"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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
				instance: &oecorev1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Name:        "db1",
						Namespace:   "ns1",
						Annotations: map[string]string{"openeverest.io/instance-preset": "standard-mysql"},
					},
					Spec: oecorev1.InstanceSpec{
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

				instance := &oecorev1.Instance{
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

		instance := &oecorev1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"},
			Spec: oecorev1.InstanceSpec{
				Monitoring: &oecorev1.InstanceMonitoringSpec{Destinations: []oecorev1.InstanceMonitoringDestination{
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

				stored := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}}
				if tc.stored != nil {
					stored.Spec.Monitoring = &oecorev1.InstanceMonitoringSpec{}
					for _, ref := range tc.stored {
						stored.Spec.Monitoring.Destinations = append(stored.Spec.Monitoring.Destinations, oecorev1.InstanceMonitoringDestination{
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

	withStorages := func(storages ...oecorev1.InstanceBackupStorage) *oecorev1.InstanceBackupSpec {
		return &oecorev1.InstanceBackupSpec{ClassRef: apicommon.ObjectRef{Name: "pbm"}, Storages: storages}
	}
	storage := func(name string) oecorev1.InstanceBackupStorage {
		return oecorev1.InstanceBackupStorage{StorageRef: apicommon.ObjectRef{Name: name}}
	}
	scheduled := func(name string) oecorev1.InstanceBackupStorage {
		s := storage(name)
		s.Schedules = []oecorev1.InstanceBackupSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}}
		return s
	}
	// engineOn returns an engine component on the given storage class; "" leaves the class unset.
	engineOn := func(class string) map[string]oecorev1.ComponentSpec {
		storage := &oecorev1.Storage{}
		if class != "" {
			storage.StorageClass = &class
		}
		return map[string]oecorev1.ComponentSpec{"engine": {Type: "mysql", Storage: storage}}
	}
	instanceWith := func(spec oecorev1.InstanceSpec) *oecorev1.Instance {
		spec.ProviderRef = apicommon.ObjectRef{Name: "mysql"}
		return &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1"}, Spec: spec}
	}
	// stored is what GetInstance returns: already pointing at storage s1 and
	// storage class gp3, which the caller in most cases below cannot read.
	stored := func() *oecorev1.Instance {
		return instanceWith(oecorev1.InstanceSpec{Version: "8.0", Components: engineOn("gp3"), Backup: withStorages(scheduled("s1"))})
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
			&backupv1.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: "ns1"},
				Spec: backupv1.BackupSpec{Origin: backupv1.BackupOrigin{
					Type:        backupv1.BackupOriginTypeInstance,
					InstanceRef: &apicommon.ObjectRef{Name: "source-db"},
				}},
			},
			nil,
		)
		return replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})
	}

	fromBackup := &backupv1.DataSource{
		Type:   backupv1.DataSourceTypeBackup,
		Backup: &backupv1.DataSourceBackup{BackupRef: apicommon.ObjectRef{Name: "backup-1"}},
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
		spec     oecorev1.InstanceSpec
		policy   []string
		wantDeny bool
	}{
		{desc: "provider readable", policy: []string{readProvider}},
		{desc: "provider not readable", wantDeny: true},
		{desc: "storage class readable", spec: oecorev1.InstanceSpec{Components: engineOn("gp3")}, policy: []string{readProvider, readGP3}},
		{desc: "storage class not readable", spec: oecorev1.InstanceSpec{Components: engineOn("gp3")}, policy: []string{readProvider}, wantDeny: true},
		{desc: "unset storage class needs no grant", spec: oecorev1.InstanceSpec{Components: engineOn("")}, policy: []string{readProvider}},
		{desc: "storage readable", spec: oecorev1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readClass, readS1}},
		{desc: "storage not readable", spec: oecorev1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readClass}, wantDeny: true},
		{desc: "backup class not readable", spec: oecorev1.InstanceSpec{Backup: withStorages(storage("s1"))}, policy: []string{readProvider, readS1}, wantDeny: true},
		{desc: "schedules with backups create", spec: oecorev1.InstanceSpec{Backup: withStorages(scheduled("s1"))}, policy: []string{readProvider, readClass, readS1, createBackups}},
		{desc: "schedules without backups create", spec: oecorev1.InstanceSpec{Backup: withStorages(scheduled("s1"))}, policy: []string{readProvider, readClass, readS1}, wantDeny: true},
		{desc: "data source readable", spec: oecorev1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore, readSource, connectSource}},
		{desc: "data source from another instance without read-connection", spec: oecorev1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore, readSource}, wantDeny: true},
		{desc: "data source without restores create", spec: oecorev1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, readSource}, wantDeny: true},
		{desc: "data source backup not readable", spec: oecorev1.InstanceSpec{DataSource: fromBackup}, policy: []string{readProvider, createRestore}, wantDeny: true},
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
		mutate   func(*oecorev1.Instance)
		policy   []string
		wantDeny bool
	}{
		{desc: "untouched unreadable references do not block an unrelated edit", mutate: func(i *oecorev1.Instance) { i.Spec.Version = "8.4" }},
		{desc: "changing the storage class requires reading the new one", mutate: func(i *oecorev1.Instance) {
			i.Spec.Components = engineOn("io2")
		}, wantDeny: true},
		{desc: "changing to a readable storage class", mutate: func(i *oecorev1.Instance) {
			i.Spec.Components = engineOn("io2")
		}, policy: []string{readIO2}},
		{desc: "a new component naming the stored class still needs read on it", mutate: func(i *oecorev1.Instance) {
			i.Spec.Components["hidden"] = engineOn("gp3")["engine"]
		}, wantDeny: true},
		{desc: "unsetting the storage class needs no grant", mutate: func(i *oecorev1.Instance) {
			i.Spec.Components = engineOn("")
		}},
		{desc: "adding a storage requires reading it", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages = append(i.Spec.Backup.Storages, storage("s2"))
		}, wantDeny: true},
		{desc: "adding a readable storage", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages = append(i.Spec.Backup.Storages, storage("s2"))
		}, policy: []string{readS2}},
		{desc: "changing a schedule requires backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages[0].Schedules[0].Cron = "0 * * * *"
		}, wantDeny: true},
		{desc: "changing a schedule with backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages[0].Schedules[0].Cron = "0 * * * *"
		}, policy: []string{createBackups}},
		{desc: "enabling backups with existing schedules requires backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Enabled = true
		}, wantDeny: true},
		{desc: "enabling backups with existing schedules and backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Enabled = true
		}, policy: []string{createBackups}},
		{desc: "removing schedules needs no backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages[0].Schedules = nil
		}},
		{desc: "adding a volume snapshot schedule requires backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages = nil
			i.Spec.Backup.VolumeSnapshot = &oecorev1.InstanceBackupVolumeSnapshot{
				Schedules: []oecorev1.InstanceVolumeSnapshotSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}},
			}
		}, wantDeny: true},
		{desc: "adding a volume snapshot schedule with backups create", mutate: func(i *oecorev1.Instance) {
			i.Spec.Backup.Storages = nil
			i.Spec.Backup.VolumeSnapshot = &oecorev1.InstanceBackupVolumeSnapshot{
				Schedules: []oecorev1.InstanceVolumeSnapshotSchedule{{Name: "daily", Enabled: true, Cron: "0 0 * * *"}},
			}
		}, policy: []string{createBackups}},
		{desc: "adding a data source from another instance without read-connection", mutate: func(i *oecorev1.Instance) {
			i.Spec.DataSource = fromBackup
		}, policy: []string{createRestore, readSource}, wantDeny: true},
		{desc: "adding a data source from another instance with read-connection", mutate: func(i *oecorev1.Instance) {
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
		next.AssertCalled(t, "UpdateInstance", mock.Anything, "prod", mock.MatchedBy(func(i *oecorev1.Instance) bool {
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
		presetSpec := oecorev1.InstanceSpec{
			ProviderRef: apicommon.ObjectRef{Name: "mysql"},
			Components:  engineOn("gp3"),
			Backup:      withStorages(scheduled("s1")),
		}
		for _, action := range []string{rbac.ActionCreateFromPreset, rbac.ActionCreate} {
			for _, tc := range []struct {
				desc     string
				secret   *apicommon.SecretRef
				source   *backupv1.DataSource
				policy   []string
				wantDeny bool
			}{
				{desc: "pinned storage and storage class need no grant"},
				{desc: "user secret still checked", secret: &apicommon.SecretRef{Name: "creds"}, wantDeny: true},
				{desc: "readable but unusable user secret", secret: &apicommon.SecretRef{Name: "creds"}, policy: []string{"p, role:deployer, secrets, read, prod/ns1/creds"}, wantDeny: true},
				// openeverest#3890: with every grant but the secret's, the
				// create checks allow the instance outright but not the copy.
				{desc: "user secret still checked with every other grant", secret: &apicommon.SecretRef{Name: "creds"}, policy: []string{
					"p, role:deployer, backups, create, prod/ns1/*",
					"p, role:deployer, restores, create, prod/ns1/*",
				}, wantDeny: true},
				{desc: "usable user secret", secret: &apicommon.SecretRef{Name: "creds"}, policy: []string{"p, role:deployer, secrets, use, prod/ns1/creds"}},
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
					preset := &oecorev1.ClusterInstancePreset{Spec: oecorev1.ClusterInstancePresetSpec{InstanceSpec: spec}}
					next := &handlers.MockHandler{}
					next.On("GetClusterInstancePreset", mock.Anything, mock.Anything, mock.Anything).Return(preset, nil)
					next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored(), nil)
					next.On("GetBackup", mock.Anything, mock.Anything, mock.Anything, "backup-1").Return(
						&backupv1.Backup{
							ObjectMeta: metav1.ObjectMeta{Name: "backup-1", Namespace: "ns1"},
							Spec: backupv1.BackupSpec{Origin: backupv1.BackupOrigin{
								Type:        backupv1.BackupOriginTypeInstance,
								InstanceRef: &apicommon.ObjectRef{Name: "source-db"},
							}},
						},
						nil,
					)
					h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

					instance := &oecorev1.Instance{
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

// Naming a user secret on an instance needs secrets:use on it, as naming a
// Secret on a backup storage or a monitoring destination does: read returns
// no Secret data, so it does not allow seeding an instance's credentials
// from the Secret. A reference the stored instance already has is not
// checked again.
func TestRBAC_InstanceUserSecretUse(t *testing.T) {
	t.Parallel()

	const (
		basePolicy = "p, role:test, instances, *, prod/ns1/db1\np, role:test, providers, read, prod/mysql\ng, bob, role:test"
		readUsers  = "p, role:test, secrets, read, prod/ns1/dba-users"
		useUsers   = "p, role:test, secrets, use, prod/ns1/dba-users"
		readAll    = "p, role:test, secrets, read, prod/ns1/*"
		useAll     = "p, role:test, secrets, use, prod/ns1/*"
	)
	usersRef := func(name string) *apicommon.SecretRef { return &apicommon.SecretRef{Name: name} }
	instanceWith := func(secret *apicommon.SecretRef) *oecorev1.Instance {
		return &oecorev1.Instance{
			ObjectMeta: metav1.ObjectMeta{Name: "db1", Namespace: "ns1", ResourceVersion: "42"},
			Spec: oecorev1.InstanceSpec{
				ProviderRef:   apicommon.ObjectRef{Name: "mysql"},
				Version:       "8.0",
				UserSecretRef: secret,
			},
		}
	}
	// newHandler returns the handler for policy, whose next stores stored.
	newHandler := func(t *testing.T, stored *oecorev1.Instance, policy ...string) (*replayHandler, context.Context) {
		t.Helper()
		next := &handlers.MockHandler{}
		next.On("GetInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
		next.On("CreateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
		next.On("UpdateInstance", mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
		next.On("PatchInstance", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
		return newDenialHandler(t, newPolicy(append([]string{basePolicy}, policy...)...), next, rbac.User{Subject: "bob"})
	}
	useDenied := []handlers.Cause{{
		Reason:   handlers.ReasonReferenceNotPermitted,
		Message:  "missing secrets:use:prod/ns1/dba-users",
		Field:    "spec.userSecretRef.name",
		Required: requirement(rbac.ResourceSecrets, rbac.ActionUse, "prod/ns1/dba-users"),
	}}

	testCases := []struct {
		desc string
		// stored is the instance before the write; nil for a create.
		stored *oecorev1.Instance
		// write is the create or update body, or the patch when patch is set.
		write  *oecorev1.Instance
		patch  string
		policy []string
		// want are the causes of the denial; nil when the write is allowed.
		want []handlers.Cause
	}{
		{desc: "create: no user secret needs no secret grant", write: instanceWith(nil)},
		{desc: "create: read without use is refused", write: instanceWith(usersRef("dba-users")), policy: []string{readUsers}, want: useDenied},
		{desc: "create: read on every Secret without use is refused", write: instanceWith(usersRef("dba-users")), policy: []string{readAll}, want: useDenied},
		{desc: "create: no grant is refused", write: instanceWith(usersRef("dba-users")), want: useDenied},
		{desc: "create: use is allowed", write: instanceWith(usersRef("dba-users")), policy: []string{useUsers}},
		{desc: "create: use on every Secret is allowed", write: instanceWith(usersRef("dba-users")), policy: []string{useAll}},

		{
			desc:   "update: an unchanged reference is not checked again",
			stored: instanceWith(usersRef("dba-users")),
			write: func() *oecorev1.Instance {
				i := instanceWith(usersRef("dba-users"))
				i.Spec.Version = "8.4"
				return i
			}(),
		},
		{desc: "update: setting a reference with read without use is refused", stored: instanceWith(nil), write: instanceWith(usersRef("dba-users")), policy: []string{readUsers}, want: useDenied},
		{desc: "update: setting a reference with use is allowed", stored: instanceWith(nil), write: instanceWith(usersRef("dba-users")), policy: []string{useUsers}},
		{desc: "update: changing the reference checks the new Secret", stored: instanceWith(usersRef("own-users")), write: instanceWith(usersRef("dba-users")), policy: []string{readUsers}, want: useDenied},

		// A patch is checked on the instance it produces.
		{desc: "patch: a patch that keeps the stored reference is not checked", stored: instanceWith(usersRef("dba-users")), patch: `{"spec":{"version":"8.4"}}`},
		{desc: "patch: restating the stored reference is not checked", stored: instanceWith(usersRef("dba-users")), patch: `{"spec":{"userSecretRef":{"name":"dba-users"}}}`},
		{desc: "patch: setting a reference with read without use is refused", stored: instanceWith(nil), patch: `{"spec":{"userSecretRef":{"name":"dba-users"}}}`, policy: []string{readUsers}, want: useDenied},
		{desc: "patch: setting a reference with use is allowed", stored: instanceWith(nil), patch: `{"spec":{"userSecretRef":{"name":"dba-users"}}}`, policy: []string{useUsers}},
		{desc: "patch: changing the reference checks the merged instance", stored: instanceWith(usersRef("own-users")), patch: `{"spec":{"userSecretRef":{"name":"dba-users"}}}`, policy: []string{readUsers}, want: useDenied},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			stored := tc.stored
			if stored == nil {
				stored = instanceWith(nil)
			}
			h, ctx := newHandler(t, stored, tc.policy...)
			var err error
			switch {
			case tc.patch != "":
				_, err = h.PatchInstance(ctx, "prod", "ns1", "db1", []byte(tc.patch))
			case tc.stored != nil:
				_, err = h.UpdateInstance(ctx, "prod", tc.write)
			default:
				_, err = h.CreateInstance(ctx, "prod", tc.write)
			}
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			assert.Equal(t, tc.want, denialCauses(t, err))
		})
	}
}
