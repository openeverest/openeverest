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

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"github.com/percona/everest/pkg/kubernetes"
)

func TestDeleteMonitoringInstance(t *testing.T) {
	t.Parallel()
	secretErr := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "pmm", nil)
	configErr := apierrors.NewForbidden(schema.GroupResource{Resource: "monitoringconfigs"}, "pmm", nil)
	for _, tc := range []struct {
		name          string
		missingSecret bool
		secretErr     error
		configErr     error
		wantErr       error
	}{
		{name: "deletes configuration and secret"},
		{name: "secret already deleted", missingSecret: true},
		{name: "secret deletion forbidden", secretErr: secretErr, wantErr: secretErr},
		{name: "configuration deletion forbidden", configErr: configErr, wantErr: configErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			meta := metav1.ObjectMeta{Name: "pmm", Namespace: "databases"}
			objects := []client.Object{&everestv1alpha1.MonitoringConfig{ObjectMeta: meta}}
			if !tc.missingSecret {
				objects = append(objects, &corev1.Secret{ObjectMeta: meta})
			}
			c := fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(objects...).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					switch obj.(type) {
					case *corev1.Secret:
						if tc.secretErr != nil {
							return tc.secretErr
						}
					case *everestv1alpha1.MonitoringConfig:
						if tc.configErr != nil {
							return tc.configErr
						}
					}
					return c.Delete(ctx, obj, opts...)
				},
			}).Build()
			connector := kubernetes.NewEmpty(zap.NewNop().Sugar()).WithKubernetesClient(c)
			h := &k8sHandler{kubeConnector: connector}
			err := h.DeleteMonitoringInstance(t.Context(), meta.Namespace, meta.Name)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			key := client.ObjectKey{Namespace: meta.Namespace, Name: meta.Name}
			err = c.Get(t.Context(), key, &everestv1alpha1.MonitoringConfig{})
			if tc.configErr != nil {
				require.NoError(t, err)
			} else {
				require.True(t, apierrors.IsNotFound(err))
			}
			err = c.Get(t.Context(), key, &corev1.Secret{})
			if !tc.missingSecret && (tc.configErr != nil || tc.secretErr != nil) {
				require.NoError(t, err)
			} else {
				require.True(t, apierrors.IsNotFound(err))
			}
		})
	}
}
