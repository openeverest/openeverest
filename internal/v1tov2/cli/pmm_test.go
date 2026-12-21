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

package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/pmm"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// monitoredPXC is ready with its PXC database monitored with MonitoringConfig
// mig-pmm of the PMM server at url, set up as v1 1.17 sets it up whatever
// the server: a PMM 3 client with a PMM 3 token. The MonitoringConfig's
// Secret has an apiKey when withKey is set.
func monitoredPXC(t *testing.T, url string, withKey bool) []client.Object {
	t.Helper()
	objs := ready(t)
	for _, o := range objs {
		u, ok := o.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		switch {
		case u.GetKind() == "DatabaseCluster" && u.GetName() == "mig-pxc":
			require.NoError(t, unstructured.SetNestedField(u.Object, "mig-pmm", "spec", "monitoring", "monitoringConfigName"))
		case u.GetKind() == "PerconaXtraDBCluster" && u.GetName() == "mig-pxc":
			require.NoError(t, unstructured.SetNestedField(u.Object, true, "spec", "pmm", "enabled"))
			require.NoError(t, unstructured.SetNestedField(u.Object, "percona/pmm-client:3", "spec", "pmm", "image"))
		case u.GetKind() == "MonitoringConfig" && u.GetName() == "mig-pmm":
			require.NoError(t, unstructured.SetNestedField(u.Object, url, "spec", "pmm", "url"))
		}
	}
	keys := []string{"username"}
	if withKey {
		keys = append(keys, inventory.MonitoringConfigAPIKey)
	}
	return append(objs,
		v1test.NewSecret(v1test.DBNamespace, "everest-secrets-mig-pxc", "pmmservertoken"),
		v1test.NewSecret(v1test.DBNamespace, "mig-pmm", keys...),
	)
}

// pmmVersionServer answers GET /v1/version with version, to the API key of
// v1test.NewSecret only.
func pmmVersionServer(t *testing.T, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/version" || r.Header.Get("Authorization") != "Bearer placeholder" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"version":"` + version + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAssessAsksThePMMServer runs assess against PMM servers that answer
// with their version, and one that isn't there.
func TestAssessAsksThePMMServer(t *testing.T) {
	t.Parallel()

	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	testCases := []struct {
		name        string
		url         string
		wantCode    assess.Code
		wantBlocked bool
		wantServer  assess.PMMServer
	}{
		{
			name:        "PMM 2",
			url:         pmmVersionServer(t, "2.44.1").URL,
			wantCode:    assess.PMM2Monitoring,
			wantBlocked: true,
			wantServer:  assess.PMMServer{Version: "2.44.1"},
		},
		{
			name:       "PMM 3",
			url:        pmmVersionServer(t, "3.4.1").URL,
			wantServer: assess.PMMServer{Version: "3.4.1"},
		},
		{
			name:     "unreachable",
			url:      down.URL,
			wantCode: assess.PMMVersionUnknown,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")
			a := assessApp(t, monitoredPXC(t, tc.url, true), interceptor.Funcs{})
			a.pmmVersion = pmm.Version
			// monitoring-pmm has no release that takes monitoring over yet
			// (#3915), which assess reports too.
			_, _, err := run(t, a, append([]string{"assess", "--workdir", workdir}, fixtureSources()...)...)
			require.ErrorIs(t, err, report.ErrBlocked)

			var payload assess.Assessment
			_, err = report.Read(workdir, "assess", v1Cluster(), &payload)
			require.NoError(t, err)
			server := payload.PMMServers["everest/mig-pmm"]
			if tc.wantServer.Version != "" {
				assert.Equal(t, tc.wantServer, server)
			} else {
				assert.Contains(t, server.Error, "/v1/version")
			}
			var codes []assess.Code
			for _, d := range payload.Databases {
				for _, f := range d.Findings {
					if f.Code == assess.PMM2Monitoring || f.Code == assess.PMMVersionUnknown {
						codes = append(codes, f.Code)
					}
				}
			}
			if tc.wantCode == "" {
				assert.Empty(t, codes)
			} else {
				assert.Equal(t, []assess.Code{tc.wantCode}, codes)
			}
		})
	}
}

func TestAskPMMServers(t *testing.T) {
	t.Parallel()

	var asked []pmm.Server
	ask := func(_ context.Context, s pmm.Server) (string, error) {
		asked = append(asked, s)
		return "3.4.1", nil
	}
	discover := func(t *testing.T, objs []client.Object) (client.Reader, *inventory.Inventory) {
		t.Helper()
		c := v1test.NewClient(t, nil, objs...)
		inv, err := inventory.Discover(t.Context(), c, v1test.SystemNamespace, v1test.ReleaseName)
		require.NoError(t, err)
		return c, inv
	}

	c, inv := discover(t, monitoredPXC(t, "https://pmm.example.com/", true))
	got := askPMMServers(t.Context(), c, inv, ask)
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": {Version: "3.4.1"}}, got)
	assert.Equal(t, []pmm.Server{{URL: "https://pmm.example.com/", APIKey: "placeholder", VerifyTLS: true}}, asked)

	asked = nil
	c, inv = discover(t, monitoredPXC(t, "https://pmm.example.com", false))
	got = askPMMServers(t.Context(), c, inv, ask)
	noKey := assess.PMMServer{Error: "the Secret of the PMM server's API key, everest/mig-pmm, has no apiKey"}
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": noKey}, got)
	assert.Empty(t, asked, "no server is asked without an API key")

	c, inv = discover(t, v1test.Installation(t))
	assert.Empty(t, askPMMServers(t.Context(), c, inv, ask), "a MonitoringConfig no database uses isn't asked")
	assert.Empty(t, asked)

	objs := monitoredPXC(t, "https://pmm.example.com", true)
	objs = objs[:len(objs)-1]
	c, inv = discover(t, objs)
	noSecret := assess.PMMServer{Error: "the Secret of the PMM server's API key, everest/mig-pmm, doesn't exist"}
	assert.Equal(t, map[string]assess.PMMServer{"everest/mig-pmm": noSecret}, askPMMServers(t.Context(), c, inv, ask))
}
