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

package v1test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/registry"
)

// ChartRegistry serves archive, a Helm chart, as repo:tag from a minimal OCI
// distribution API, over plain HTTP, and returns the digest of its manifest
// and a count of the requests for it.
func ChartRegistry(t *testing.T, repo, tag string, archive []byte) (*httptest.Server, string, *atomic.Int64) {
	t.Helper()

	config := []byte(`{"apiVersion":"v2","name":"` + path.Base(repo) + `","version":"` + tag + `"}`)
	descriptor := func(mediaType string, data []byte) map[string]any {
		return map[string]any{"mediaType": mediaType, "digest": digestOf(data), "size": len(data)}
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config":        descriptor(registry.ConfigMediaType, config),
		"layers":        []any{descriptor(registry.ChartLayerMediaType, archive)},
	})
	require.NoError(t, err)
	manifestDigest := digestOf(manifest)
	blobs := map[string][]byte{digestOf(config): config, digestOf(archive): archive}

	serve := func(w http.ResponseWriter, r *http.Request, mediaType string, data []byte) {
		w.Header().Set("Content-Type", mediaType)
		w.Header().Set("Docker-Content-Digest", digestOf(data))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	}
	prefix := "/v2/" + repo + "/"
	var pulls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/v2/":
			w.WriteHeader(http.StatusOK)
		case p == prefix+"manifests/"+tag, p == prefix+"manifests/"+manifestDigest:
			pulls.Add(1)
			serve(w, r, "application/vnd.oci.image.manifest.v1+json", manifest)
		case strings.HasPrefix(p, prefix+"blobs/"):
			blob, ok := blobs[strings.TrimPrefix(p, prefix+"blobs/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			serve(w, r, "application/octet-stream", blob)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, manifestDigest, &pulls
}

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
