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

package server

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/rest"
	certutil "k8s.io/client-go/util/cert"

	"github.com/openeverest/openeverest/v2/internal/config"
)

// fakeKubeAPI answers the TokenReviews and SubjectAccessReviews of the
// metrics filter: the tokens scraper and limited authenticate as users of
// those names, and only scraper may get /metrics.
func fakeKubeAPI(t *testing.T) *rest.Config {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /apis/authentication.k8s.io/v1/tokenreviews", func(w http.ResponseWriter, r *http.Request) {
		var review authenticationv1.TokenReview
		if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch review.Spec.Token {
		case "scraper", "limited":
			review.Status = authenticationv1.TokenReviewStatus{Authenticated: true, User: authenticationv1.UserInfo{Username: review.Spec.Token}}
		}
		review.APIVersion, review.Kind = "authentication.k8s.io/v1", "TokenReview"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(review)
	})
	mux.HandleFunc("POST /apis/authorization.k8s.io/v1/subjectaccessreviews", func(w http.ResponseWriter, r *http.Request) {
		var review authorizationv1.SubjectAccessReview
		if err := json.NewDecoder(r.Body).Decode(&review); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		attrs := review.Spec.NonResourceAttributes
		review.Status.Allowed = review.Spec.User == "scraper" && attrs != nil && attrs.Path == "/metrics" && attrs.Verb == "get"
		review.APIVersion, review.Kind = "authorization.k8s.io/v1", "SubjectAccessReview"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(review)
	})
	api := httptest.NewTLSServer(mux)
	t.Cleanup(api.Close)
	return &rest.Config{Host: api.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}}
}

// startMetricsServer starts the metrics server c configures, and returns
// its address.
func startMetricsServer(t *testing.T, c *config.EverestConfig) string {
	t.Helper()
	m := newAPIMetrics()
	s, err := newMetricsServer(c, m.handler(), fakeKubeAPI(t), zap.NewNop().Sugar())
	require.NoError(t, err)
	require.NotNil(t, s)
	listener, err := s.listen(t.Context())
	require.NoError(t, err)
	go s.server.Serve(listener)            //nolint:errcheck // stopped by the cleanup
	t.Cleanup(func() { s.server.Close() }) //nolint:errcheck,gosec // a test server
	return listener.Addr().String()
}

// scrape gets the metrics at addr with token, if any, through client.
func scrape(t *testing.T, client *http.Client, url, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	require.NoError(t, err)
	defer res.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return res.StatusCode, string(body)
}

func TestMetricsServer_Secure(t *testing.T) {
	t.Parallel()

	addr := startMetricsServer(t, &config.EverestConfig{MetricsBindAddress: "127.0.0.1:0", MetricsSecure: true})
	// The certificate is self-signed.
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // a self-signed test certificate

	tests := []struct {
		name     string
		token    string
		wantCode int
	}{
		{name: "an anonymous scrape", wantCode: http.StatusUnauthorized},
		// controller-runtime's filter answers a token the Kubernetes API
		// rejects with 500, as for the controller's metrics: refused all
		// the same.
		{name: "a token the Kubernetes API does not authenticate", token: "stolen", wantCode: http.StatusInternalServerError},
		{name: "a caller not allowed to get /metrics", token: "limited", wantCode: http.StatusForbidden},
		{name: "a scraper allowed to get /metrics", token: "scraper", wantCode: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			code, body := scrape(t, client, "https://"+addr+"/metrics", tt.token)
			assert.Equal(t, tt.wantCode, code, body)
			if tt.wantCode == http.StatusOK {
				assert.Contains(t, body, "openeverest_rbac_reviews_in_flight 0")
			} else {
				assert.NotContains(t, body, "openeverest_")
			}
		})
	}

	t.Run("plain HTTP is refused", func(t *testing.T) {
		t.Parallel()
		code, _ := scrape(t, http.DefaultClient, "http://"+addr+"/metrics", "scraper")
		assert.Equal(t, http.StatusBadRequest, code)
	})
}

func TestMetricsServer_SecureWithCertificate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cert, key, err := certutil.GenerateSelfSignedCertKey("localhost", []net.IP{{127, 0, 0, 1}}, nil)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cert.pem"), cert, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "key.pem"), key, 0o600))

	addr := startMetricsServer(t, &config.EverestConfig{
		MetricsBindAddress: "127.0.0.1:0", MetricsSecure: true,
		MetricsCertPath: dir, MetricsCertName: "cert.pem", MetricsCertKey: "key.pem",
	})
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(cert))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}

	code, body := scrape(t, client, "https://"+addr+"/metrics", "scraper")
	assert.Equal(t, http.StatusOK, code, body)
}

func TestMetricsServer_Plain(t *testing.T) {
	t.Parallel()

	addr := startMetricsServer(t, &config.EverestConfig{MetricsBindAddress: "127.0.0.1:0", MetricsSecure: false})
	code, body := scrape(t, http.DefaultClient, "http://"+addr+"/metrics", "")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "openeverest_rbac_reviews_in_flight 0")
}

func TestMetricsServer_Disabled(t *testing.T) {
	t.Parallel()

	for _, addr := range []string{"", "0"} {
		s, err := newMetricsServer(&config.EverestConfig{MetricsBindAddress: addr, MetricsSecure: true}, newAPIMetrics().handler(), &rest.Config{}, zap.NewNop().Sugar())
		require.NoError(t, err)
		assert.Nil(t, s, "METRICS_BIND_ADDRESS=%q", addr)
	}
}
