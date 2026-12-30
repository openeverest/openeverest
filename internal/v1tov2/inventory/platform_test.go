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

package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestDiscoverPlatform(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		// config and defaults are the values of the release, and its
		// chart's.
		config, defaults map[string]any
		objects          []client.Object
		want             Platform
	}{
		{
			name:    "the fixtures",
			objects: v1test.Platform(),
			want: Platform{
				ServerService: "everest",
				Secrets:       []string{"everest-accounts", "everest-jwt", "everest-blocklist"},
				ConfigMaps:    []string{"everest-rbac", "everest-settings"}, InitialAdminPassword: true,
			},
		},
		{
			name:     "HTTPS, and a Service named in the values",
			config:   map[string]any{"server": map[string]any{"service": map[string]any{"name": "everest-api"}, "tls": map[string]any{"enabled": true}}},
			defaults: map[string]any{"server": map[string]any{"service": map[string]any{"name": "everest"}, "tls": map[string]any{"enabled": false}}},
			want:     Platform{ServerService: "everest-api", ServerTLSSecret: "everest-server-tls", Secrets: []string{}, ConfigMaps: []string{}},
		},
		{
			name: "HTTPS by the chart's defaults, with a TLS Secret named",
			defaults: map[string]any{"server": map[string]any{
				"tls": map[string]any{"enabled": true, "secret": map[string]any{"name": "my-tls"}},
			}},
			want: Platform{ServerService: "everest", ServerTLSSecret: "my-tls", Secrets: []string{}, ConfigMaps: []string{}},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rel := v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, v1test.Version)
			rel.Config, rel.Chart.Values = tc.config, tc.defaults
			objs := append(v1test.ReleaseSecrets(t, rel), tc.objects...)
			c := v1test.NewClient(t, servedKinds(), objs...)
			got, err := discoverPlatform(t.Context(), c, systemNamespace, &Release{Name: releaseName, Namespace: systemNamespace})
			require.NoError(t, err)
			assert.Equal(t, tc.want, *got)
		})
	}

	t.Run("no release", func(t *testing.T) {
		t.Parallel()
		got, err := discoverPlatform(t.Context(), v1test.NewClient(t, servedKinds()), systemNamespace, nil)
		require.NoError(t, err)
		assert.Equal(t, Platform{ServerService: "everest", Secrets: []string{}, ConfigMaps: []string{}}, *got)
	})
}
