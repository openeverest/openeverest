// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/repo"
)

const testRepo = "openeverest/openeverest"

// fakeGitHub serves a live index, the releases of testRepo, a page at a
// time, and their assets.
type fakeGitHub struct {
	t        *testing.T
	srv      *httptest.Server
	index    []byte // nil: 404
	status   int    // of the index, when not 0
	releases []release
	assets   map[string][]byte
	perPage  int

	mu        sync.Mutex
	downloads []string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{t: t, assets: map[string][]byte{}, perPage: 2}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /index.yaml", func(w http.ResponseWriter, _ *http.Request) {
		switch {
		case f.status != 0:
			w.WriteHeader(f.status)
		case f.index == nil:
			http.NotFound(w, nil)
		default:
			_, _ = w.Write(f.index)
		}
	})
	mux.HandleFunc("GET /repos/"+testRepo+"/releases", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		assert.Equal(t, strconv.Itoa(f.perPage), r.URL.Query().Get("per_page"))
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if !assert.NoError(t, err) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		start := min((page-1)*f.perPage, len(f.releases))
		end := min(start+f.perPage, len(f.releases))
		assert.NoError(t, json.NewEncoder(w).Encode(f.releases[start:end]))
	})
	mux.HandleFunc("GET /download/{tag}/{name}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("tag") + "/" + r.PathValue("name")
		f.mu.Lock()
		f.downloads = append(f.downloads, key)
		f.mu.Unlock()
		data, ok := f.assets[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// addRelease adds a release with the given assets: a chart when its content
// is nil, the content otherwise.
func (f *fakeGitHub) addRelease(tag string, draft bool, assets map[string][]byte) {
	r := release{TagName: tag, Draft: draft}
	for name, data := range assets {
		if data == nil {
			data = packageChart(f.t, name)
		}
		f.assets[tag+"/"+name] = data
		r.Assets = append(r.Assets, asset{Name: name, BrowserDownloadURL: f.srv.URL + "/download/" + tag + "/" + name})
	}
	f.releases = append(f.releases, r)
}

func (f *fakeGitHub) config(bootstrap bool) config {
	return config{
		Repo:        testRepo,
		IndexURL:    f.srv.URL + "/index.yaml",
		Bootstrap:   bootstrap,
		APIURL:      f.srv.URL,
		DownloadURL: "https://github.com",
		Token:       "token",
		PerPage:     f.perPage,
		Client:      f.srv.Client(),
		Log:         io.Discard,
	}
}

// packageChart packages a minimal chart named as file, <name>-<version>.tgz.
func packageChart(t *testing.T, file string) []byte {
	t.Helper()
	name, version := splitChartFile(t, file)
	return packageNamed(t, name, version)
}

func packageNamed(t *testing.T, name, version string) []byte {
	t.Helper()
	path, err := chartutil.Save(&chart.Chart{Metadata: &chart.Metadata{
		APIVersion: chart.APIVersionV2, Name: name, Version: version, AppVersion: version, Type: "application",
	}}, t.TempDir())
	require.NoError(t, err)
	data, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	return data
}

func splitChartFile(t *testing.T, file string) (string, string) {
	t.Helper()
	for _, name := range []string{"openeverest", "everest-crds", "openeverest-crds"} {
		if v, ok := cutPrefixSuffix(file, name+"-", ".tgz"); ok && releaseTag.MatchString("v"+v) {
			return name, v
		}
	}
	t.Fatalf("no chart name in %s", file)
	return "", ""
}

func cutPrefixSuffix(s, prefix, suffix string) (string, bool) {
	if len(s) < len(prefix)+len(suffix) || s[:len(prefix)] != prefix || s[len(s)-len(suffix):] != suffix {
		return "", false
	}
	return s[len(prefix) : len(s)-len(suffix)], true
}

func indexWith(t *testing.T, entries map[string][]string) []byte {
	t.Helper()
	idx := repo.NewIndexFile()
	for name, versions := range entries {
		for _, v := range versions {
			require.NoError(t, idx.MustAdd(&chart.Metadata{APIVersion: chart.APIVersionV2, Name: name, Version: v},
				name+"-"+v+".tgz", "https://github.com/"+testRepo+"/releases/download/v"+v, "kept-digest"))
		}
	}
	path := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, idx.WriteFile(path, 0o600))
	data, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	return data
}

func versions(idx *repo.IndexFile, name string) []string {
	vs := make([]string, 0, len(idx.Entries[name]))
	for _, cv := range idx.Entries[name] {
		vs = append(vs, cv.Version)
	}
	return vs
}

func TestReconcileAddsWhatTheLiveIndexLacks(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	// The live index lists alpha.3, and a version with no release any more:
	// both stay as they are.
	f.index = indexWith(t, map[string][]string{"openeverest": {"2.0.0-alpha.3", "2.0.0-alpha.1"}})
	f.addRelease("v2.0.0-rc.1", true, map[string][]byte{"openeverest-2.0.0-rc.1.tgz": nil})
	f.addRelease("v2.0.0-beta.1", false, map[string][]byte{
		"openeverest-2.0.0-beta.1.tgz":         nil,
		"everest-crds-2.0.0-beta.1.tgz":        nil,
		"openeverest-linux-amd64":              []byte("a binary"),
		"openeverest-checksums.txt":            []byte("sums"),
		"openeverest-v1-to-v2-linux-amd64.tgz": []byte("not this release's version"),
	})
	f.addRelease("v2.0.0-alpha.3", false, map[string][]byte{"openeverest-2.0.0-alpha.3.tgz": nil})
	f.addRelease("v1.18.0", false, map[string][]byte{"everestctl-linux-amd64": []byte("v1")})
	f.addRelease("not-a-release", false, map[string][]byte{"openeverest-not-a-release.tgz": []byte("x")})

	idx, err := reconcile(t.Context(), f.config(false))
	require.NoError(t, err)

	assert.Equal(t, []string{"2.0.0-beta.1", "2.0.0-alpha.3", "2.0.0-alpha.1"}, versions(idx, "openeverest"))
	assert.Equal(t, []string{"2.0.0-beta.1"}, versions(idx, "everest-crds"))
	// Only the charts the index lacked are downloaded.
	assert.ElementsMatch(t, []string{"v2.0.0-beta.1/openeverest-2.0.0-beta.1.tgz", "v2.0.0-beta.1/everest-crds-2.0.0-beta.1.tgz"}, f.downloads)

	beta, err := idx.Get("openeverest", "2.0.0-beta.1")
	require.NoError(t, err)
	assert.Equal(t, []string{"https://github.com/" + testRepo + "/releases/download/v2.0.0-beta.1/openeverest-2.0.0-beta.1.tgz"}, beta.URLs)
	sum := sha256.Sum256(f.assets["v2.0.0-beta.1/openeverest-2.0.0-beta.1.tgz"])
	assert.Equal(t, hex.EncodeToString(sum[:]), beta.Digest)

	kept, err := idx.Get("openeverest", "2.0.0-alpha.3")
	require.NoError(t, err)
	assert.Equal(t, "kept-digest", kept.Digest)
}

func TestRunWritesAnIndexHelmReads(t *testing.T) {
	t.Parallel()
	f := newFakeGitHub(t)
	f.index = indexWith(t, map[string][]string{"openeverest": {"2.0.0-alpha.3"}})
	f.addRelease("v2.0.0-beta.1", false, map[string][]byte{"openeverest-2.0.0-beta.1.tgz": nil})

	out := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, run(t.Context(), f.config(false), out))
	idx, err := repo.LoadIndexFile(out)
	require.NoError(t, err)
	assert.Equal(t, []string{"2.0.0-beta.1", "2.0.0-alpha.3"}, versions(idx, "openeverest"))
}

