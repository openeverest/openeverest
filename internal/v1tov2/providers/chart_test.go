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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/registry"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/netretry"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

const psmdbDigest = "sha256:633e6333b4a78b603461642f913075ca858474eea5abb9270f8869fcddb488eb"

func TestDirCharts(t *testing.T) {
	t.Parallel()

	charts := providers.DirCharts{Dir: chartsFixture}
	ch, err := charts.Chart(t.Context(), psmdbRef, "0.6.1", psmdbDigest)
	require.NoError(t, err)
	assert.Equal(t, "0.6.1", ch.Metadata.Version)

	_, err = charts.Chart(t.Context(), psmdbRef, "0.1.0", "")
	require.ErrorContains(t, err, "no chart "+psmdbRef+" 0.1.0 in "+chartsFixture)

	// helm pull saves <name>-<version>.tgz.
	dir := t.TempDir()
	archive := chartArchive(t, filepath.Join(chartsFixture, "provider-percona-server-mongodb-0.6.1"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "provider-percona-server-mongodb-0.6.1.tgz"), archive, 0o600))
	ch, err = providers.DirCharts{Dir: dir}.Chart(t.Context(), psmdbRef, "0.6.1", "")
	require.NoError(t, err)
	assert.Len(t, ch.Dependencies(), 1)
}

func TestOCICharts(t *testing.T) {
	t.Parallel()

	archive := chartArchive(t, filepath.Join(chartsFixture, "provider-percona-server-mongodb-0.6.1"))
	reg, manifestDigest, _ := newRegistry(t, "charts/provider-percona-server-mongodb", "0.6.1", archive)
	ref := "oci://" + strings.TrimPrefix(reg.URL, "http://") + "/charts/provider-percona-server-mongodb"

	credentials := registry.ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json"))
	charts, err := providers.NewOCICharts(registry.ClientOptPlainHTTP(), credentials)
	require.NoError(t, err)

	ch, err := charts.Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	assert.Equal(t, "provider-percona-server-mongodb", ch.Name())
	assert.Equal(t, "1.23.1", ch.Dependencies()[0].Metadata.AppVersion)

	_, err = charts.Chart(t.Context(), ref, "0.6.1", "")
	require.NoError(t, err, "no digest to check")

	_, err = charts.Chart(t.Context(), ref, "0.6.1", psmdbDigest)
	require.ErrorContains(t, err, "its digest is "+manifestDigest+", but the index records "+psmdbDigest)

	_, err = charts.Chart(t.Context(), ref, "0.6.0", "")
	require.ErrorContains(t, err, "pull "+ref+" 0.6.0")

	_, err = charts.Chart(t.Context(), "https://charts.example.com/provider", "0.6.1", "")
	require.ErrorContains(t, err, "only oci:// chart references are supported")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = charts.Chart(ctx, ref, "0.6.1", "")
	require.ErrorIs(t, err, context.Canceled)

	// Selection reads the operator and the catalog from the pulled chart.
	idx := loadIndex(t)
	for i := range idx.Extensions {
		if c := idx.Extensions[i].Artifacts.Chart; c != nil && idx.Extensions[i].Name == "percona-server-mongodb" {
			stable := c.Channels["stable"]
			stable.Ref = ref
			stable.Releases = []providers.IndexRelease{{Version: "0.6.1", Digest: manifestDigest, ContractVersion: "2.0.0-alpha.2"}}
			c.Channels["stable"] = stable
		}
	}
	inst := v117()
	delete(inst.Engines, providers.PXC)
	delete(inst.Engines, providers.PostgreSQL)
	floors := providers.DefaultFloors()
	floors[providers.PSMDB] = providers.Floor{Version: "0.6.1"}
	res, err := providers.Select(t.Context(), inst, idx, charts, providers.Options{Window: alpha2, Floors: floors})
	require.NoError(t, err)
	require.NotNil(t, res.Selections[0].Chosen)
	assert.Equal(t, "1.23.1", res.Selections[0].Chosen.OperatorVersion)
	assert.Equal(t, manifestDigest, res.Selections[0].Chosen.Digest)
}

