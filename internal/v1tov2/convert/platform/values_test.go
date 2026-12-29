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

package platform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

func TestCoreValues(t *testing.T) {
	t.Parallel()
	v1 := map[string]any{
		"server": chartutil.Values{
			"tls":       map[string]any{"enabled": true},
			"resources": map[string]any{"limits": map[string]any{"cpu": "1"}},
			"image":     "custom",
		},
		"operator":           map[string]any{"affinity": make(map[string]any), "env": []any{}},
		"proxy":              map[string]any{"noProxy": "10.0.0.0/8"},
		"ingress":            map[string]any{"enabled": true},
		"telemetry":          true,
		"versionMetadataURL": "https://check.example.com",
	}
	got, dropped := CoreValues(v1)
	assert.Equal(t, map[string]any{
		"server": map[string]any{
			"tls":       map[string]any{"enabled": true, "secret": map[string]any{"name": names.DefaultServerTLSSecret}},
			"resources": map[string]any{"limits": map[string]any{"cpu": "1"}},
			"service":   map[string]any{"name": names.DefaultServerService},
		},
		"ingress":    map[string]any{"enabled": true},
		"telemetry":  map[string]any{"enabled": true},
		"plugin-hub": map[string]any{"openeverest": map[string]any{"url": "https://everest.everest-system.svc"}},
	}, got,
	)
	assert.Equal(t, []string{"operator.affinity", "operator.env", "proxy.noProxy", "server.image", "versionMetadataURL"}, dropped,
		"every leaf not carried over, an empty object included, sorted",
	)
	server, ok := v1["server"].(chartutil.Values)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"enabled": true}, server["tls"], "v1's values are left as they are")

	got, dropped = CoreValues(nil)
	assert.Equal(t, map[string]any{
		"server": map[string]any{
			"tls":     map[string]any{"secret": map[string]any{"name": names.DefaultServerTLSSecret}},
			"service": map[string]any{"name": names.DefaultServerService},
		},
		"plugin-hub": map[string]any{"openeverest": map[string]any{"url": "http://everest.everest-system.svc:8080"}},
	}, got, "only the names a migrated install keeps, and the URL of its Service")
	assert.Empty(t, dropped)
}

// v1's server.service.port was the server's port, which its Service exposed
// it on without TLS and 443 replaced with it, and v1's TLS Secret is handed
// over as it is, so the certificate in v1's values stays behind.
func TestCoreValues_TLS(t *testing.T) {
	t.Parallel()
	certs := map[string]any{"tls.crt": "CRT", "tls.key": "KEY"}
	tests := []struct {
		name        string
		server      map[string]any
		wantServer  map[string]any
		wantURL     string
		wantDropped []string
	}{
		{
			name: "TLS on",
			server: map[string]any{
				"service": map[string]any{"port": 9090},
				"tls":     map[string]any{"enabled": true, "secret": map[string]any{"certs": certs}},
			},
			wantServer: map[string]any{
				"service": map[string]any{"name": names.DefaultServerService},
				"tls":     map[string]any{"enabled": true, "secret": map[string]any{"name": names.DefaultServerTLSSecret}},
			},
			wantURL:     "https://everest.everest-system.svc",
			wantDropped: []string{"server.service.port", "server.tls.secret.certs.tls.crt", "server.tls.secret.certs.tls.key"},
		},
		{
			name: "TLS off",
			server: map[string]any{
				"service": map[string]any{"port": 9090},
				"tls":     map[string]any{"secret": map[string]any{"name": "my-tls", "certs": certs}},
			},
			wantServer: map[string]any{
				"service": map[string]any{"name": names.DefaultServerService, "port": 9090},
				"tls":     map[string]any{"secret": map[string]any{"name": "my-tls"}},
			},
			wantURL:     "http://everest.everest-system.svc:9090",
			wantDropped: []string{"server.tls.secret.certs.tls.crt", "server.tls.secret.certs.tls.key"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v1 := map[string]any{"server": tc.server}
			got, dropped := CoreValues(v1)
			assert.Equal(t, tc.wantServer, got["server"])
			url, _ := lookupValue(got, pluginHubURLPath())
			assert.Equal(t, tc.wantURL, url)
			assert.Equal(t, tc.wantDropped, dropped)
			left, ok := lookupValue(v1, tlsCertsPath())
			assert.True(t, ok)
			assert.Equal(t, certs, left, "v1's values are left as they are")
			for _, path := range tc.wantDropped {
				assert.NotContains(t, droppedValueReason(path), "no such value", path)
			}
		})
	}
}

