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
		"plugin-hub": map[string]any{"everestAPIURL": "http://everest.everest-system.svc.cluster.local:8080"},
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
		"plugin-hub": map[string]any{"everestAPIURL": "http://everest.everest-system.svc.cluster.local:8080"},
	}, got, "only the names a migrated install keeps, and the URL of its Service")
	assert.Empty(t, dropped)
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
			wantURL:     "http://everest.everest-system.svc.cluster.local:8080",
		},
		{
			name: "named in v1's values",
			server: map[string]any{
				"service": map[string]any{"name": "everest-lb", "port": 9090},
				"tls":     map[string]any{"secret": map[string]any{"name": "my-tls"}},
			},
			wantService: "everest-lb",
			wantTLS:     "my-tls",
			wantURL:     "http://everest-lb.everest-system.svc.cluster.local:9090",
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
			url, ok := lookupValue(got, []string{"plugin-hub", "everestAPIURL"})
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
		"telemetry":          false,
		"versionMetadataURL": "https://check.example.com",
	})
	if assert.Len(t, notes, 4) {
		assert.Equal(t, Note{Object: "Helm release everest-system/everest", Field: "olm.install", Message: droppedValueReason("olm.install")}, notes[0])
		assert.Equal(t, "operator.resources.requests.memory", notes[1].Field)
		assert.Contains(t, notes[1].Message, "the Everest operator it configures is gone in v2")
		assert.Equal(t, "proxy.httpsProxy", notes[2].Field)
		assert.Contains(t, notes[2].Message, "HTTP_PROXY, HTTPS_PROXY and NO_PROXY")
		assert.Equal(t, "versionMetadataURL", notes[3].Field)
		assert.Contains(t, notes[3].Message, "v2 has no version service")
	}
	assert.Contains(t, droppedValueReason("olm.install"), "no such value")
	assert.Empty(t, DroppedValues("everest-system/everest", nil))
}
