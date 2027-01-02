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

package rbac

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePolicy(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		path    string
		wantErr string
	}{
		{path: "./testdata/policy-1-good.csv"},
		{path: "./testdata/policy-2-bad.csv", wantErr: "invalid policy line 'this is a bad policy'"},
		{path: "./testdata/policy-3-bad.csv", wantErr: "invalid policy term 'monitoring destinations'"},
		{path: "./testdata/policy-4-bad.csv", wantErr: "role 'role:notexists' does not exist"},
		{path: "./testdata/policy-5-bad.csv", wantErr: "invalid policy rule size"},
		{path: "./testdata/policy-6-bad.csv", wantErr: "unknown resource name 'non-existent-resource'"},
		{path: "./testdata/policy-7-bad.csv", wantErr: "invalid policy line 'a, role:admin, instances, *, */*/*'"},
		{path: "./testdata/policy-8-bad.csv", wantErr: "unknown action 'read*'"},
		// The policy examples of spec 013 §4.9, which follow its rule that a
		// namespace a user works in is one they may read.
		{path: "./testdata/policy-9-good.csv"},
	}

	for _, tc := range testcases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			validation, err := ValidatePolicy(t.Context(), nil, tc.path)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Empty(t, validation.Dropped)
				assert.Empty(t, validation.Warnings)
				return
			}
			require.ErrorIs(t, err, errPolicySyntax)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestValidatePolicyInvalidForms pins that each invalid pattern form rejects
