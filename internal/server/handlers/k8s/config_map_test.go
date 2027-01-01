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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

func TestCreateConfigMap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	namespace := "test-namespace"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	tests := []struct {
		name   string
		labels map[string]string
	}{
		{
			name: "configmap with provider and definition labels",
			labels: map[string]string{
				common.OpenEverestProviderLabel:   "test-provider",
				common.OpenEverestDefinitionLabel: "database-credentials",
			},
		},
		{
			name: "configmap without labels",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
			handler := &k8sHandler{
				kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(fakeClient),
				log:           zap.NewNop().Sugar(),
			}

			configMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-configmap",
					Namespace: "other-namespace",
					Labels:    tt.labels,
				},
				Data: map[string]string{"key": "value"},
			}

			result, err := handler.CreateConfigMap(ctx, ServedClusterName, namespace, configMap)
			require.NoError(t, err)
			require.NotNil(t, result)

			assert.Equal(t, "true", result.Labels[common.OpenEverestManagedLabel])
			assert.Equal(t, namespace, result.Namespace)
			for key, value := range tt.labels {
				assert.Equal(t, value, result.Labels[key])
			}

			stored := &corev1.ConfigMap{}
			require.NoError(t, fakeClient.Get(ctx, ctrlclient.ObjectKey{Namespace: namespace, Name: "test-configmap"}, stored))
			assert.Equal(t, "true", stored.Labels[common.OpenEverestManagedLabel])
			assert.Equal(t, namespace, stored.Namespace)
			assert.Equal(t, map[string]string{"key": "value"}, stored.Data)
			for key, value := range tt.labels {
				assert.Equal(t, value, stored.Labels[key])
			}
		})
	}
}

func TestListConfigMaps(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	namespace := "test-namespace"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	configMaps := []corev1.ConfigMap{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "provider-definition",
				Namespace: namespace,
				Labels: map[string]string{
					common.OpenEverestManagedLabel:    "true",
					common.OpenEverestProviderLabel:   "test-provider",
					common.OpenEverestDefinitionLabel: "database-credentials",
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "provider-only",
				Namespace: namespace,
				Labels: map[string]string{
					common.OpenEverestManagedLabel:    "true",
					common.OpenEverestProviderLabel:   "test-provider",
					common.OpenEverestDefinitionLabel: "other-definition",
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "definition-only",
				Namespace: namespace,
				Labels: map[string]string{
					common.OpenEverestManagedLabel:    "true",
					common.OpenEverestProviderLabel:   "other-provider",
					common.OpenEverestDefinitionLabel: "database-credentials",
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "unmanaged",
				Namespace: namespace,
				Labels: map[string]string{
					common.OpenEverestProviderLabel:   "test-provider",
					common.OpenEverestDefinitionLabel: "database-credentials",
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "other-namespace",
				Namespace: "other-namespace",
				Labels: map[string]string{
					common.OpenEverestManagedLabel:    "true",
					common.OpenEverestProviderLabel:   "test-provider",
					common.OpenEverestDefinitionLabel: "database-credentials",
				},
			},
		},
	}

	builder := fake.NewClientBuilder().WithScheme(scheme)
	for i := range configMaps {
		builder = builder.WithObjects(&configMaps[i])
	}
	fakeClient := builder.Build()

	handler := &k8sHandler{
		kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(fakeClient),
		log:           zap.NewNop().Sugar(),
	}

	tests := []struct {
		name       string
		provider   string
		definition string
		want       []string
	}{
		{
			name: "no filter lists managed configmaps in the namespace",
			want: []string{"definition-only", "provider-definition", "provider-only"},
		},
		{
			name:     "by provider",
			provider: "test-provider",
			want:     []string{"provider-definition", "provider-only"},
		},
		{
			name:       "by definition",
			definition: "database-credentials",
			want:       []string{"definition-only", "provider-definition"},
		},
		{
			name:       "by provider and definition",
			provider:   "test-provider",
			definition: "database-credentials",
			want:       []string{"provider-definition"},
		},
		{
			name:     "no matching provider",
			provider: "missing-provider",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := handler.ListConfigMaps(ctx, ServedClusterName, namespace, tt.provider, tt.definition)
			require.NoError(t, err)

			names := make([]string, 0, len(result.Items))
			for _, item := range result.Items {
				names = append(names, item.Name)
			}
			assert.ElementsMatch(t, tt.want, names)
		})
	}
}

func TestGetConfigMap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	namespace := "test-namespace"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	tests := []struct {
		name          string
		configMap     *corev1.ConfigMap
		expectedError error
		notFound      bool
	}{
		{
			name: "managed configmap",
			configMap: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "managed",
					Namespace: namespace,
					Labels: map[string]string{
						common.OpenEverestManagedLabel: "true",
					},
				},
			},
		},
		{
			name: "configmap without managed label",
			configMap: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "unmanaged",
					Namespace: namespace,
				},
			},
			expectedError: ErrNotFound,
		},
		{
			name: "configmap with managed label set to false",
			configMap: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "not-managed",
					Namespace: namespace,
					Labels: map[string]string{
						common.OpenEverestManagedLabel: "false",
					},
				},
			},
			expectedError: ErrNotFound,
		},
		{
			name:     "missing configmap",
			notFound: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			builder := fake.NewClientBuilder().WithScheme(scheme)
			if tt.configMap != nil {
				builder = builder.WithObjects(tt.configMap)
			}
			fakeClient := builder.Build()
			handler := &k8sHandler{
				kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(fakeClient),
				log:           zap.NewNop().Sugar(),
			}

			name := "missing"
			if tt.configMap != nil {
				name = tt.configMap.Name
			}
			result, err := handler.GetConfigMap(ctx, ServedClusterName, namespace, name)

			if tt.notFound {
				require.True(t, k8serrors.IsNotFound(err), "expected Kubernetes NotFound, got %v", err)
				assert.Nil(t, result)

				return
			}
			if tt.expectedError != nil {
				require.ErrorIs(t, err, tt.expectedError)
				assert.Nil(t, result)

				return
			}

			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, tt.configMap.Name, result.Name)
		})
	}
}