// A migrated install keeps v1's server Service and TLS Secret names, which
// v2's chart doesn't default to, and its Plugin Hub calls the server through
// that Service.
func TestCoreValues_KeptNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		server      map[string]any
		wantService string
		wantTLS     string
		wantURL     string
	}{
		{
			name:        "v1's defaults",
			wantService: "everest",
			wantTLS:     "everest-server-tls",
			wantURL:     "http://everest.everest-system.svc:8080",
		},
		{
			name: "named in v1's values",
			server: map[string]any{
				"service": map[string]any{"name": "everest-lb", "port": 9090},
				"tls":     map[string]any{"secret": map[string]any{"name": "my-tls"}},
			},
			wantService: "everest-lb",
			wantTLS:     "my-tls",
			wantURL:     "http://everest-lb.everest-system.svc:9090",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, _ := CoreValues(map[string]any{"server": tc.server})
			service, ok := lookupValue(got, []string{"server", "service", "name"})
			assert.True(t, ok)
			assert.Equal(t, tc.wantService, service)
			tls, ok := lookupValue(got, []string{"server", "tls", "secret", "name"})
			assert.True(t, ok)
			assert.Equal(t, tc.wantTLS, tls)
			url, ok := lookupValue(got, pluginHubURLPath())
			assert.True(t, ok)
			assert.Equal(t, tc.wantURL, url)
		})
	}
}

func TestDroppedValues(t *testing.T) {
	t.Parallel()
	notes := DroppedValues("everest-system/everest", map[string]any{
		"operator":           map[string]any{"resources": map[string]any{"requests": map[string]any{"memory": "1Gi"}}},
		"proxy":              map[string]any{"httpsProxy": "http://proxy:3128"},
		"olm":                map[string]any{"install": false},
		"pmm":                map[string]any{"enabled": true},
		"telemetry":          false,
		"versionMetadataURL": "https://check.example.com",
	})
	if assert.Len(t, notes, 5) {
		assert.Equal(t, Note{Object: "Helm release everest-system/everest", Field: "olm.install", Message: droppedValueReason("olm.install")}, notes[0])
		assert.Equal(t, "operator.resources.requests.memory", notes[1].Field)
		assert.Contains(t, notes[1].Message, "the Everest operator it configures is gone in v2")
		assert.Equal(t, "pmm.enabled", notes[2].Field)
		assert.Contains(t, notes[2].Message, "doesn't install PMM")
		assert.Equal(t, "proxy.httpsProxy", notes[3].Field)
		assert.Contains(t, notes[3].Message, "HTTP_PROXY, HTTPS_PROXY and NO_PROXY")
		assert.Equal(t, "versionMetadataURL", notes[4].Field)
		assert.Contains(t, notes[4].Message, "v2 has no version service")
	}
	assert.Contains(t, droppedValueReason("olm.install"), "no such value")
	assert.Empty(t, DroppedValues("everest-system/everest", nil))
}

// With server TLS, the Plugin Hub can't verify the server's certificate at
// the in-cluster URL CoreValues gives it, and the migration says what to set
// instead, naming v1's Ingress host when it has one.
func TestChangedValues(t *testing.T) {
	t.Parallel()
	assert.Empty(t, ChangedValues("everest-system/everest", nil), "no TLS, nothing changes")
	assert.Empty(t, ChangedValues("everest-system/everest", map[string]any{
		"server": map[string]any{"tls": map[string]any{"enabled": false}},
	}))

	notes := ChangedValues("everest-system/everest", map[string]any{
		"server": map[string]any{"tls": map[string]any{"enabled": true}},
	})
	require.Len(t, notes, 1)
	assert.Equal(t, "Helm release everest-system/everest", notes[0].Object)
	assert.Equal(t, "server.tls.enabled", notes[0].Field)
	for _, want := range []string{
		"https://everest.everest-system.svc (plugin-hub.openeverest.url)",
		"--set plugin-hub.openeverest.url=",
		"https://<your Ingress host>",
		"plugins.hub.enabled=false",
	} {
		assert.Contains(t, notes[0].Message, want)
	}

	notes = ChangedValues("everest-system/everest", map[string]any{
		"server":  map[string]any{"tls": map[string]any{"enabled": true}},
		"ingress": chartutil.Values{"enabled": true, "hosts": []any{chartutil.Values{"host": "everest.example.com"}}},
	})
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0].Message, "such as https://everest.example.com (v1's Ingress host)")
}
