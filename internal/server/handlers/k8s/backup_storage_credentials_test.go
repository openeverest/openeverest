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
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"github.com/percona/everest/api"
	"github.com/percona/everest/pkg/kubernetes"
)

func TestUpdateBackupStoragePreservesOmittedCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		accessKey, secretKey *string
		secretName           string
	}{
		{name: "access key only", accessKey: new("new-access"), secretName: "storage"},
		{name: "secret key only", secretKey: new("new-secret"), secretName: "storage"},
		{name: "both credentials", accessKey: new("new-access"), secretKey: new("new-secret"), secretName: "storage"},
		{name: "explicit empty access key", accessKey: new(""), secretName: "storage"},
		{name: "explicit empty secret key", secretKey: new(""), secretName: "storage"},
		{name: "referenced secret", secretKey: new("new-secret"), secretName: "custom-auth"},
		{name: "no credential change", secretName: "storage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			storage := &everestv1alpha1.BackupStorage{
				ObjectMeta: metav1.ObjectMeta{Name: "storage", Namespace: "databases"},
				Spec:       everestv1alpha1.BackupStorageSpec{CredentialsSecretName: tc.secretName, Bucket: "old-bucket"},
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: tc.secretName, Namespace: "databases", Labels: map[string]string{"owner": "backup-team"}},
				Type:       corev1.SecretTypeOpaque,
				Data:       map[string][]byte{"AWS_ACCESS_KEY_ID": []byte("old-access"), "AWS_SECRET_ACCESS_KEY": []byte("old-secret"), "other": []byte("keep")},
			}
			c := fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(storage, secret).Build()
			h := &k8sHandler{kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar()).WithKubernetesClient(c)}
			updated, err := h.UpdateBackupStorage(ctx, "databases", "storage", &api.UpdateBackupStorageParams{
				AccessKey: tc.accessKey, SecretKey: tc.secretKey, BucketName: new("new-bucket"),
			})
			require.NoError(t, err)
			require.Equal(t, "new-bucket", updated.Spec.Bucket)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(secret), secret))
			wantAccess, wantSecret := "old-access", "old-secret"
			if tc.accessKey != nil {
				wantAccess = *tc.accessKey
			}
			if tc.secretKey != nil {
				wantSecret = *tc.secretKey
			}
			// The fake client does not merge StringData into Data like the API server.
			value := func(key string) string {
				if v, ok := secret.StringData[key]; ok {
					return v
				}
				return string(secret.Data[key])
			}
			require.Equal(t, wantAccess, value("AWS_ACCESS_KEY_ID"))
			require.Equal(t, wantSecret, value("AWS_SECRET_ACCESS_KEY"))
			require.Equal(t, "keep", value("other"))
			require.Equal(t, "backup-team", secret.Labels["owner"])
		})
	}
}
