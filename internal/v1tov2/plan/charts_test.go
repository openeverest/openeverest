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

package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
)

// chartWithDependencies returns a provider chart as provider-percona-server-mongodb
// 0.7.0 has it: its operator is a dependency under an alias, which a
// template reads in .Chart.Dependencies, and another dependency is
// disabled and fails if rendered.
func chartWithDependencies() *chart.Chart {
	sub := func(name, template string) *chart.Chart {
		return &chart.Chart{
			Metadata:  &chart.Metadata{APIVersion: chart.APIVersionV2, Name: name, Version: "1.0.0"},
			Templates: []*chart.File{{Name: "templates/t.yaml", Data: []byte(template)}},
			Values:    make(map[string]any),
		}
	}
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2, Name: "provider-test", Version: "0.7.0",
			Dependencies: []*chart.Dependency{
				{Name: "psmdb-operator", Alias: "operator", Version: "1.0.0"},
				{Name: "extra", Version: "1.0.0", Condition: "extra.enabled"},
			},
		},
		Values: map[string]any{"extra": map[string]any{"enabled": false}},
		Templates: []*chart.File{{Name: "templates/provider.yaml", Data: []byte(`
{{- $operator := "" }}
{{- range .Chart.Dependencies }}{{ if eq .Name "operator" }}{{ $operator = .Version }}{{ end }}{{ end }}
{{- if not $operator }}{{ fail "operator dependency not found in .Chart.Dependencies" }}{{ end }}
apiVersion: core.openeverest.io/v1
kind: Provider
metadata:
  name: provider-test
---
apiVersion: backup.openeverest.io/v1
kind: BackupClass
metadata:
  name: provider-test
`)}},
	}
	ch.AddDependency(
		sub("psmdb-operator", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: operator\n"),
		sub("extra", `{{ fail "a disabled dependency is rendered" }}`),
	)
	return ch
}

func TestRenderClassesWithDependencies(t *testing.T) {
	t.Parallel()
	cl, err := renderClasses(chartWithDependencies(), "provider-test", "everest-system")
	require.NoError(t, err)
	require.NotNil(t, cl.Provider)
	assert.Equal(t, "provider-test", cl.Provider.Name)
	assert.Len(t, cl.BackupClasses, 1)
}

// coreRepository serves a Helm repository with version of OpenEverest's
// chart, whose index lists the digest of archive, and serves served as
// the archive. It counts the downloads of the archive.
func coreRepository(t *testing.T, version string, archive, served []byte) (string, *atomic.Int32) {
	t.Helper()
	sum := sha256.Sum256(archive)
	file := fmt.Sprintf("%s-%s.tgz", helmx.CoreChart, version)
	index := fmt.Sprintf("apiVersion: v1\nentries:\n  %s:\n  - name: %s\n    version: %s\n    digest: %s\n    urls: [%s]\n",
		helmx.CoreChart, helmx.CoreChart, version, hex.EncodeToString(sum[:]), file,
	)
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = w.Write([]byte(index))
		case "/" + file:
			downloads.Add(1)
			_, _ = w.Write(served)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &downloads
}

// coreArchive returns the archive of a core chart of version.
func coreArchive(t *testing.T, version string) []byte {
	t.Helper()
	ch, err := loader.Load(coreChartDir(t, version))
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "core.tgz")
	require.NoError(t, writeChart(p, ch))
	data, err := os.ReadFile(p) //nolint:gosec // the test's file
	require.NoError(t, err)
	return data
}