func TestOCIChartsRetriesADroppedConnection(t *testing.T) {
	t.Parallel()

	archive := chartArchive(t, filepath.Join(chartsFixture, "provider-percona-server-mongodb-0.6.1"))
	reg, manifestDigest, _ := newRegistry(t, "charts/provider-percona-server-mongodb", "0.6.1", archive)
	target, err := url.Parse(reg.URL)
	require.NoError(t, err)
	// The registry drops the connection of the 2 first requests of a
	// manifest, which the retries of Helm's registry client leave out.
	proxy := httputil.NewSingleHostReverseProxy(target)
	var manifests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/manifests/") && manifests.Add(1) <= 2 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if assert.NoError(t, err) {
				_ = conn.Close()
			}
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ref := "oci://" + strings.TrimPrefix(srv.URL, "http://") + "/charts/provider-percona-server-mongodb"

	credentials := registry.ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json"))
	charts, err := providers.NewOCICharts(registry.ClientOptPlainHTTP(), credentials)
	require.NoError(t, err)
	charts.Retry = netretry.Policy{Attempts: 3, Wait: time.Millisecond, MaxWait: time.Millisecond}

	ch, err := charts.Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	assert.Equal(t, "provider-percona-server-mongodb", ch.Name())
	assert.Equal(t, int32(3), manifests.Load())

	_, err = charts.Chart(t.Context(), ref, "0.6.0", "")
	require.ErrorContains(t, err, "pull "+ref+" 0.6.0")
	require.NotContains(t, err.Error(), "tried", "a missing release isn't retried")
	assert.Equal(t, int32(4), manifests.Load())
}

func TestOCIChartsCache(t *testing.T) {
	t.Parallel()

	archive := chartArchive(t, filepath.Join(chartsFixture, "provider-percona-server-mongodb-0.6.1"))
	reg, manifestDigest, pulls := newRegistry(t, "charts/provider-percona-server-mongodb", "0.6.1", archive)
	ref := "oci://" + strings.TrimPrefix(reg.URL, "http://") + "/charts/provider-percona-server-mongodb"
	dir := filepath.Join(t.TempDir(), "charts")
	newCharts := func() *providers.OCICharts {
		t.Helper()
		credentials := registry.ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json"))
		charts, err := providers.NewOCICharts(registry.ClientOptPlainHTTP(), credentials)
		require.NoError(t, err)
		charts.CacheDir = dir
		return charts
	}

	charts := newCharts()
	first, err := charts.Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	n := pulls.Load()
	require.Positive(t, n)
	again, err := charts.Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	assert.Same(t, first, again)
	assert.Equal(t, n, pulls.Load(), "a run pulls a chart once")

	kept, err := fs.ReadFile(os.DirFS(dir), "provider-percona-server-mongodb-0.6.1.tgz.digest")
	require.NoError(t, err)
	sum := sha256.Sum256(archive)
	assert.Equal(t, manifestDigest+"\nsha256:"+hex.EncodeToString(sum[:])+"\n", string(kept),
		"the manifest digest, and the archive's own",
	)

	later := newCharts()
	ch, err := later.Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	assert.Equal(t, "0.6.1", ch.Metadata.Version)
	assert.Equal(t, n, pulls.Load(), "a later run reads the cache directory")

	// An archive changed in the cache, its digests kept, is pulled again.
	cached := filepath.Join(dir, "provider-percona-server-mongodb-0.6.1.tgz")
	require.NoError(t, os.WriteFile(cached, append(slices.Clone(archive), 0), 0o600))
	_, err = newCharts().Chart(t.Context(), ref, "0.6.1", manifestDigest)
	require.NoError(t, err)
	assert.Greater(t, pulls.Load(), n, "the changed archive isn't trusted")
	n = pulls.Load()
	data, err := os.ReadFile(cached) //nolint:gosec // the test's file
	require.NoError(t, err)
	assert.Equal(t, archive, data, "and is replaced")

	ch, err = providers.DirCharts{Dir: dir}.Chart(t.Context(), ref, "0.6.1", "")
	require.NoError(t, err, "the cache directory serves --charts")
	assert.Equal(t, "0.6.1", ch.Metadata.Version)

	_, err = later.Chart(t.Context(), ref, "0.6.1", psmdbDigest)
	require.ErrorContains(t, err, "but the index records "+psmdbDigest)
	assert.Greater(t, pulls.Load(), n, "a release with another digest is pulled again")
}

// chartArchive packs a chart directory as helm package does.
func chartArchive(t *testing.T, dir string) []byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	name := filepath.Base(dir)
	name = name[:strings.LastIndex(name, "-")]
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		hdr := &tar.Header{Name: path.Join(name, p), Mode: 0o644, Size: int64(len(data))}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// newRegistry serves a Helm chart from a minimal OCI distribution API, and
// returns the digest of its manifest and a count of the requests for it.
func newRegistry(t *testing.T, repo, tag string, archive []byte) (*httptest.Server, string, *atomic.Int64) {
	t.Helper()

	config := []byte(`{"apiVersion":"v2","name":"provider-percona-server-mongodb","version":"` + tag + `"}`)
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
