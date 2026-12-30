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
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

//nolint:gochecknoglobals // a test flag
var updateGolden = flag.Bool("update-golden", false, "rewrite the translated policies in testdata")

// testProviders are the v2 providers that take over the v1 engines in the
// tests, named as on the providers' main branches.
func testProviders() map[inventory.Engine]string {
	return map[inventory.Engine]string{
		inventory.EnginePXC:        "percona-xtradb-cluster",
		inventory.EnginePSMDB:      "percona-server-mongodb",
		inventory.EnginePostgreSQL: "percona-postgresql",
	}
}

// testPolicies returns the v1 policies in testdata, by file name, and
// v1's default policy, the one its Helm chart installs.
func testPolicies(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("testdata/v1-policy-*.csv")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	policies := map[string]string{"default": "g, admin, role:admin\n"}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // the test's own files.
		require.NoError(t, err)
		policies[strings.TrimSuffix(filepath.Base(f), ".csv")] = string(b)
	}
	return policies
}

// TestTranslatePolicyGolden pins what the v1 policies in testdata become,
// in testdata/v2/<policy>.csv, and the notes on them, in
// testdata/v2/<policy>.notes.txt. After a deliberate change, run
//
//	go test ./internal/v1tov2/convert/platform -run TestTranslatePolicyGolden -update-golden
func TestTranslatePolicyGolden(t *testing.T) {
	t.Parallel()
	for name, policy := range testPolicies(t) {
		if name == "default" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := translatePolicy(policy, testProviders())
			require.NoError(t, err)
			var notes strings.Builder
			for _, n := range got.dropped {
				notes.WriteString("dropped: line " + strconv.Itoa(n.line.n) + ": " + n.message + "\n")
			}
			for _, n := range got.changed {
				notes.WriteString("changed: line " + strconv.Itoa(n.line.n) + ": " + n.message + "\n")
			}
			golden := map[string]string{
				filepath.Join("testdata", "v2", name+".csv"):       got.text,
				filepath.Join("testdata", "v2", name+".notes.txt"): notes.String(),
			}
			for path, content := range golden {
				if *updateGolden {
					require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
					continue
				}
				want, err := os.ReadFile(path) //nolint:gosec // the test's own files.
				require.NoError(t, err, "run the test with -update-golden to write it")
				assert.Equal(t, string(want), content, path)
			}
		})
	}
}