func TestCoreChartFromRepository(t *testing.T) {
	t.Parallel()
	const version = "2.0.0"
	archive := coreArchive(t, version)
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])

	t.Run("checked against the index", func(t *testing.T) {
		t.Parallel()
		repoURL, downloads := coreRepository(t, version, archive, archive)
		workdir := t.TempDir()
		lock, err := coreChart(t.Context(), workdir, CoreChart{Repository: repoURL, Version: version})
		require.NoError(t, err)
		assert.Equal(t, digest, lock.IndexDigest)
		assert.Equal(t, digest, lock.ArchiveSHA256)
		assert.Equal(t, int32(1), downloads.Load())

		_, err = coreChart(t.Context(), workdir, CoreChart{Repository: repoURL, Version: version})
		require.NoError(t, err)
		assert.Equal(t, int32(1), downloads.Load(), "the copy of an earlier plan is kept")

		require.NoError(t, os.WriteFile(lock.Path(workdir), []byte("tampered"), 0o600))
		lock, err = coreChart(t.Context(), workdir, CoreChart{Repository: repoURL, Version: version})
		require.NoError(t, err)
		assert.Equal(t, int32(2), downloads.Load(), "a copy that isn't the index's is downloaded again")
		assert.Equal(t, digest, lock.ArchiveSHA256, "and never pinned")
	})
	t.Run("a download that isn't the index's", func(t *testing.T) {
		t.Parallel()
		repoURL, _ := coreRepository(t, version, archive, append([]byte{0}, archive...))
		_, err := coreChart(t.Context(), t.TempDir(), CoreChart{Repository: repoURL, Version: version})
		require.ErrorIs(t, err, planfile.ErrChartDigest)
		_, _, err = FetchCoreChart(t.Context(), nil, repoURL, version)
		require.ErrorIs(t, err, planfile.ErrChartDigest)
	})
}

func TestCoreChartByAppVersion(t *testing.T) {
	t.Parallel()
	const version = "2.0.0"

	t.Run("a published chart that carries another release", func(t *testing.T) {
		t.Parallel()
		ch, err := loader.Load(coreChartDirApp(t, version, "2.0.1"))
		require.NoError(t, err)
		p := filepath.Join(t.TempDir(), "core.tgz")
		require.NoError(t, writeChart(p, ch))
		archive, err := os.ReadFile(p) //nolint:gosec // the test's file
		require.NoError(t, err)
		repoURL, _ := coreRepository(t, version, archive, archive)
		_, err = coreChart(t.Context(), t.TempDir(), CoreChart{Repository: repoURL, Version: version})
		require.ErrorContains(t, err, `chart openeverest 2.0.0 has appVersion "2.0.1", not 2.0.0`)
	})
	for _, tc := range []struct{ name, version, appVersion string }{
		{"--core-chart of v1, by appVersion", "2.0.0", "1.18.0"},
		{"--core-chart with no appVersion", "2.0.0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := coreChart(t.Context(), t.TempDir(), CoreChart{Path: coreChartDirApp(t, tc.version, tc.appVersion)})
			require.ErrorContains(t, err, "not openeverest with appVersion 2.x")
		})
	}
	t.Run("--core-chart of v2 by appVersion, whatever its version", func(t *testing.T) {
		t.Parallel()
		lock, err := coreChart(t.Context(), t.TempDir(), CoreChart{Path: coreChartDirApp(t, "1.99.0", "2.0.0")})
		require.NoError(t, err)
		assert.Equal(t, "1.99.0", lock.Version, "Helm installs it by its version")
	})
}

func TestFetchCoreChartRetriesAGatewayTimeout(t *testing.T) {
	t.Parallel()
	const version = "2.0.0"
	archive := coreArchive(t, version)
	repoURL, downloads := coreRepository(t, version, archive, archive)
	// GitHub's release downloads answer 504 at times: the 2 first requests
	// fail so.
	var failures atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failures.Add(1) <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		http.Redirect(w, r, repoURL+r.URL.Path, http.StatusFound) //nolint:gosec // to the test's own server.
	}))
	t.Cleanup(srv.Close)
	// Not the default client: each test's server, closing, closes the idle
	// connections of http.DefaultTransport, which can break a request
	// whose 504 is on its way.
	c := srv.Client()

	data, _, err := FetchCoreChart(t.Context(), c, srv.URL, version)
	require.NoError(t, err)
	assert.Equal(t, archive, data)
	assert.Equal(t, int32(1), downloads.Load())

	requests := failures.Load()
	_, _, err = FetchCoreChart(t.Context(), c, srv.URL, "9.9.9")
	require.ErrorContains(t, err, "has no chart openeverest 9.9.9")
	assert.Equal(t, requests+1, failures.Load(), "a missing version is read from the index once")
}