// the whole policy when it loads (spec 013 §4.6).
func TestValidatePolicyInvalidForms(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		name    string
		line    string
		wantErr string
	}{
		{name: "double star object", line: "p, alice, instances, read, **", wantErr: "'**' is not supported"},
		{name: "double star segment", line: "p, alice, instances, read, prod/**", wantErr: "'**' is not supported"},
		{name: "double star within segment", line: "p, alice, instances, read, prod/ns/db**", wantErr: "'**' is not supported"},
		{name: "double star resource", line: "p, alice, **, read, prod", wantErr: "'**' is not supported"},
		{name: "double star action", line: "p, alice, instances, **, prod/ns/db", wantErr: "'**' is not supported"},
		{name: "two stars in a segment", line: "p, alice, instances, read, prod/ns/a*b*", wantErr: "at most one '*' per segment"},
		{name: "question mark", line: "p, alice, instances, read, prod/ns/db?", wantErr: "the only wildcard is a single '*'"},
		{name: "character class", line: "p, alice, instances, read, prod/ns/[ab]", wantErr: "the only wildcard is a single '*'"},
		{name: "alternation", line: "p, alice, instances, read, prod/ns/{a-db}", wantErr: "the only wildcard is a single '*'"},
		{name: "escape", line: `p, alice, instances, read, prod/ns/\*`, wantErr: "the only wildcard is a single '*'"},
		{name: "empty middle segment", line: "p, alice, instances, read, prod//db", wantErr: "empty segment"},
		{name: "leading slash", line: "p, alice, instances, read, /ns/db", wantErr: "empty segment"},
		{name: "trailing slash", line: "p, alice, namespaces, read, prod/", wantErr: "empty segment"},
		{name: "global object too long", line: "p, alice, clusters, read, prod/x", wantErr: "'clusters' objects have 1 (name)"},
		{name: "cluster-scoped object too short", line: "p, alice, providers, read, *", wantErr: "'providers' objects have 2 (cluster/name)"},
		{name: "cluster-scoped object too long", line: "p, alice, plugins, use, */*/*", wantErr: "'plugins' objects have 2 (cluster/name)"},
		{name: "namespaced object too short", line: "p, alice, instances, read, */*", wantErr: "'instances' objects have 3 (cluster/namespace/name)"},
		{name: "namespaced object too long", line: "p, alice, secrets, read, */*/*/*", wantErr: "'secrets' objects have 3 (cluster/namespace/name)"},
		{name: "any resource object too long", line: "p, alice, *, read, */*/*/*", wantErr: "objects have at most 3"},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := loadPolicy(tc.line)
			require.ErrorIs(t, err, errPolicySyntax)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestValidatePolicyDropsUnsatisfiable pins that a line no DNS-1123 name can
// match is dropped and reported, while the rest of the policy loads.
func TestValidatePolicyDropsUnsatisfiable(t *testing.T) {
	t.Parallel()

	policy := strings.Join([]string{
		"p, alice, instances, read, prod/ns/db",
		"p, alice, instances, read, prod/-*/*",
		"p, alice, namespaces, read, prod/ns-",
		"p, alice, providers, read, prod:1/*",
	}, "\n",
	)
	path := filepath.Join(t.TempDir(), "policy.csv")
	require.NoError(t, os.WriteFile(path, []byte(policy), 0o600))

	validation, err := ValidatePolicy(t.Context(), nil, path)
	require.NoError(t, err)
	dropped := validation.Dropped
	assert.Equal(t, []DroppedRule{
		{
			Rule:   []string{"alice", "instances", "read", "prod/-*/*"},
			Reason: "no DNS-1123 name matches '-*': names start with an alphanumeric character",
		},
		{
			Rule:   []string{"alice", "namespaces", "read", "prod/ns-"},
			Reason: "no DNS-1123 name matches 'ns-': names end with an alphanumeric character",
		},
		{
			Rule:   []string{"alice", "providers", "read", "prod:1/*"},
			Reason: "no DNS-1123 name matches 'prod:1': names never contain ':'",
		},
	}, dropped,
	)
	assert.Equal(t,
		"'p, alice, instances, read, prod/-*/*': no DNS-1123 name matches '-*': names start with an alphanumeric character",
		dropped[0].String(),
	)

	snapshot, _, err := loadKubeOrFileSnapshot(t.Context(), nil, path)
	require.NoError(t, err)
	assert.Equal(t, []Grant{{Holder: "alice", Resource: "instances", Action: "read", Object: "prod/ns/db"}},
		snapshot.ruleSet(User{Subject: "alice"}).Rules(),
	)
}

// TestValidatePolicyDropsRemovedResources pins that a line naming a resource
// a recent release removed is dropped and reported, while the rest of the
// policy loads, so a policy written for an earlier release keeps working.
func TestValidatePolicyDropsRemovedResources(t *testing.T) {
	t.Parallel()

	policy := strings.Join([]string{
		"p, alice, instances, read, prod/ns/db",
		"p, alice, installed-extensions, read-events, */*",
		"p, alice, installed-extensions, *, prod/plugin-hub",
	}, "\n",
	)
	path := filepath.Join(t.TempDir(), "policy.csv")
	require.NoError(t, os.WriteFile(path, []byte(policy), 0o600))

	validation, err := ValidatePolicy(t.Context(), nil, path)
	require.NoError(t, err)
	reason := "the InstalledExtension resource was removed, so the line grants nothing"
	assert.Equal(t, []DroppedRule{
		{Rule: []string{"alice", "installed-extensions", "read-events", "*/*"}, Reason: reason},
		{Rule: []string{"alice", "installed-extensions", "*", "prod/plugin-hub"}, Reason: reason},
	}, validation.Dropped,
	)

	snapshot, _, err := loadKubeOrFileSnapshot(t.Context(), nil, path)
	require.NoError(t, err)
	assert.Equal(t, []Grant{{Holder: "alice", Resource: "instances", Action: "read", Object: "prod/ns/db"}},
		snapshot.ruleSet(User{Subject: "alice"}).Rules(),
	)
}

func TestCheckObjectArity(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		resource string
		object   string
		valid    bool
	}{
		{resource: "clusters", object: "*", valid: true},
		{resource: "clusters", object: "prod", valid: true},
		{resource: "clusters", object: "*/*", valid: false},
		{resource: "platform-events", object: "*", valid: true},
		{resource: "namespaces", object: "*/dev", valid: true},
		{resource: "namespaces", object: "dev", valid: false},
		{resource: "plugins", object: "*/sql-explorer", valid: true},
		{resource: "storage-classes", object: "*/*/*", valid: false},
		{resource: "instances", object: "prod/*/*", valid: true},
		{resource: "instance-presets", object: "*/*/small-*", valid: true},
		{resource: "instance-presets", object: "*/small-*", valid: false},
		{resource: "backups", object: "*/*", valid: false},
		{resource: "*", object: "*", valid: true},
		{resource: "*", object: "prod/*", valid: true},
		{resource: "*", object: "prod/*/*", valid: true},
		{resource: "*", object: "prod/*/*/*", valid: false},
	}

	for _, tc := range testcases {
		t.Run(tc.resource+":"+tc.object, func(t *testing.T) {
			t.Parallel()
			err := checkObjectArity([][]string{{"alice", tc.resource, "read", tc.object}})
			if tc.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// TestEveryResourceHasArity pins that every resource is in a scope tier, so
// the arity check never rejects a known resource for lacking one.
func TestEveryResourceHasArity(t *testing.T) {
	t.Parallel()
	for _, resource := range AllResources {
		_, ok := objectArity(resource)
		assert.True(t, ok, "resource %q is in no scope tier", resource)
	}
}

func TestUnsatisfiableSegment(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		segment     string
		satisfiable bool
	}{
		{segment: "*", satisfiable: true},
		{segment: "db", satisfiable: true},
		{segment: "0", satisfiable: true},
		{segment: "my-db", satisfiable: true},
		{segment: "my--db", satisfiable: true},
		{segment: "db-*", satisfiable: true},  // db-1
		{segment: "*-db", satisfiable: true},  // a-db
		{segment: "*-", satisfiable: false},   // ends with -
		{segment: "-*", satisfiable: false},   // starts with -
		{segment: "a*-", satisfiable: false},  // ends with -
		{segment: "-*a", satisfiable: false},  // starts with -
		{segment: "-*-", satisfiable: false},  // starts and ends with -
		{segment: "a-*-b", satisfiable: true}, // a-x-b
		{segment: "-", satisfiable: false},
		{segment: "-db", satisfiable: false},
		{segment: "db-", satisfiable: false},
		{segment: "db:1", satisfiable: false},
		{segment: "*:", satisfiable: false},
	}

	for _, tc := range testcases {
		t.Run(tc.segment, func(t *testing.T) {
			t.Parallel()
			reason := unsatisfiableSegment(tc.segment)
			if tc.satisfiable {
				assert.Empty(t, reason)
			} else {
				assert.NotEmpty(t, reason)
			}
		})
	}
}

func TestCheckResourceNames(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		policies [][]string
		valid    bool
	}{
		{
			policies: [][]string{
				{"role:admin", "instances", "create", "*"},
				{"role:admin", "monitoring-destinations", "*", "*"},
			},
			valid: true,
		},
		{
			policies: [][]string{
				{"role:admin", "instances", "create", "*"},
				{"role:admin", "monitoring-destinations", "*", "*"},
				{"role:admin", "does-not-exist", "*", "*"},
			},
			valid: false,
		},
		{
			policies: [][]string{
				{"role:ops", "monitoring-classes", "read", "*/*"},
				{"role:ops", "monitoring-destinations", "*", "*/*/*"},
				{"role:ops", "monitoring-bindings", "read", "*/*/*"},
			},
			valid: true,
		},
		{
			policies: [][]string{
				{"role:dev", "storage-classes", "read", "*/*"},
			},
			valid: true,
		},
	}

	for i, tc := range testcases {
		t.Run(fmt.Sprintf("test-%d", i), func(t *testing.T) {
			t.Parallel()
			err := checkResourceNames(tc.policies)
			if err != nil && tc.valid {
				t.Fatalf("expected no error, got %v", err)
			}
			if err == nil && !tc.valid {
				t.Fatalf("expected error, got nil")
			}
		})
	}
}

func TestCheckResourceNamesRejectsMonitoringConfigs(t *testing.T) {
	t.Parallel()

	err := checkResourceNames([][]string{
		{"role:ops", "instances", "read", "*/*/*"},
		{"role:ops", "monitoring-configs", "*", "*/*/*"},
	})

	require.EqualError(t, err, "resource name 'monitoring-configs' was removed; use 'monitoring-destinations' instead")
}

func TestCheckActionNamesRejectsDeploy(t *testing.T) {
	t.Parallel()

	err := checkActionNames([][]string{
		{"role:deployer", "instance-presets", "read", "*/*/*"},
		{"role:deployer", "instances", "deploy", "*/*/*"},
	})

	require.EqualError(t, err, "action 'deploy' was renamed; use 'create-from-preset' instead")
	require.NoError(t, checkActionNames([][]string{{"role:deployer", "instances", "create-from-preset", "*/*/*"}}))
}

func TestCheckRoles(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		roles    []string
		policies [][]string
		valid    bool
	}{
		{
			roles: []string{"role:admin", "role:viewer"},
			policies: [][]string{
				{"role:admin", "instances", "create", "*"},
				{"role:admin", "monitoring-destinations", "*", "*"},
			},
			valid: true,
		},
		{
			roles: []string{"role:admin", "role:viewer"},
			policies: [][]string{
				{"role:admin", "instances", "create", "*"},
				{"role:admin", "monitoring-destinations", "*", "*"},
				{"role:does-not-exist", "monitoring-destinations", "*", "*"},
			},
			valid: false,
		},
	}

	for i, tc := range testcases {
		t.Run(fmt.Sprintf("test-%d", i), func(t *testing.T) {
			t.Parallel()
			err := checkRoles(tc.roles, tc.policies)
			if err != nil && tc.valid {
				t.Fatalf("expected no error, got %v", err)
			}
			if err == nil && !tc.valid {
				t.Fatalf("expected error, got nil")
			}
		})
	}
}

func TestValidateTerms(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		name  string
		terms []string
		valid bool
	}{
		{
			name:  "basic policy row",
			terms: []string{"role:admin", "instances", "create", "*"},
			valid: true,
		},
		{
			name:  "email subject stays valid",
			terms: []string{"alice@example.com", "instances", "read", "prod/dev/db"},
			valid: true,
		},
		{
			name:  "dotted email subject",
			terms: []string{"jane.doe@corp.io", "backups", "read", "*/dev/*"},
			valid: true,
		},
		{
			// `+` subaddressing was accepted pre-fix (via the range) and is common
			name:  "plus-addressed email subject",
			terms: []string{"alice+everest@example.com", "instances", "read", "*"},
			valid: true,
		},
		{
			name:  "bang in subject",
			terms: []string{"role:admin!!", "instances", "create", "*"},
			valid: false,
		},
		{
			name:  "space in resource",
			terms: []string{"role:admin", "instances names", "create", "*"},
			valid: false,
		},
		{
			name:  "empty term",
			terms: []string{"role:admin", "", "create", "*"},
			valid: false,
		},
		{
			// `[` was admitted by the old `*-_` range and produces
			// ErrBadPattern at enforce time — every request 500s.
			name:  "glob class in object",
			terms: []string{"role:admin", "instances", "read", "prod/[db"},
			valid: false,
		},
		{
			name:  "range-admitted metacharacters in object",
			terms: []string{"role:admin", "instances", "read", "prod/db?;=<>@+,\\]^"},
			valid: false,
		},
		{
			name:  "at-sign in resource",
			terms: []string{"role:admin", "instances@", "read", "*"},
			valid: false,
		},
		{
			name:  "uppercase in resource",
			terms: []string{"role:admin", "Instances", "read", "*"},
			valid: false,
		},
		{
			name:  "uppercase in object",
			terms: []string{"role:admin", "instances", "read", "prod/ns/DB"},
			valid: false,
		},
		{
			name:  "single star per segment",
			terms: []string{"role:admin", "instances", "read", "*/team-*/*-db"},
			valid: true,
		},
		{
			name:  "double star in object",
			terms: []string{"role:admin", "instances", "read", "prod/**"},
			valid: false,
		},
		{
			name:  "two stars in a segment",
			terms: []string{"role:admin", "instances", "read", "*a*"},
			valid: false,
		},
		{
			name:  "empty object segment",
			terms: []string{"role:admin", "instances", "read", "prod//db"},
			valid: false,
		},
		{
			// The subject is matched by the role manager, not globMatch.
			name:  "star in subject is not a pattern",
			terms: []string{"a**b@example.com", "instances", "read", "*"},
			valid: true,
		},
		{
			name:  "too few values",
			terms: []string{"role:admin", "instances", "read"},
			valid: false,
		},
		{
			name:  "too many values",
			terms: []string{"role:admin", "instances", "read", "*", "*"},
			valid: false,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateTerms(tc.terms)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestCan(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		request []string
		can     bool
	}{
		{
			request: []string{
				"admin",
				"create",
				"instances",
				"prod/ns1/test-cluster",
			},
			can: true,
		},
		{
			request: []string{
				"admin",
				"read",
				"instances",
				"prod/ns1/test-cluster",
			},
			can: true,
		},
		{
			request: []string{
				"admin",
				"update",
				"instances",
				"prod/ns1/test-cluster",
			},
			can: true,
		},
		{
			request: []string{
				"admin",
				"update",
				"backups",
				"prod/ns1/test-backup",
			},
			can: true,
		},
		{
			request: []string{
				"alice",
				"create",
				"instances",
				"dev/ns1/test",
			},
			can: false,
		},
		{
			request: []string{
				"alice",
				"read",
				"providers",
				"prod/psmdb",
			},
			can: true,
		},
		{
			request: []string{
				"alice",
				"create",
				"instances",
				"prod/ns1/alice-cluster-1",
			},
			can: true,
		},
		{
			request: []string{
				"bob",
				"create",
				"instances",
				"prod/ns1/test",
			},
			can: false,
		},
		{
			request: []string{
				"bob",
				"create",
				"instances",
				"dev/*/*",
			},
			can: true,
		},
		{
			request: []string{
				"bob",
				"create",
				"instances",
				"dev/default/bob-1",
			},
			can: true,
		},
		// '*' and 'all' stand for every object of the resource, whatever
		// the number of segments in its objects.
		{request: []string{"admin", "read", "instances", "all"}, can: true},
		{request: []string{"admin", "*", "backups", "*"}, can: true},
		{request: []string{"alice", "read", "providers", "all"}, can: true},
		{request: []string{"alice", "read", "clusters", "*"}, can: true},
		{request: []string{"bob", "create", "instances", "all"}, can: false},
		{request: []string{"alice", "create", "instances", "*"}, can: false},
	}

	for i, tc := range testcases {
		t.Run(fmt.Sprintf("test-%d", i), func(t *testing.T) {
			t.Parallel()
			can, err := Can(context.Background(), "./testdata/policy-1-good.csv", nil, tc.request...)
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if can != tc.can {
				t.Fatalf("expected %v, got %v", tc.can, can)
			}
		})
	}
}

func TestRBACName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "ns/obj", ObjectName("ns", "obj"))
	assert.Equal(t, "ns/", ObjectName("ns", ""))
	assert.Equal(t, "/", ObjectName("", ""))
	assert.Equal(t, "ns", ObjectName("ns"))
}