func TestReconcileLiveIndex(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		missing   bool
		bootstrap bool
		wantErr   string
	}{
		{name: "missing", missing: true, wantErr: "run with -bootstrap"},
		{name: "missing, bootstrap", missing: true, bootstrap: true},
		{name: "unavailable", status: http.StatusServiceUnavailable, wantErr: "Service Unavailable"},
		{name: "unavailable, bootstrap", status: http.StatusServiceUnavailable, bootstrap: true, wantErr: "Service Unavailable"},
		{name: "found, bootstrap", bootstrap: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.status = tt.status
			if !tt.missing {
				f.index = indexWith(t, map[string][]string{"openeverest": {"2.0.0-alpha.3"}})
			}
			f.addRelease("v2.0.0-beta.1", false, map[string][]byte{"openeverest-2.0.0-beta.1.tgz": nil})

			idx, err := reconcile(t.Context(), f.config(tt.bootstrap))
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, f.downloads)
				return
			}
			require.NoError(t, err)
			want := []string{"2.0.0-beta.1", "2.0.0-alpha.3"}
			if tt.missing {
				want = want[:1]
			}
			assert.Equal(t, want, versions(idx, "openeverest"))
		})
	}
}

func TestReconcileRefusesAnAssetThatIsNotItsChart(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{name: "not a chart", data: []byte("not a chart"), wantErr: "is not a chart"},
		{name: "another version", data: packageNamed(t, "openeverest", "2.0.0-beta.2"), wantErr: "holds chart openeverest 2.0.0-beta.2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeGitHub(t)
			f.index = indexWith(t, nil)
			f.addRelease("v2.0.0-beta.1", false, map[string][]byte{"openeverest-2.0.0-beta.1.tgz": tt.data})
			_, err := reconcile(t.Context(), f.config(false))
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
