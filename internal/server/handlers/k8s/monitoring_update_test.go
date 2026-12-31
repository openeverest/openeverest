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
	"net/http"
	"net/http/httptest"
	"sync/atomic"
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

func isolatePMMHTTPClient(t *testing.T) {
	t.Helper()
	previous := http.DefaultClient
	http.DefaultClient = &http.Client{}
	t.Cleanup(func() { http.DefaultClient = previous })
}

func newMonitoringUpdateHandler(url string, verifyTLS *bool) *k8sHandler {
	meta := metav1.ObjectMeta{Name: "pmm", Namespace: "databases"}
	c := fake.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(
		&everestv1alpha1.MonitoringConfig{ObjectMeta: meta, Spec: everestv1alpha1.MonitoringConfigSpec{
			PMM: everestv1alpha1.PMMConfig{URL: url}, VerifyTLS: verifyTLS, CredentialsSecretName: "pmm",
		}},
		&corev1.Secret{ObjectMeta: meta, Data: map[string][]byte{"apiKey": []byte("old-key")}},
	).Build()
	return &k8sHandler{kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar()).WithKubernetesClient(c)}
}

func pmmUpdateResponse(w http.ResponseWriter, r *http.Request) {
	user, password, ok := r.BasicAuth()
	if !ok || user != "admin" || password != "password" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/version":
		_, _ = w.Write([]byte(`{"version":"2.44.0"}`))
	case "/graph/api/auth/keys":
		_, _ = w.Write([]byte(`{"key":"replacement-key"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

//nolint:paralleltest // The PMM SDK mutates http.DefaultClient.
func TestUpdateMonitoringInstanceUsesNewEndpoint(t *testing.T) {
	isolatePMMHTTPClient(t)
	var oldCalls, newCalls atomic.Int32
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		oldCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer oldServer.Close()
	newServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newCalls.Add(1)
		pmmUpdateResponse(w, r)
	}))
	defer newServer.Close()
	h := newMonitoringUpdateHandler(oldServer.URL, new(true))
	result, err := h.UpdateMonitoringInstance(t.Context(), "databases", "pmm", &api.UpdateMonitoringInstanceJSONRequestBody{
		Url: newServer.URL, Pmm: &api.PMMMonitoringInstanceSpec{User: "admin", Password: "password"},
	})
	require.NoError(t, err)
	require.Equal(t, newServer.URL, result.Spec.PMM.URL)
	require.Zero(t, oldCalls.Load())
	require.EqualValues(t, 2, newCalls.Load())
	secret, secretErr := h.kubeConnector.GetSecret(t.Context(), client.ObjectKey{Namespace: "databases", Name: "pmm"})
	require.NoError(t, secretErr)
	require.Equal(t, "replacement-key", secret.StringData["apiKey"])
}