func TestTranslatePolicy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		v1      string
		want    []string
		dropped string
		changed []string
	}{
		{
			name: "namespaced object",
			v1:   "p, alice, database-clusters, read, dev/orders",
			want: []string{"p, alice, instances, read, main/dev/orders"},
		},
		{
			name: "every object of a namespace",
			v1:   "p, alice, database-cluster-backups, delete, dev/*",
			want: []string{"p, alice, backups, delete, main/dev/*"},
		},
		{
			name: "every object",
			v1:   "p, alice, database-cluster-restores, read, */*",
			want: []string{"p, alice, restores, read, main/*/*"},
		},
		{
			name: "namespaces",
			v1:   "p, alice, namespaces, read, *",
			want: []string{"p, alice, namespaces, read, main/*"},
		},
		{
			name: "monitoring instances are monitoring destinations",
			v1:   "p, alice, monitoring-instances, read, dev/pmm",
			want: []string{"p, alice, monitoring-destinations, read, main/dev/pmm"},
		},
		{
			name: "credentials are read-connection on instances",
			v1:   "p, alice, database-cluster-credentials, *, dev/orders",
			want: []string{"p, alice, instances, read-connection, main/dev/orders"},
		},
		{
			name:    "credentials other than read were never checked",
			v1:      "p, alice, database-cluster-credentials, update, dev/orders",
			want:    []string{commentPrefix + "v1 checks only read on database-cluster-credentials", "# p, alice, database-cluster-credentials, update, dev/orders"},
			dropped: "v1 checks only read on database-cluster-credentials",
		},
		{
			name: "'*' on instances leaves the credentials out",
			v1:   "p, alice, database-clusters, *, dev/*",
			want: []string{
				"p, alice, instances, create, main/dev/*",
				"p, alice, instances, read, main/dev/*",
				"p, alice, instances, update, main/dev/*",
				"p, alice, instances, delete, main/dev/*",
				"p, alice, instances, read-events, main/dev/*",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, storage-classes, read, main/*",
				"p, alice, backup-classes, read, main/*",
			},
			changed: []string{"on instances, v2's '*' also allows read-connection", `added "p, alice, storage-classes, read, main/*"`},
		},
		{
			name: "an action pattern becomes the actions it matched",
			v1:   "p, alice, backup-storages, *ate, dev/s3",
			want: []string{
				"p, alice, backup-storages, create, main/dev/s3",
				"p, alice, backup-storages, update, main/dev/s3",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, backup-storage-classes, read, main/*",
				"p, alice, secrets, create, main/dev/s3",
				"p, alice, secrets, read, main/dev/s3",
				"p, alice, secrets, use, main/dev/s3",
				"p, alice, secrets, update, main/dev/s3",
			},
		},
		{
			name: "'*' becomes the actions it allowed, and a named storage every action on its Secret",
			v1:   "p, alice, backup-storages, *, dev/s3",
			want: []string{
				"p, alice, backup-storages, create, main/dev/s3",
				"p, alice, backup-storages, read, main/dev/s3",
				"p, alice, backup-storages, update, main/dev/s3",
				"p, alice, backup-storages, delete, main/dev/s3",
				"p, alice, backup-storages, read-events, main/dev/s3",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, backup-storage-classes, read, main/*",
				"p, alice, secrets, create, main/dev/s3",
				"p, alice, secrets, read, main/dev/s3",
				"p, alice, secrets, use, main/dev/s3",
				"p, alice, secrets, update, main/dev/s3",
				"p, alice, secrets, delete, main/dev/s3",
			},
			changed: []string{"a backup storage's credentials in a Secret"},
		},
		{
			name: "storages a wildcard matches get only read and use on Secrets",
			v1:   "p, alice, backup-storages, *, dev/*",
			want: []string{
				"p, alice, backup-storages, create, main/dev/*",
				"p, alice, backup-storages, read, main/dev/*",
				"p, alice, backup-storages, update, main/dev/*",
				"p, alice, backup-storages, delete, main/dev/*",
				"p, alice, backup-storages, read-events, main/dev/*",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, backup-storage-classes, read, main/*",
				"p, alice, secrets, read, main/dev/*",
				"p, alice, secrets, use, main/dev/*",
			},
			dropped: `not added "p, alice, secrets, create, main/dev/*", "p, alice, secrets, update, main/dev/*", "p, alice, secrets, delete, main/dev/*"`,
			changed: []string{"on a wildcard object only read and use"},
		},
		{
			name:    "deleting storages a wildcard matches adds nothing on Secrets",
			v1:      "p, alice, monitoring-instances, delete, */*",
			want:    []string{"p, alice, monitoring-destinations, delete, main/*/*"},
			dropped: `not added "p, alice, secrets, delete, main/*/*"`,
		},
		{
			name: "on-demand backups need the backup classes",
			v1:   "p, alice, database-cluster-backups, create, dev/orders",
			want: []string{
				"p, alice, backups, create, main/dev/orders",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, backup-classes, read, main/*",
			},
		},
		{
			name: "monitoring destinations need their class and Secret",
			v1:   "p, alice, monitoring-instances, create, dev/pmm",
			want: []string{
				"p, alice, monitoring-destinations, create, main/dev/pmm",
				commentPrefix + "added: v2 also checks these for what the rules above allow",
				"p, alice, monitoring-classes, read, main/*",
				"p, alice, secrets, create, main/dev/pmm",
				"p, alice, secrets, read, main/dev/pmm",
				"p, alice, secrets, use, main/dev/pmm",
			},
		},
		{
			name: "every engine is every provider",
			v1:   "p, alice, database-engines, read, */*",
			want: []string{"p, alice, providers, read, main/*"},
		},
		{
			name:    "every action on engines is read on providers",
			v1:      "p, alice, database-engines, *, */*",
			want:    []string{"p, alice, providers, read, main/*", "p, alice, providers, read-events, main/*"},
			dropped: "v1's update on database-engines upgraded an engine's operator in a namespace",
		},
		{
			name:    "updating engines has no v2 equivalent",
			v1:      "p, alice, database-engines, update, */*",
			want:    []string{commentPrefix + "v1's update on database-engines upgraded an engine's operator in a namespace; v2 has no such action, and its providers are cluster-wide and installed with Helm, so only read is kept", "# p, alice, database-engines, update, */*"},
			dropped: "v1's update on database-engines",
		},
		{
			name:    "v1 checks only read on namespaces",
			v1:      "p, alice, namespaces, create, *",
			want:    []string{commentPrefix + "v1 checks only read on namespaces", "# p, alice, namespaces, create, *"},
			dropped: "v1 checks only read on namespaces",
		},
		{
			name: "every action on namespaces is read",
			v1:   "p, alice, namespaces, *, dev",
			want: []string{"p, alice, namespaces, read, main/dev", "p, alice, namespaces, read-events, main/dev"},
		},
		{
			name:    "an engine is its provider, in every namespace",
			v1:      "p, alice, database-engines, read, dev/percona-postgresql-operator",
			want:    []string{"p, alice, providers, read, main/percona-postgresql"},
			changed: []string{"providers aren't namespaced in v2", "the engine percona-postgresql-operator is the provider percona-postgresql in v2"},
		},
		{
			name: "an engine pattern is the providers it matched",
			v1:   "p, alice, database-engines, read, */percona-*-operator",
			want: []string{
				"p, alice, providers, read, main/percona-xtradb-cluster",
				"p, alice, providers, read, main/percona-postgresql",
			},
			changed: []string{"no v2 provider takes over percona-server-mongodb-operator, so the rule doesn't cover it"},
		},
		{
			name:    "no provider takes over the engine",
			v1:      "p, alice, database-engines, read, */percona-server-mongodb-operator",
			want:    []string{commentPrefix + "no v2 provider takes over percona-server-mongodb-operator", "# p, alice, database-engines, read, */percona-server-mongodb-operator"},
			dropped: "no v2 provider takes over percona-server-mongodb-operator",
		},
		{
			name: "the '*' resource becomes the v1 resources it covered",
			v1:   "p, alice, *, read, dev/*",
			want: []string{
				"p, alice, providers, read, main/*",
				"p, alice, instances, read, main/dev/*",
				"p, alice, backups, read, main/dev/*",
				"p, alice, restores, read, main/dev/*",
				"p, alice, instances, read-connection, main/dev/*",
				"p, alice, backup-storages, read, main/dev/*",
				"p, alice, monitoring-destinations, read, main/dev/*",
			},
			changed: []string{"it grants none of the resources v2 added; data-import-jobs, enginefeatures/split-horizon-dns-configs have no v2 equivalent"},
		},
		{
			name:    "data import jobs",
			v1:      "p, alice, data-import-jobs, *, dev/*",
			want:    []string{commentPrefix + "v2 has no data import jobs", "# p, alice, data-import-jobs, *, dev/*"},
			dropped: "v2 has no data import jobs",
		},
		{
			name:    "split-horizon DNS",
			v1:      "p, alice, enginefeatures/split-horizon-dns-configs, read, dev/*",
			want:    []string{commentPrefix + "v2 has no split-horizon DNS", "# p, alice, enginefeatures/split-horizon-dns-configs, read, dev/*"},
			dropped: "v2 has no split-horizon DNS",
		},
		{
			name:    "pod scheduling policies",
			v1:      "p, alice, pod-scheduling-policies, read, *",
			want:    []string{commentPrefix + "v2 has no pod scheduling policies", "# p, alice, pod-scheduling-policies, read, *"},
			dropped: "v2 has no pod scheduling policies",
		},
		{
			name:    "a namespaced resource with a name only",
			v1:      "p, alice, database-clusters, read, *",
			want:    []string{commentPrefix + "it matched no object in v1, as database-clusters objects are namespace/name", "# p, alice, database-clusters, read, *"},
			dropped: "it matched no object in v1",
		},
		{
			name:    "uppercase",
			v1:      "p, alice, namespaces, read, namespaceA",
			want:    []string{commentPrefix + `names are lowercase letters, digits and '-', so "namespaceA" matched no object in v1`, "# p, alice, namespaces, read, namespaceA"},
			dropped: "matched no object in v1",
		},
		{
			name:    "two '*' in a segment",
			v1:      "p, alice, database-clusters, read, dev/*-db-*",
			want:    []string{commentPrefix + `v2 allows one '*' per segment, and "*-db-*" has more, so rewrite it by hand`, "# p, alice, database-clusters, read, dev/*-db-*"},
			dropped: "rewrite it by hand",
		},
		{
			name:    "role:admin",
			v1:      "p, role:admin, database-clusters, *, */*",
			want:    []string{commentPrefix + "role:admin is built into v2 and allows every action on every resource", "# p, role:admin, database-clusters, *, */*"},
			changed: []string{"role:admin is built into v2"},
		},
		{
			name: "comments, empty lines and role assignments are kept",
			v1:   "# team a\n\ng, alice, role:dev\ng, team-a, role:dev, ignored\n",
			want: []string{"# team a", "", "g, alice, role:dev", "g, team-a, role:dev, ignored", ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := translatePolicy(tt.v1, map[inventory.Engine]string{
				inventory.EnginePXC:        "percona-xtradb-cluster",
				inventory.EnginePostgreSQL: "percona-postgresql",
			})
			require.NoError(t, err)
			assert.Equal(t, tt.want, strings.Split(got.text, "\n"))

			if tt.dropped == "" {
				assert.Empty(t, got.dropped)
			} else {
				require.Len(t, got.dropped, 1)
				assert.Contains(t, got.dropped[0].message, tt.dropped)
			}
			for _, want := range tt.changed {
				assert.True(t, slices.ContainsFunc(got.changed, func(n lineNote) bool { return strings.Contains(n.message, want) }),
					"no change note contains %q: %v", want, got.changed,
				)
			}
		})
	}
}

func TestTranslatePolicyRejectsWhatV1Rejects(t *testing.T) {
	t.Parallel()
	// From pkg/rbac/testdata/policy-<n>-bad.csv on the v1.x branch, and
	// what v1's own validation rejects besides.
	tests := map[string]string{
		"not a policy line":      "p, role:admin, namespaces, read, *\nthis is a bad policy\nxxxxxxxxxx",
		"space in a resource":    "p, role:admin, monitoring instances, *, */*\ng, admin, role:admin",
		"role assigned to none":  "p, role:notexists, monitoring-instances, *, */*\ng, admin, role:admin",
		"five values":            "p, role:admin, monitoring-instances, *, */*, asdfasdf\ng, admin, role:admin",
		"unknown resource":       "p, alice, non-existent-resource, *, */*",
		"neither p nor g":        "a, role:admin, database-clusters, *, */*",
		"resource pattern":       "p, alice, database-*, read, */*",
		"three values":           "p, alice, database-clusters, read",
		"g without a role":       "g, alice",
		"invalid character":      "p, alice, database-clusters, read, dev/[a]",
		"indented comment":       "  # a comment",
		"missing closing quote":  `p, alice, database-clusters, read, "dev/*`,
		"trailing space in item": "p, alice, database-clusters, read, dev/* ",
	}
	for name, policy := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := translatePolicy(policy, testProviders())
			require.Error(t, err)
		})
	}
}

