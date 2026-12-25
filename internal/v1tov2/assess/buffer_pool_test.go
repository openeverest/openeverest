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

package assess

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// asV1LeftIt is the fixtures' installation as v1 left it: its PXC database
// has a 1G memory limit and the buffer pool v1 gives a cluster below 8G,
// 1398838681 bytes. The others are as providerReady has them.
func asV1LeftIt(t *testing.T) objects {
	t.Helper()
	return objects(v1test.Installation(t)).
		set(t, "DatabaseCluster", "mig-psmdb", "600m", "spec", "engine", "resources", "cpu")
}

// refusing are buffer pool rules by which provider-percona-xtradb-cluster
// 0.6.0, the release the fixtures' index has chosen, refuses such a
// buffer pool: no release does yet (providers.DefaultBufferPoolRules).
func refusing() map[providers.Extension][]providers.BufferPoolRule {
	return map[providers.Extension][]providers.BufferPoolRule{
		providers.PXC: {{
			Since:   "0.6.0",
			Refuses: true,
			Issue:   "https://github.com/openeverest/provider-percona-xtradb-cluster/pull/120",
		}},
	}
}

func TestCheckBufferPool(t *testing.T) {
	t.Parallel()

	const pxc = "database everest/mig-pxc"
	setCR := func(value any, path ...string) func(t *testing.T) objects {
		return func(t *testing.T) objects {
			t.Helper()
			return asV1LeftIt(t).set(t, "PerconaXtraDBCluster", "mig-pxc", value, path...)
		}
	}
	configuration := func(c string) func(t *testing.T) objects {
		return setCR(c, "spec", "pxc", "configuration")
	}
	testCases := []struct {
		name    string
		objects func(t *testing.T) objects
		rules   map[providers.Extension][]providers.BufferPoolRule
		want    []found
		// message and remedy, if set, are in those of the finding.
		message []string
		remedy  string
	}{
		{
			name:    "as v1 left it",
			objects: asV1LeftIt,
			want:    []found{{pxc, BufferPoolExceedsMemory, Warning}},
			message: []string{
				"innodb_buffer_pool_size in its MySQL configuration is 1398838681 bytes (1.3GiB), v1's for a PXC cluster below 8G, " +
					"which doesn't fit its memory limit of 1G.",
				"in v2, a restore into this database would be OOMKilled (provider-percona-xtradb-cluster#97)",
				"provider-percona-xtradb-cluster 0.6.0 adopts it as it is; the provider is to flag it on the Instance after " +
					"adoption (provider-percona-xtradb-cluster#122).",
			},
			remedy: "Before upgrading, in v1, raise the database's memory limit to at least 2G, or lower innodb_buffer_pool_size " +
				"in its MySQL configuration (the DatabaseCluster's spec.engine.config) well below the limit. Either restarts its pods.",
		},
		{
			name:    "a release that refuses it",
			objects: asV1LeftIt,
			rules:   refusing(),
			want:    []found{{pxc, NotAdmittedByProvider, Blocker}},
			message: []string{
				"which doesn't fit its memory limit of 1G. provider-percona-xtradb-cluster 0.6.0 refuses such an engine at " +
					"admission (https://github.com/openeverest/provider-percona-xtradb-cluster/pull/120), so adopt would fail on " +
					"the database, after switch has removed v1.",
				"would be OOMKilled (provider-percona-xtradb-cluster#97)",
			},
			remedy: "raise the database's memory limit to at least 2G, or lower innodb_buffer_pool_size in its MySQL configuration " +
				"(the DatabaseCluster's spec.engine.config) well below the limit. Either restarts its pods. Then run assess again.",
		},
		{
			name:    "a release after one that refuses it admits it again",
			objects: asV1LeftIt,
			rules: map[providers.Extension][]providers.BufferPoolRule{
				providers.PXC: {
					{Since: "0.5.0", Refuses: true},
					{Since: "0.6.0", Issue: "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/122"},
				},
			},
			want: []found{{pxc, BufferPoolExceedsMemory, Warning}},
		},
		{
			name:    "the rules of another provider",
			objects: asV1LeftIt,
			rules:   map[providers.Extension][]providers.BufferPoolRule{providers.PSMDB: refusing()[providers.PXC]},
			want:    []found{{pxc, BufferPoolExceedsMemory, Warning}},
		},
		{
			name:    "a memory limit it fits",
			objects: setCR("2G", "spec", "pxc", "resources", "limits", "memory"),
			rules:   refusing(),
		},
		{
			name:    "a memory limit it fits exactly",
			objects: setCR("1398838681", "spec", "pxc", "resources", "limits", "memory"),
			rules:   refusing(),
		},
		{
			name: "a memory request, without a limit",
			objects: setCR(
				map[string]any{"requests": map[string]any{"cpu": "600m", "memory": "1Gi"}}, "spec", "pxc", "resources",
			),
			want:    []found{{pxc, BufferPoolExceedsMemory, Warning}},
			message: []string{"which doesn't fit its memory request of 1Gi, without a memory limit."},
		},
		{
			name:    "no memory",
			objects: setCR(make(map[string]any), "spec", "pxc", "resources"),
			rules:   refusing(),
		},
		{
			name:    "a configuration of the user's",
			objects: configuration("[mysqld]\nmax_connections = 200\ninnodb_buffer_pool_size=4G\n"),
			want:    []found{{pxc, BufferPoolExceedsMemory, Warning}},
			message: []string{"innodb_buffer_pool_size in its MySQL configuration is 4294967296 bytes (4.0GiB), which doesn't fit"},
			remedy:  "raise the database's memory limit to at least 5G",
		},
		{
			name:    "a buffer pool that fits",
			objects: configuration("[mysqld]\ninnodb_buffer_pool_size = 512M\n"),
			rules:   refusing(),
		},
		{
			name:    "a configuration without a buffer pool",
			objects: configuration("[mysqld]\nmax_connections = 200\n"),
			rules:   refusing(),
		},
		{
			name: "no configuration",
			objects: func(t *testing.T) objects {
				t.Helper()
				objs := asV1LeftIt(t)
				unstructured.RemoveNestedField(objs.find(t, "PerconaXtraDBCluster", "mig-pxc").Object, "spec", "pxc", "configuration")
				return objs
			},
			rules: refusing(),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inv := discover(t, tc.objects(t))
			a := Assess(&Input{
				Inventory: inv, ReleaseName: v1test.ReleaseName, Providers: choose(t, inv, selection{}), BufferPoolRules: tc.rules,
			})
			assert.Equal(t, tc.want, findings(a))
			if len(tc.want) == 0 {
				return
			}
			assert.Equal(t, tc.want[0].severity == Blocker, a.Blocked)
			f := firstOf(t, a, tc.want[0].code)
			for _, m := range tc.message {
				assert.Contains(t, f.Message, m)
			}
			assert.Contains(t, f.Remedy, tc.remedy)
		})
	}

	t.Run("without a provider release", func(t *testing.T) {
		t.Parallel()
		a := assessObjects(t, asV1LeftIt(t))
		f := firstOf(t, a, BufferPoolExceedsMemory)
		assert.Equal(t, Warning, f.Severity)
		assert.Contains(t, f.Message, "would be OOMKilled (provider-percona-xtradb-cluster#97). The provider is to flag it on "+
			"the Instance after adoption (provider-percona-xtradb-cluster#122).",
		)
	})

	t.Run("no release refuses it yet", func(t *testing.T) {
		t.Parallel()
		inv := discover(t, asV1LeftIt(t))
		a := Assess(&Input{Inventory: inv, ReleaseName: v1test.ReleaseName, Providers: choose(t, inv, selection{})})
		assert.Equal(t, []found{{pxc, BufferPoolExceedsMemory, Warning}}, findings(a), "nil rules are the default ones")
		assert.False(t, a.Blocked)
	})

	t.Run("not ignorable", func(t *testing.T) {
		t.Parallel()
		inv := discover(t, asV1LeftIt(t))
		a := Assess(&Input{
			Inventory: inv, ReleaseName: v1test.ReleaseName, Providers: choose(t, inv, selection{}), BufferPoolRules: refusing(),
			Ignore: IgnorableCodes(),
		})
		assert.True(t, a.Blocked, "adopt would fail on the database: no --ignore-blocker gets past it")
		_, err := ParseIgnored([]string{string(NotAdmittedByProvider)})
		require.ErrorIs(t, err, ErrNotIgnorable)
	})
}
