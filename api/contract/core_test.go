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

package contract_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// The value paths are a contract with every extension chart and every
// installer that sets them.
func TestValuePaths(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "openeverest.url", contract.URLValuePath)
	assert.Equal(t, "openeverest.namespace", contract.NamespaceValuePath)
	assert.Equal(t, "openeverest.caBundle", contract.CABundleValuePath)
	assert.Equal(t, "POD_NAMESPACE", contract.PodNamespaceEnv)
}

func TestDefaults(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "http://openeverest-server.my-dbaas.svc:8080", contract.DefaultURL("my-dbaas"))
	assert.Equal(t, "openeverest-workload:my-dbaas", contract.DefaultWorkloadAudience("my-dbaas"))
}

func TestLocateCore(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		env     map[string]string
		want    contract.CoreLocation
		wantErr string
	}{
		{
			name: "both variables set",
			env: map[string]string{
				contract.URLEnv:          "https://api.example.com/",
				contract.NamespaceEnv:    "core-ns",
				contract.PodNamespaceEnv: "plugin-ns",
			},
			want: contract.CoreLocation{
				URL: "https://api.example.com", URLFrom: contract.URLEnv,
				Namespace: "core-ns", NamespaceFrom: contract.NamespaceEnv,
			},
		},
		{
			name: "no URL: the default Service in core's namespace",
			env:  map[string]string{contract.NamespaceEnv: "core-ns", contract.PodNamespaceEnv: "plugin-ns"},
			want: contract.CoreLocation{
				URL:       "http://openeverest-server.core-ns.svc:8080",
				Namespace: "core-ns", NamespaceFrom: contract.NamespaceEnv,
			},
		},
		{
			name: "no namespace: the extension's own",
			env:  map[string]string{contract.PodNamespaceEnv: "plugin-ns"},
			want: contract.CoreLocation{
				URL:       "http://openeverest-server.plugin-ns.svc:8080",
				Namespace: "plugin-ns", NamespaceFrom: contract.PodNamespaceEnv,
			},
		},
		{
			name: "a URL, no OPENEVEREST_NAMESPACE",
			env:  map[string]string{contract.URLEnv: "http://core.other.svc:8080", contract.PodNamespaceEnv: "plugin-ns"},
			want: contract.CoreLocation{
				URL: "http://core.other.svc:8080", URLFrom: contract.URLEnv,
				Namespace: "plugin-ns", NamespaceFrom: contract.PodNamespaceEnv,
			},
		},
		{
			name: "blank values are unset",
			env:  map[string]string{contract.URLEnv: "  ", contract.NamespaceEnv: " ", contract.PodNamespaceEnv: " plugin-ns "},
			want: contract.CoreLocation{
				URL:       "http://openeverest-server.plugin-ns.svc:8080",
				Namespace: "plugin-ns", NamespaceFrom: contract.PodNamespaceEnv,
			},
		},
		{
			name:    "no namespace at all",
			env:     map[string]string{contract.URLEnv: "http://core.other.svc:8080"},
			wantErr: "the namespace OpenEverest runs in is unknown: set OPENEVEREST_NAMESPACE (Helm value openeverest.namespace), or POD_NAMESPACE",
		},
		{
			name:    "no scheme",
			env:     map[string]string{contract.URLEnv: "openeverest-server.core-ns.svc:8080", contract.NamespaceEnv: "core-ns"},
			wantErr: `OPENEVEREST_URL "openeverest-server.core-ns.svc:8080" (Helm value openeverest.url): must start with http:// or https://`,
		},
		{
			name:    "no host",
			env:     map[string]string{contract.URLEnv: "http://", contract.NamespaceEnv: "core-ns"},
			wantErr: `OPENEVEREST_URL "http://" (Helm value openeverest.url): has no host`,
		},
		{
			name:    "a query",
			env:     map[string]string{contract.URLEnv: "http://core?x=1", contract.NamespaceEnv: "core-ns"},
			wantErr: "must not have a query or a fragment",
		},
		{
			name:    "not a URL",
			env:     map[string]string{contract.URLEnv: "http://%zz", contract.NamespaceEnv: "core-ns"},
			wantErr: "not a URL",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := contract.LocateCore(func(k string) string { return tc.env[k] })
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The hints name the variable and the Helm value that fix the error, and
// where the values in use came from.
func TestCoreLocationHints(t *testing.T) {
	t.Parallel()

	def := contract.CoreLocation{
		URL:       "http://openeverest-server.plugin-ns.svc:8080",
		Namespace: "plugin-ns", NamespaceFrom: contract.PodNamespaceEnv,
	}
	assert.Equal(t,
		"OpenEverest's API server was expected at http://openeverest-server.plugin-ns.svc:8080, the default for OpenEverest in namespace plugin-ns (from POD_NAMESPACE); if it runs elsewhere, or serves TLS, set OPENEVEREST_URL (Helm value openeverest.url) to its URL",
		def.URLHint(),
	)
	assert.Equal(t,
		"the API server accepts ServiceAccount tokens projected with the audience openeverest-workload:plugin-ns by default, for OpenEverest in namespace plugin-ns (from POD_NAMESPACE); if OpenEverest runs in another namespace, set OPENEVEREST_NAMESPACE (Helm value openeverest.namespace)",
		def.AudienceHint(),
	)

	set := contract.CoreLocation{
		URL: "https://core.example.com", URLFrom: contract.URLEnv,
		Namespace: "core-ns", NamespaceFrom: contract.NamespaceEnv,
	}
	assert.Equal(t,
		"OpenEverest's API server was expected at https://core.example.com (from OPENEVEREST_URL); check OPENEVEREST_URL (Helm value openeverest.url)",
		set.URLHint(),
	)
}