// TestV1ResourcesAreV2Resources checks that each v1 resource becomes a
// resource v2 serves, whose objects have the arity the translation gives
// them.
func TestV1ResourcesAreV2Resources(t *testing.T) {
	t.Parallel()
	for _, r := range v1Resources() {
		if r.gone != "" {
			assert.Empty(t, r.v2, r.name)
			continue
		}
		assert.Contains(t, rbac.AllResources, r.v2, r.name)
		switch r.name {
		case v1Namespaces, v1DatabaseEngines:
			assert.True(t, rbac.IsClusterScopedResource(r.v2), r.name)
		default:
			assert.True(t, rbac.IsClusterNamespacedResource(r.v2), r.name)
		}
	}
	for _, resource := range []string{v1PodSchedulingPolicies, v1LoadBalancerConfigs, v1DataImporters, v1DataImportJobs, v1SplitHorizonDNSConfigs} {
		assert.NotContains(t, rbac.AllResources, resource, "v2 serves %s now: translate it", resource)
	}
}

func TestIsV1Policy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		policy string
		want   bool
	}{
		{name: "v1 resources", policy: "p, role:dba, database-clusters, *, */*\ng, alice, role:dba", want: true},
		{name: "v1 resources, with CRLF", policy: "# dba\r\np, role:dba, database-clusters, *, */*\r\n\r\ng, alice, role:dba\r\n", want: true},
		{name: "v1 resources and the ones both versions have", policy: "p, alice, namespaces, read, *\np, alice, database-engines, read, */*\np, alice, backup-storages, read, */*", want: true},
		{name: "v1 resources and every resource", policy: "p, alice, *, read, *\np, alice, monitoring-instances, read, */*", want: true},
		{name: "only the resources both versions have", policy: "p, alice, namespaces, read, *\np, alice, backup-storages, read, */*"},
		{name: "a v2 policy", policy: "p, alice, namespaces, read, prod/*\np, alice, instances, read, prod/*/*"},
		{name: "v1 and v2 resources", policy: "p, alice, database-clusters, read, */*\np, alice, instances, read, */*/*"},
		{name: "a policy v1 would not load", policy: "p, role:dba, database-clusters, *, */*"},
		{name: "not a policy", policy: "x, y"},
		{name: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, IsV1Policy(tt.policy))
		})
	}

	// v1's default policy names no resource, and v2 accepts it as it is.
	for name, policy := range testPolicies(t) {
		assert.Equal(t, name != "default", IsV1Policy(policy), name)
	}
}
