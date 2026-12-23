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

package framework

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDownloadRetriesAGatewayTimeout(t *testing.T) {
	t.Parallel()
	const binary = "everestctl"
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		switch {
		case r.URL.Path != "/everestctl":
			http.NotFound(w, r)
		case n <= 2:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			_, _ = w.Write([]byte(binary))
		}
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256([]byte(binary))
	dir := t.TempDir()
	path := filepath.Join(dir, "everestctl")

	require.NoError(t, download(t.Context(), srv.URL+"/everestctl", dir, path, hex.EncodeToString(sum[:])))
	data, err := os.ReadFile(path) //nolint:gosec // the test's file.
	require.NoError(t, err)
	assert.Equal(t, binary, string(data))
	assert.Equal(t, int32(3), requests.Load())

	err = download(t.Context(), srv.URL+"/missing", dir, path, "")
	require.EqualError(t, err, "GET "+srv.URL+"/missing: 404 Not Found")
	assert.Equal(t, int32(4), requests.Load(), "a 404 isn't retried")
}

func TestHelmFetchFailed(t *testing.T) {
	t.Parallel()
	const repo = "https://openeverest.github.io/helm-charts/"
	tests := map[string]bool{
		`Error: looks like "` + repo + `" is not a valid chart repository or cannot be reached: ` +
			`failed to fetch ` + repo + `index.yaml : 504 Gateway Timeout`: true,
		`Error: failed to fetch https://github.com/openeverest/helm-charts/releases/download/everest-1.17.1/everest-1.17.1.tgz : ` +
			`502 Bad Gateway`: true,
		`Error: failed to fetch ` + repo + `index.yaml : 429 Too Many Requests`: true,
		`Error: looks like "` + repo + `" is not a valid chart repository or cannot be reached: ` +
			`Get "` + repo + `index.yaml": read tcp 10.1.0.4:41234->185.199.108.153:443: read: connection reset by peer`: true,
		`Error: Get "https://github.com/openeverest/helm-charts/releases/download/everest-1.17.1/everest-1.17.1.tgz": ` +
			`net/http: TLS handshake timeout`: true,
		`Error: failed to fetch ` + repo + `index.yaml : 404 Not Found`:                      false,
		`Error: chart "everest" version "9.9.9" not found in ` + repo + ` repository`:        false,
		`Error: UPGRADE FAILED: another operation (install/upgrade/rollback) is in progress`: false,
		`Error: INSTALLATION FAILED: Get "https://0.0.0.0:6443/api/v1/namespaces/everest-system": ` +
			`dial tcp 0.0.0.0:6443: connect: connection refused`: false,
	}
	for msg, want := range tests {
		assert.Equal(t, want, HelmFetchFailed(errors.New("helm upgrade --install: exit status 1: "+msg)), msg)
	}
	assert.False(t, HelmFetchFailed(nil))
}
