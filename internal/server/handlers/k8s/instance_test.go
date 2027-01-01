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

package k8s

import (
	"context"
	"net/http"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/events"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// TestK8s_PatchInstance pins the merge semantics. The fake client does no
// strict decoding, so fieldValidation is not observable here and is covered by
// api-tests/tests/instance.spec.ts instead.
func TestK8s_PatchInstance(t *testing.T) {
	t.Parallel()

	replicas := int32(1)
	seed := func() *oecorev1.Instance {
		return &oecorev1.Instance{
			ObjectMeta: metav1.ObjectMeta{
				Name: "db1", Namespace: "ns1",
				Annotations: map[string]string{"team.example.com/owner": "platform"},
			},
			Spec: oecorev1.InstanceSpec{
				Version: "8.0",
				Components: map[string]oecorev1.ComponentSpec{
					"engine": {Type: "mongod", Replicas: &replicas},
					"proxy":  {Type: "mongos", Version: "1.2"},
				},
			},
		}
	}

	newHandler := func() *k8sHandler {
		fakeClient := fake.NewClientBuilder().
			WithScheme(kubernetes.CreateScheme()).
			WithObjects(seed()).
			Build()
		return &k8sHandler{
			kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "ns1").WithKubernetesClient(fakeClient),
			log:           zap.NewNop().Sugar(),
		}
	}

	ctx := context.Background()

	t.Run("named member changes and the rest survives", func(t *testing.T) {
		t.Parallel()

		result, err := newHandler().PatchInstance(ctx, ServedClusterName, "ns1", "db1",
			[]byte(`{"spec":{"components":{"engine":{"replicas":5}}}}`),
		)
		require.NoError(t, err)

		require.NotNil(t, result.Spec.Components["engine"].Replicas)
		assert.Equal(t, int32(5), *result.Spec.Components["engine"].Replicas)

		// Anything the patch did not name keeps its stored value.
		assert.Equal(t, "8.0", result.Spec.Version)
		assert.Equal(t, "1.2", result.Spec.Components["proxy"].Version)
		assert.Equal(t, "mongod", result.Spec.Components["engine"].Type)
	})

	t.Run("stamps the calling actor", func(t *testing.T) {
		t.Parallel()

		userCtx := context.WithValue(context.Background(), common.UserCtxKey, &jwt.Token{ //nolint:staticcheck
			Header: map[string]any{"typ": string(session.KindSession)},
			Claims: jwt.MapClaims{"sub": "bob", "iss": session.SessionManagerClaimsIssuer},
		})
		result, err := newHandler().PatchInstance(userCtx, ServedClusterName, "ns1", "db1",
			[]byte(`{"spec":{"version":"8.1"}}`),
		)
		require.NoError(t, err)

		assert.Equal(t, "user", result.Annotations[events.AnnotationActorType])
		assert.Equal(t, "bob", result.Annotations[events.AnnotationActorID])
	})

	t.Run("no JWT leaves no empty stamp", func(t *testing.T) {
		t.Parallel()

		result, err := newHandler().PatchInstance(ctx, ServedClusterName, "ns1", "db1",
			[]byte(`{"spec":{"version":"8.1"}}`),
		)
		require.NoError(t, err)

		assert.NotContains(t, result.Annotations, events.AnnotationActorType)
	})

	t.Run("a single annotation can be removed through the stamp merge", func(t *testing.T) {
		t.Parallel()

		userCtx := context.WithValue(context.Background(), common.UserCtxKey, &jwt.Token{ //nolint:staticcheck
			Header: map[string]any{"typ": string(session.KindSession)},
			Claims: jwt.MapClaims{"sub": "bob", "iss": session.SessionManagerClaimsIssuer},
		})
		result, err := newHandler().PatchInstance(userCtx, ServedClusterName, "ns1", "db1",
			[]byte(`{"metadata":{"annotations":{"team.example.com/owner":null}}}`),
		)
		require.NoError(t, err)

		assert.NotContains(t, result.Annotations, "team.example.com/owner")
		assert.Equal(t, "bob", result.Annotations[events.AnnotationActorID])
	})

	t.Run("null removes a member", func(t *testing.T) {
		t.Parallel()

		result, err := newHandler().PatchInstance(ctx, ServedClusterName, "ns1", "db1",
			[]byte(`{"spec":{"components":{"engine":{"replicas":null}}}}`),
		)
		require.NoError(t, err)

		assert.Nil(t, result.Spec.Components["engine"].Replicas)
		assert.Equal(t, "mongod", result.Spec.Components["engine"].Type)
	})
}

// TestK8s_DeleteInstance pins the guard against changing the deletion policy
// of an Instance whose deletion has started. Every Instance carries a
// finalizer so the fake client keeps it after the delete and the stored
// policy stays observable.
func TestK8s_DeleteInstance(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		terminating bool
		requested   api.DeleteInstanceParamsDeletionPolicy
		wantStatus  int
		wantPolicy  oecorev1.InstanceDeletionPolicy
	}{
		{
			name:       "live instance takes the requested policy before deletion",
			requested:  api.DeleteInstanceParamsDeletionPolicyOrphan,
			wantPolicy: oecorev1.InstanceDeletionPolicyOrphan,
		},
		{
			name:        "terminating instance accepts its current policy again",
			terminating: true,
			requested:   api.DeleteInstanceParamsDeletionPolicyCascade,
			wantPolicy:  oecorev1.InstanceDeletionPolicyCascade,
		},
		{
			name:        "terminating instance refuses a different policy with 409",
			terminating: true,
			requested:   api.DeleteInstanceParamsDeletionPolicyOrphan,
			wantStatus:  http.StatusConflict,
			wantPolicy:  oecorev1.InstanceDeletionPolicyCascade,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			inst := &oecorev1.Instance{
				ObjectMeta: metav1.ObjectMeta{
					Name: "db1", Namespace: "ns1",
					Finalizers: []string{"test-finalizer"},
				},
				Spec: oecorev1.InstanceSpec{DeletionPolicy: oecorev1.InstanceDeletionPolicyCascade},
			}
			if tt.terminating {
				inst.DeletionTimestamp = new(metav1.Now())
			}
			fakeClient := fake.NewClientBuilder().
				WithScheme(kubernetes.CreateScheme()).
				WithObjects(inst).
				Build()
			h := &k8sHandler{
				kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "ns1").WithKubernetesClient(fakeClient),
				log:           zap.NewNop().Sugar(),
			}
			ctx := context.Background()

			err := h.DeleteInstance(ctx, ServedClusterName, "ns1", "db1",
				&api.DeleteInstanceParams{DeletionPolicy: new(tt.requested)},
			)
			if tt.wantStatus != 0 {
				var httpErr *echo.HTTPError
				require.ErrorAs(t, err, &httpErr)
				require.Equal(t, tt.wantStatus, httpErr.Code)
				assert.Contains(t, httpErr.Message, `cannot change deletion policy to "Orphan"`)
				assert.Contains(t, httpErr.Message, `already terminating with policy "Cascade"`)
			} else {
				require.NoError(t, err)
			}

			stored, err := h.kubeConnector.GetInstance(ctx, types.NamespacedName{Namespace: "ns1", Name: "db1"})
			require.NoError(t, err)
			assert.Equal(t, tt.wantPolicy, stored.Spec.DeletionPolicy)
			assert.False(t, stored.GetDeletionTimestamp().IsZero(), "deletion must have started")
		})
	}
}
