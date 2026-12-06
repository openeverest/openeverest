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

package validation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"github.com/percona/everest/api"
	"github.com/percona/everest/internal/server/handlers/k8s"
	"github.com/percona/everest/pkg/kubernetes"
)

func TestUpdateBackupStoragePreservesPathStyle(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		stored    *bool
		requested *bool
		succeeds  bool
	}{
		{"omitted preserves enabled", new(true), nil, true},
		{"explicit enable overrides disabled", new(false), new(true), true},
		{"explicit disable overrides enabled", new(true), new(false), false},
		{"omitted preserves disabled", new(false), nil, false},
		{"omitted preserves default", nil, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/backups") {
					http.Error(w, "path-style addressing required", http.StatusBadRequest)
					return
				}
				if r.URL.Query().Get("list-type") != "" {
					w.Header().Set("Content-Type", "application/xml")
					_, _ = w.Write([]byte(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>backups</Name><KeyCount>0</KeyCount><IsTruncated>false</IsTruncated></ListBucketResult>`))
				}
			}))
			defer server.Close()
			endpoint := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
			storage := &everestv1alpha1.BackupStorage{
				ObjectMeta: metav1.ObjectMeta{Name: "storage", Namespace: "test"},
				Spec: everestv1alpha1.BackupStorageSpec{
					Type:   everestv1alpha1.BackupStorageType(api.BackupStorageTypeS3),
					Bucket: "backups", Region: "us-east-1", EndpointURL: endpoint,
					CredentialsSecretName: "credentials", ForcePathStyle: test.stored,
				},
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "credentials", Namespace: "test"},
				Data:       map[string][]byte{"AWS_ACCESS_KEY_ID": []byte("test-access"), "AWS_SECRET_ACCESS_KEY": []byte("test-secret")},
			}
			client := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(storage, secret).Build()
			connector := kubernetes.NewEmpty(zap.NewNop().Sugar()).WithKubernetesClient(client)
			handler := New(zap.NewNop().Sugar(), connector)
			handler.SetNext(k8s.New(zap.NewNop().Sugar(), connector, ""))
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, err := handler.UpdateBackupStorage(ctx, "test", "storage", &api.UpdateBackupStorageParams{
				Description: new("updated description"), ForcePathStyle: test.requested,
			})
			if test.succeeds {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			updated := &everestv1alpha1.BackupStorage{}
			require.NoError(t, client.Get(t.Context(), types.NamespacedName{Namespace: "test", Name: "storage"}, updated))
			if test.succeeds {
				require.Equal(t, "updated description", updated.Spec.Description)
				require.Equal(t, new(true), updated.Spec.ForcePathStyle)
			} else {
				require.Empty(t, updated.Spec.Description)
				require.Equal(t, test.stored, updated.Spec.ForcePathStyle)
			}
		})
	}
}