func TestDeleteConfigMap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	namespace := "test-namespace"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	tests := []struct {
		name          string
		configMap     *corev1.ConfigMap
		expectedError error
		notFound      bool
	}{
		{
			name: "managed configmap",
			configMap: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "managed",
					Namespace: namespace,
					Labels: map[string]string{
						common.OpenEverestManagedLabel: "true",
					},
				},
			},
		},
		{
			name: "configmap without managed label",
			configMap: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "unmanaged",
					Namespace: namespace,
				},
			},
			expectedError: ErrNotFound,
		},
		{
			name:     "missing configmap",
			notFound: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			builder := fake.NewClientBuilder().WithScheme(scheme)
			if tt.configMap != nil {
				builder = builder.WithObjects(tt.configMap)
			}
			fakeClient := builder.Build()
			handler := &k8sHandler{
				kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(fakeClient),
				log:           zap.NewNop().Sugar(),
			}

			name := "missing"
			if tt.configMap != nil {
				name = tt.configMap.Name
			}
			err := handler.DeleteConfigMap(ctx, ServedClusterName, namespace, name)

			if tt.notFound {
				require.True(t, k8serrors.IsNotFound(err), "expected Kubernetes NotFound, got %v", err)

				return
			}
			if tt.expectedError != nil {
				require.ErrorIs(t, err, tt.expectedError)
				stored := &corev1.ConfigMap{}
				require.NoError(t, fakeClient.Get(ctx, ctrlclient.ObjectKey{Namespace: namespace, Name: name}, stored))

				return
			}

			require.NoError(t, err)
			stored := &corev1.ConfigMap{}
			err = fakeClient.Get(ctx, ctrlclient.ObjectKey{Namespace: namespace, Name: name}, stored)
			require.True(t, k8serrors.IsNotFound(err), "expected deleted ConfigMap to be gone, got %v", err)
		})
	}
}
