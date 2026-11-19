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
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	extensionsv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

const (
	annotationStorageClassDefault      = "storageclass.kubernetes.io/is-default-class"
	annotationStorageClassDefaultValue = "true"
)

func TestK8s_StorageClasses(t *testing.T) {
	t.Parallel()

	reclaimPolicy := corev1.PersistentVolumeReclaimRetain
	bindingMode := storagev1.VolumeBindingWaitForFirstConsumer
	standard := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "standard",
			Annotations: map[string]string{annotationStorageClassDefault: annotationStorageClassDefaultValue},
		},
		Provisioner:          "ebs.csi.aws.com",
		Parameters:           map[string]string{"type": "gp3"},
		ReclaimPolicy:        &reclaimPolicy,
		AllowVolumeExpansion: new(true),
		VolumeBindingMode:    &bindingMode,
	}

	t.Run("uses selected cluster and rejects unregistered clusters", func(t *testing.T) {
		t.Parallel()

		remoteClass := &storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{Name: "spoke-storage"},
		}
		connection := &extensionsv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "spoke", ResourceVersion: "10"},
			Spec: extensionsv1alpha1.ClusterConnectionSpec{
				Endpoint: "https://agent.example.test",
				CredentialsSecretRef: common.NamespacedObjectRef{
					Namespace: "everest-system",
					Name:      "spoke-credentials",
				},
			},
		}
		credentials := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       "everest-system",
				Name:            "spoke-credentials",
				ResourceVersion: "11",
			},
			Data: map[string][]byte{"token": []byte("test-token")},
		}
		localClient := fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).
			WithObjects(connection, credentials).Build()
		remoteClient := fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).
			WithObjects(remoteClass).Build()
		h := &k8sHandler{
			clusterName:   "local",
			kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "everest-system").WithKubernetesClient(localClient),
			remoteConnectors: map[string]cachedConnector{
				"spoke": {
					resourceVersion: "10:11",
					connector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "everest-system").
						WithKubernetesClient(remoteClient),
				},
			},
		}

		list, err := h.ListStorageClasses(t.Context(), "spoke")
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		require.Equal(t, "spoke-storage", list.Items[0].Name)

		got, err := h.GetStorageClass(t.Context(), "spoke", "spoke-storage")
		require.NoError(t, err)
		require.Equal(t, "spoke-storage", got.Name)

		localList, err := h.ListStorageClasses(t.Context(), "local")
		require.NoError(t, err)
		require.Empty(t, localList.Items)

		_, err = h.ListStorageClasses(t.Context(), "unregistered")
		require.ErrorContains(t, err, `cluster "unregistered" is not registered`)
		_, err = h.GetStorageClass(t.Context(), "unregistered", "spoke-storage")
		require.ErrorContains(t, err, `cluster "unregistered" is not registered`)
	})
	local := &storagev1.StorageClass{
		ObjectMeta:  metav1.ObjectMeta{Name: "local-path"},
		Provisioner: "rancher.io/local-path",
	}
	h := &k8sHandler{
		kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "ns1").WithKubernetesClient(
			fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(standard, local).Build(),
		),
		log: zap.NewNop().Sugar(),
	}

	t.Run("list returns every storage class as stored", func(t *testing.T) {
		t.Parallel()

		list, err := h.ListStorageClasses(context.Background(), "prod")
		require.NoError(t, err)
		require.Len(t, list.Items, 2)
		byName := make(map[string]storagev1.StorageClass, len(list.Items))
		for _, sc := range list.Items {
			byName[sc.Name] = sc
		}
		require.Contains(t, byName, "standard")
		require.Contains(t, byName, "local-path")
		got := byName["standard"]
		assert.Equal(t, standard.Provisioner, got.Provisioner)
		assert.Equal(t, standard.Parameters, got.Parameters)
		assert.Equal(t, standard.ReclaimPolicy, got.ReclaimPolicy)
		assert.Equal(t, standard.AllowVolumeExpansion, got.AllowVolumeExpansion)
		assert.Equal(t, standard.VolumeBindingMode, got.VolumeBindingMode)
		assert.Equal(t, standard.Annotations, got.Annotations)
	})

	t.Run("get returns the named storage class", func(t *testing.T) {
		t.Parallel()

		got, err := h.GetStorageClass(context.Background(), "prod", "local-path")
		require.NoError(t, err)
		assert.Equal(t, "local-path", got.Name)
		assert.Equal(t, "rancher.io/local-path", got.Provisioner)
	})

	t.Run("get of a missing storage class is not found", func(t *testing.T) {
		t.Parallel()

		_, err := h.GetStorageClass(context.Background(), "prod", "does-not-exist")
		require.Error(t, err)
		assert.True(t, k8serrors.IsNotFound(err))
	})
}