// TestValidatePolicyWarnsAboutUnreadNamespaces checks a rule in a namespace
// is warned about when someone it applies to may not read the namespace:
// the UI offers only the namespaces a user may read (spec 013 §4.6, §4.9).
func TestValidatePolicyWarnsAboutUnreadNamespaces(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		policy []string
		want   []PolicyWarning
	}{
		{
			name:   "a namespace the subject may read",
			policy: []string{"p, alice, namespaces, read, prod/dev", "p, alice, instances, *, prod/dev/*"},
		},
		{
			name:   "a namespace a pattern covers",
			policy: []string{"p, alice, namespaces, read, */team-*", "p, alice, instances, read, prod/team-a*/*"},
		},
		{
			name:   "a wildcard on resources and actions",
			policy: []string{"p, alice, *, *, prod/*", "p, alice, instances, *, prod/*/*"},
		},
		{
			name:   "read through a role",
			policy: []string{"p, role:ns, namespaces, read, prod/*", "p, alice, instances, read, prod/dev/db", "g, alice, role:ns"},
		},
		{
			name:   "an unbound role, which no one holds",
			policy: []string{"p, role:dev, instances, read, prod/dev/*", "g, role:other, role:dev"},
		},
		{
			name:   "a rule on a cluster-scoped object needs no namespace",
			policy: []string{"p, alice, providers, read, prod/*"},
		},
		{
			name:   "no namespaces:read at all",
			policy: []string{"p, alice, clusters, read, prod", "p, alice, instances, read, prod/default/my-db"},
			want: []PolicyWarning{{
				Rule:   []string{"alice", "instances", "read", "prod/default/my-db"},
				Reason: "alice may not read namespace prod/default (namespaces:read), so the UI does not show it to them",
			}},
		},
		{
			name:   "a narrower namespaces:read than the rule's",
			policy: []string{"p, alice, namespaces, read, prod/team-a", "p, alice, instances, read, prod/team-*/*"},
			want: []PolicyWarning{{
				Rule:   []string{"alice", "instances", "read", "prod/team-*/*"},
				Reason: "alice may not read namespace prod/team-* (namespaces:read), so the UI does not show it to them",
			}},
		},
		{
			name:   "another cluster",
			policy: []string{"p, alice, namespaces, read, staging/*", "p, alice, instances, read, prod/dev/*"},
			want: []PolicyWarning{{
				Rule:   []string{"alice", "instances", "read", "prod/dev/*"},
				Reason: "alice may not read namespace prod/dev (namespaces:read), so the UI does not show it to them",
			}},
		},
		{
			name:   "namespaces:update is not read",
			policy: []string{"p, alice, namespaces, update, prod/*", "p, alice, instances, read, prod/dev/*"},
			want: []PolicyWarning{{
				Rule:   []string{"alice", "instances", "read", "prod/dev/*"},
				Reason: "alice may not read namespace prod/dev (namespaces:read), so the UI does not show it to them",
			}},
		},
		{
			name: "a role's rule names every group holding it without read",
			policy: []string{
				"p, role:dev, instances, *, prod/dev/*",
				"p, role:ns, namespaces, read, prod/dev",
				"g, dev-group, role:dev",
				"g, ops-group, role:dev",
				"g, ops-group, role:ns",
				"g, qa-group, role:dev",
			},
			want: []PolicyWarning{{
				Rule:   []string{"role:dev", "instances", "*", "prod/dev/*"},
				Reason: "dev-group, qa-group may not read namespace prod/dev (namespaces:read), so the UI does not show it to them",
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "policy.csv")
			require.NoError(t, os.WriteFile(path, []byte(strings.Join(tt.policy, "\n")), 0o600))
			validation, err := ValidatePolicy(t.Context(), nil, path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, validation.Warnings)
		})
	}
}
