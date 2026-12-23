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

package providers_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

func TestLoadIndexFromFile(t *testing.T) {
	t.Parallel()

	idx := loadIndex(t)
	assert.Equal(t, indexFixture, idx.Source)
	assert.Equal(t, "openeverest-official", idx.Metadata.CatalogID)
	assert.Len(t, idx.Extensions, 5)

	_, err := providers.LoadIndex(t.Context(), "testdata/missing.json", nil)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestHTTPIndex(t *testing.T) {
	t.Parallel()

	fixture, err := os.ReadFile(indexFixture)
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture)
	})
	mux.HandleFunc("/other.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"apiVersion": "v1", "kind": "ConfigMap"}`))
	})
	mux.HandleFunc("/broken.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"apiVersion": `))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	idx, err := providers.LoadIndex(t.Context(), srv.URL+"/index.json", srv.Client())
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/index.json", idx.Source)
	assert.Len(t, idx.Extensions, 5)

	idx, err = providers.HTTPIndex{URL: srv.URL + "/index.json"}.Index(t.Context())
	require.NoError(t, err, "the default client")
	assert.Len(t, idx.Extensions, 5)

	tests := map[string]string{
		"/missing.json": "404 Not Found",
		"/other.json":   "is a v1 ConfigMap, not a hub.openeverest.io/v1 ExtensionIndex",
		"/broken.json":  "parse the index from " + srv.URL + "/broken.json",
	}
	for path, want := range tests {
		_, err := providers.LoadIndex(t.Context(), srv.URL+path, srv.Client())
		require.ErrorContains(t, err, want, path)
	}
}

func TestHTTPIndexRetriesAGatewayTimeout(t *testing.T) {
	t.Parallel()
	fixture, err := os.ReadFile(indexFixture)
	require.NoError(t, err)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		switch {
		case r.URL.Path != "/index.json":
			http.NotFound(w, r)
		case n <= 2:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusGatewayTimeout)
		default:
			_, _ = w.Write(fixture)
		}
	}))
	t.Cleanup(srv.Close)

	idx, err := providers.LoadIndex(t.Context(), srv.URL+"/index.json", srv.Client())
	require.NoError(t, err)
	assert.Len(t, idx.Extensions, 5)
	assert.Equal(t, int32(3), requests.Load())

	_, err = providers.LoadIndex(t.Context(), srv.URL+"/missing.json", srv.Client())
	require.ErrorContains(t, err, "404 Not Found")
	assert.Equal(t, int32(4), requests.Load(), "a 404 isn't retried")
}

func TestParseIndexIgnoresWhatItDoesNotRead(t *testing.T) {
	t.Parallel()

	idx, err := providers.ParseIndex([]byte(`{
		"apiVersion": "hub.openeverest.io/v1",
		"kind": "ExtensionIndex",
		"metadata": {"generatedAt": "2026-12-13T05:45:06Z", "schemaVersion": "v2"},
		"extensions": [{"name": "x", "type": "plugin", "plugin": {"something": "new"}}]
	}`), "inline",
	)
	require.NoError(t, err)
	assert.Equal(t, "inline", idx.Source)
	assert.Equal(t, []providers.IndexExtension{{Name: "x", Type: "plugin"}}, idx.Extensions)
}
