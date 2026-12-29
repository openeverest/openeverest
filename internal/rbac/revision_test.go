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
	"bytes"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
)

//nolint:gochecknoglobals // test fixtures
var (
	testRevisionKey  = bytes.Repeat([]byte{0x5a}, minRevisionKeyLength)
	otherRevisionKey = bytes.Repeat([]byte{0xa5}, minRevisionKeyLength)
)

// revisionAuthorizer returns an Authorizer for policy, with enforcement
// enabled, that computes revisions with key.
func revisionAuthorizer(t *testing.T, policy string, key []byte) *PolicyAuthorizer {
	t.Helper()
	return newTestAuthorizer(t, policy, WithRevisionKey(key))
}

func revisionOf(t *testing.T, a Authorizer, user User) Revision {
	t.Helper()
	rev, err := a.Revision(t.Context(), user)
	require.NoError(t, err)
	return rev
}

func disabled(policy string) *corev1.ConfigMap {
	cm := cmWithPolicy(policy)
	cm.Data["enabled"] = "false"
	return cm
}

const revisionTestPolicy = `
p, role:dev, instances, read, prod/dev/*
p, role:dev, backups, *, prod/dev/*
p, alice, clusters, read, prod
g, alice, role:dev
p, ops, instances, *, prod/*/*
p, bob, instances, read, staging/*/*
`

func TestNewAuthorizerRejectsAShortRevisionKey(t *testing.T) {
	t.Parallel()
	client := fakeclient.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: common.EverestRBACConfigMapName},
			Data:       map[string]string{"enabled": "true", "policy.csv": ""},
		}).
		Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)

	for _, key := range [][]byte{{}, testRevisionKey[:minRevisionKeyLength-1]} {
		_, err := NewAuthorizer(t.Context(), k, zap.NewNop().Sugar(), WithRevisionKey(key))
		require.Error(t, err, "a %d-byte key", len(key))
	}
}

// TestRevisionIsOpaque checks that a revision is a fixed-length,
// header-safe value that depends on the key: without it, nobody can
// compute one, or tell what it was computed from.
func TestRevisionIsOpaque(t *testing.T) {
	t.Parallel()
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	base64url := regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	users := []User{
		{Subject: "alice", Groups: []string{"ops"}},
		{Subject: "bob"},
		{Subject: "nobody"},
		delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead}),
	}
	for _, u := range users {
		rev := revisionOf(t, a, u)
		assert.Regexp(t, base64url, string(rev), "the revision of %+v", u)
	}

	other := revisionAuthorizer(t, revisionTestPolicy, otherRevisionKey)
	for _, u := range users {
		assert.NotEqual(t, revisionOf(t, a, u), revisionOf(t, other, u),
			"another key gives another revision for %+v", u,
		)
	}
}

// TestRevisionIsIdenticalAcrossReplicas checks that Authorizers that load
// the same policy with the same key, as replicas do, compute the same
// revisions, however the policy orders its lines.
func TestRevisionIsIdenticalAcrossReplicas(t *testing.T) {
	t.Parallel()
	lines := strings.Split(strings.TrimSpace(revisionTestPolicy), "\n")
	reversed := slices.Clone(lines)
	slices.Reverse(reversed)
	replica1 := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	replica2 := revisionAuthorizer(t, strings.Join(reversed, "\n"), testRevisionKey)

	for _, u := range []User{
		{Subject: "alice", Groups: []string{"ops"}},
		{Subject: "bob"},
		{Subject: "nobody"},
		delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead}),
	} {
		assert.Equal(t, revisionOf(t, replica1, u), revisionOf(t, replica2, u),
			"the revision of %+v", u,
		)
	}
}

// TestRevisionKeyRotationChangesEveryValue checks that a new key changes
// every revision, and that a rotated key computes stable values again.
func TestRevisionKeyRotationChangesEveryValue(t *testing.T) {
	t.Parallel()
	before := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	after := revisionAuthorizer(t, revisionTestPolicy, otherRevisionKey)
	afterReplica := revisionAuthorizer(t, revisionTestPolicy, otherRevisionKey)

	for _, u := range []User{{Subject: "alice"}, {Subject: "bob"}, {Subject: "nobody"}} {
		assert.NotEqual(t, revisionOf(t, before, u), revisionOf(t, after, u))
		assert.Equal(t, revisionOf(t, after, u), revisionOf(t, afterReplica, u))
	}
}

// TestRevisionChangesOnlyWithEffectiveAccess checks that alice's revision
// changes with an edit that changes what alice may do, and with no other.
func TestRevisionChangesOnlyWithEffectiveAccess(t *testing.T) {
	t.Parallel()
	const base = `
p, role:dev, instances, read, prod/dev/*
p, alice, clusters, read, prod
g, alice, role:dev
`
	alice := User{Subject: "alice", Groups: []string{"ops", "qa"}}
	tests := []struct {
		name    string
		policy  string
		user    User
		changes bool
	}{
		{
			name:   "the groups in another order",
			policy: base,
			user:   User{Subject: "alice", Groups: []string{"qa", "ops", "qa"}},
		},
		{
			name: "the same rule through another role",
			policy: `
p, role:reader, instances, read, prod/dev/*
p, alice, clusters, read, prod
g, alice, role:reader
`,
		},
		{
			name:   "the same rule twice, through a group",
			policy: base + "p, ops, instances, read, prod/dev/*\n",
		},
		{
			name:   "the same rule held directly too",
			policy: base + "p, alice, instances, read, prod/dev/*\n",
		},
		{
			name:   "a rule another one covers",
			policy: base + "p, alice, instances, read, prod/dev/db-*\n",
		},
		{
			name:   "a rule for a group alice is not in",
			policy: base + "p, admins, instances, *, */*/*\n",
		},
		{
			name:   "a role alice does not hold",
			policy: base + "p, role:ops, instances, delete, prod/dev/*\ng, bob, role:ops\n",
		},
		{
			name:    "a rule for alice",
			policy:  base + "p, alice, instances, update, prod/dev/*\n",
			changes: true,
		},
		{
			name:    "a rule for a group alice is in",
			policy:  base + "p, qa, backups, read, prod/dev/*\n",
			changes: true,
		},
		{
			name:    "a rule for a role alice holds",
			policy:  base + "p, role:dev, backups, read, prod/dev/*\n",
			changes: true,
		},
		{
			name:    "a role for alice",
			policy:  base + "p, role:ops, instances, delete, prod/dev/*\ng, alice, role:ops\n",
			changes: true,
		},
		{
			name:    "a rule that covers one alice holds",
			policy:  base + "p, alice, instances, read, prod/*/*\n",
			changes: true,
		},
		{
			name: "a rule alice holds narrowed",
			policy: `
p, role:dev, instances, read, prod/dev/db-*
p, alice, clusters, read, prod
g, alice, role:dev
`,
			changes: true,
		},
		{
			name: "a rule alice holds removed",
			policy: `
p, alice, clusters, read, prod
g, alice, role:dev
`,
			changes: true,
		},
		{
			name:    "the admin role",
			policy:  base + "g, alice, role:admin\n",
			changes: true,
		},
	}
	want := revisionOf(t, revisionAuthorizer(t, base, testRevisionKey), alice)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			user := alice
			if tc.user.Subject != "" {
				user = tc.user
			}
			got := revisionOf(t, revisionAuthorizer(t, tc.policy, testRevisionKey), user)
			if tc.changes {
				assert.NotEqual(t, want, got)
			} else {
				assert.Equal(t, want, got)
			}
		})
	}
}

// TestRevisionHidesOtherUsersEdits checks that edits to bob's access,
// however they are made, never change alice's revision, while they change
// bob's.
func TestRevisionHidesOtherUsersEdits(t *testing.T) {
	t.Parallel()
	alice := User{Subject: "alice", Groups: []string{"dev"}}
	bob := User{Subject: "bob", Groups: []string{"ops"}}
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)

	edits := []string{
		"p, bob, instances, delete, staging/*/*",
		"p, ops, secrets, read, prod/*/*",
		"g, bob, role:admin",
		"p, role:ops, backups, read, */*/*\ng, ops, role:ops",
	}
	for _, edit := range edits {
		aliceBefore := revisionOf(t, a, alice)
		bobBefore := revisionOf(t, a, bob)
		a.reload(cmWithPolicy(revisionTestPolicy + edit))
		assert.Equal(t, aliceBefore, revisionOf(t, a, alice), "alice's revision after %q", edit)
		assert.NotEqual(t, bobBefore, revisionOf(t, a, bob), "bob's revision after %q", edit)
	}
}

// TestRevisionFollowsEnforcement checks that disabling enforcement, which
// allows every request, changes a revision, and that while it is disabled
// a policy edit does not.
func TestRevisionFollowsEnforcement(t *testing.T) {
	t.Parallel()
	alice := User{Subject: "alice"}
	plugin := delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead})
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	enabled := revisionOf(t, a, alice)
	enabledPlugin := revisionOf(t, a, plugin)

	a.reload(disabled(revisionTestPolicy))
	off := revisionOf(t, a, alice)
	offPlugin := revisionOf(t, a, plugin)
	assert.NotEqual(t, enabled, off)
	assert.NotEqual(t, enabledPlugin, offPlugin)
	assert.Equal(t, off, revisionOf(t, a, User{Subject: "nobody"}),
		"with enforcement disabled every user may do the same",
	)

	a.reload(disabled(revisionTestPolicy + "p, alice, secrets, read, */*/*"))
	assert.Equal(t, off, revisionOf(t, a, alice), "a policy edit while enforcement is disabled")
	assert.Equal(t, offPlugin, revisionOf(t, a, plugin))

	a.reload(cmWithPolicy(revisionTestPolicy))
	assert.Equal(t, enabled, revisionOf(t, a, alice), "enabling enforcement again")
}

// TestRevisionFollowsSubjectKind checks that a delegated token and its
// user differ in revision even when they may do the same.
func TestRevisionFollowsSubjectKind(t *testing.T) {
	t.Parallel()
	a := revisionAuthorizer(t, "p, alice, instances, read, prod/dev/*", testRevisionKey)
	user := User{Subject: "alice"}
	plugin := delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead})

	grants, err := a.snapshot(t.Context()).grants(plugin)
	require.NoError(t, err)
	userGrants, err := a.snapshot(t.Context()).grants(user)
	require.NoError(t, err)
	require.Equal(t, userGrants, grants, "the token holds what its user does")

	assert.NotEqual(t, revisionOf(t, a, user), revisionOf(t, a, plugin))
	assert.Equal(t, revisionOf(t, a, user), revisionOf(t, a, User{Subject: "alice", Kind: PrincipalUser}),
		"a user without a kind is a user",
	)
}

// TestRevisionFollowsDelegatedNarrowing checks that a delegated token's
// revision follows what its acting plugin declared, as far as it narrows
// what the token may do.
func TestRevisionFollowsDelegatedNarrowing(t *testing.T) {
	t.Parallel()
	readInstances := plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead}
	readBackups := plugintoken.Permission{Resource: ResourceBackups, Verb: ActionRead}
	readSecrets := plugintoken.Permission{Resource: ResourceSecrets, Verb: ActionRead}
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	rev := func(declared ...plugintoken.Permission) Revision {
		return revisionOf(t, a, delegated("alice", declared...))
	}

	base := rev(readInstances)
	assert.NotEqual(t, base, rev(readInstances, readBackups), "declaring a permission alice holds")
	assert.NotEqual(t, base, rev(), "declaring nothing")
	assert.Equal(t, base, rev(readInstances, readSecrets), "declaring a permission alice does not hold")
	assert.Equal(t, rev(readInstances, readBackups), rev(readBackups, readInstances, readBackups),
		"the order of the declared permissions",
	)

	a.reload(disabled(revisionTestPolicy))
	assert.NotEqual(t, rev(readInstances), rev(readInstances, readSecrets),
		"with enforcement disabled, every declared permission counts",
	)
}

// TestRevisionIsTakenFromThePinnedSnapshot checks that a revision answers
// from the snapshot a context pins, like every other answer.
func TestRevisionIsTakenFromThePinnedSnapshot(t *testing.T) {
	t.Parallel()
	alice := User{Subject: "alice"}
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	before := revisionOf(t, a, alice)
	pinned := a.Pin(t.Context())

	a.reload(cmWithPolicy(revisionTestPolicy + "p, alice, secrets, read, prod/*/*"))

	got, err := a.Revision(pinned, alice)
	require.NoError(t, err)
	assert.Equal(t, before, got, "a pinned context answers from its snapshot")
	assert.NotEqual(t, before, revisionOf(t, a, alice), "an unpinned one from the current one")
}

// TestRevisionIsCached checks that a revision is computed once per
// snapshot, set of subjects and principal, and again in a new snapshot.
func TestRevisionIsCached(t *testing.T) {
	t.Parallel()
	alice := User{Subject: "alice", Groups: []string{"ops", "dev"}}
	a := revisionAuthorizer(t, revisionTestPolicy, testRevisionKey)
	first := revisionOf(t, a, alice)
	plugin := delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead})
	plugin.Groups = alice.Groups
	firstPlugin := revisionOf(t, a, plugin)

	rs := a.current.Load().ruleSet(alice)
	assert.Len(t, rs.revisions.revisions, 2, "one revision for the user, one for the token")

	// Answers from the cache cannot see a new key: only a computation
	// would.
	a.revisionKey = otherRevisionKey
	reordered := User{Subject: "alice", Groups: []string{"dev", "ops", "not-in-the-policy"}}
	assert.Equal(t, first, revisionOf(t, a, reordered),
		"the same snapshot and subjects answer from the cache",
	)
	assert.Equal(t, firstPlugin, revisionOf(t, a, plugin))
	assert.Len(t, rs.revisions.revisions, 2)

	a.reload(cmWithPolicy(revisionTestPolicy))
	assert.NotEqual(t, first, revisionOf(t, a, alice), "a new snapshot computes it again")
}

func TestRevisionCacheIsBounded(t *testing.T) {
	t.Parallel()
	var c revisionCache
	computed := 0
	compute := func() Revision {
		computed++
		return "rev"
	}
	for i := range maxCachedRevisions + 10 {
		c.get(string(rune('a'+i)), compute)
	}
	assert.Len(t, c.revisions, maxCachedRevisions)
	assert.Equal(t, maxCachedRevisions+10, computed)

	c.get("a", compute)
	assert.Equal(t, maxCachedRevisions+10, computed, "a cached key is not computed again")
}

func TestEffectiveRules(t *testing.T) {
	t.Parallel()
	rules := []Grant{
		{Holder: "role:b", Resource: "instances", Action: "read", Object: "prod/dev/db"},
		{Holder: "role:a", Resource: "instances", Action: "read", Object: "prod/dev/*"},
		{Holder: "alice", Resource: "instances", Action: "read", Object: "prod/dev/*"},
		{Holder: "alice", Resource: "instances", Action: "*", Object: "staging/*/*"},
		{Holder: "alice", Resource: "instances", Action: "update", Object: "staging/dev/*"},
		{Holder: "alice", Resource: "instances", Action: "update", Object: "staging/dev/x/y"},
		{Holder: "alice", Resource: "backups", Action: "read", Object: "prod/dev/*"},
	}
	want := []Grant{
		{Resource: "backups", Action: "read", Object: "prod/dev/*"},
		{Resource: "instances", Action: "*", Object: "staging/*/*"},
		{Resource: "instances", Action: "read", Object: "prod/dev/*"},
		{Resource: "instances", Action: "update", Object: "staging/dev/x/y"},
	}
	assert.Equal(t, want, effectiveRules(rules))
}

// TestEffectiveRulesMatchesPairwise checks the indexed search for covered
// rules against comparing every pair of rules, over random rule sets.
func TestEffectiveRulesMatchesPairwise(t *testing.T) {
	t.Parallel()
	resources := []string{"*", ResourceInstances, ResourceBackups, ResourceEngineFeaturesSplitHorizonDNSConfigs}
	actions := []string{"*", ActionRead, ActionUpdate}
	objects := []string{
		"*", "a", "*/*", "a/*", "a/b", "*/b", "a*/b", "ab/*", "*/*/*", "a/*/*",
		"a/b/*", "a/b/c", "*/b/*", "a/*/c", "a/b/c*", "a/b/*c", "a/b/x*c", "ab*/b/c",
	}
	pairwise := func(rules []Grant) []Grant {
		var out []Grant
		for i, r := range rules {
			covered := false
			for j, o := range rules {
				if i != j && patternCovers(o.Resource, r.Resource) && patternCovers(o.Action, r.Action) &&
					patternCovers(o.Object, r.Object) {
					covered = true
				}
			}
			if !covered {
				out = append(out, r)
			}
		}
		return out
	}
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a reproducible test corpus
	for range 2000 {
		rules := make([]Grant, rnd.IntN(12))
		for i := range rules {
			rules[i] = Grant{
				Holder:   "h",
				Resource: resources[rnd.IntN(len(resources))],
				Action:   actions[rnd.IntN(len(actions))],
				Object:   objects[rnd.IntN(len(objects))],
			}
		}
		distinct := make([]Grant, 0, len(rules))
		for _, r := range rules {
			distinct = append(distinct, Grant{Resource: r.Resource, Action: r.Action, Object: r.Object})
		}
		slices.SortFunc(distinct, compareGrants)
		distinct = slices.Compact(distinct)
		want := pairwise(distinct)
		got := effectiveRules(rules)
		if len(want) == 0 {
			assert.Empty(t, got, "%v", rules)
		} else {
			assert.Equal(t, want, got, "%v", rules)
		}
	}
}

// TestPatternCovers checks patternCovers against what the patterns
// match, over every pattern and value of up to three characters from a
// small alphabet.
func TestPatternCovers(t *testing.T) {
	t.Parallel()
	alphabet := []string{"a", "b", "/"}
	var words []string
	var grow func(prefix string, n int)
	grow = func(prefix string, n int) {
		words = append(words, prefix)
		if n == 0 {
			return
		}
		for _, c := range alphabet {
			grow(prefix+c, n-1)
		}
	}
	grow("", 4)
	var patterns []string
	for _, w := range words {
		if len(w) > 3 {
			continue
		}
		patterns = append(patterns, w)
		for i := 0; i <= len(w); i++ {
			p := w[:i] + "*" + w[i:]
			if validatePattern(p) == nil {
				patterns = append(patterns, p)
			}
		}
	}
	// Values up to three characters longer than any pattern, with a
	// character no pattern has, tell them apart.
	var values []string
	var growValues func(prefix string, n int)
	growValues = func(prefix string, n int) {
		values = append(values, prefix)
		if n == 0 {
			return
		}
		for _, c := range []string{"a", "b", "c", "/"} {
			growValues(prefix+c, n-1)
		}
	}
	growValues("", 6)

	matches := make(map[string]map[string]bool, len(patterns))
	for _, p := range patterns {
		matches[p] = make(map[string]bool)
		for _, v := range values {
			if globMatch(v, p) {
				matches[p][v] = true
			}
		}
	}
	for _, g := range patterns {
		for _, s := range patterns {
			want := true
			for v := range maps.Keys(matches[s]) {
				if !matches[g][v] {
					want = false
					break
				}
			}
			assert.Equal(t, want, patternCovers(g, s), "%q covers %q", g, s)
		}
	}
}

// TestVocabularyVersion checks that the vocabulary version follows the
// vocabulary's content, not its order.
func TestVocabularyVersion(t *testing.T) {
	t.Parallel()
	resources := []string{ResourceInstances, ResourceClusters}
	actions := []string{ActionRead, ActionCreate}
	paths := map[string]string{"/clusters": ResourceClusters}
	base := digestVocabulary(resources, actions, paths)

	assert.Equal(t, base, digestVocabulary(
		[]string{ResourceClusters, ResourceInstances, ResourceClusters}, []string{ActionCreate, ActionRead}, paths,
	))
	assert.NotEqual(t, base, digestVocabulary(slices.Concat(resources, []string{ResourceSecrets}), actions, paths), "a resource added")
	assert.NotEqual(t, base, digestVocabulary(resources, slices.Concat(actions, []string{ActionUse}), paths), "an action added")
	assert.NotEqual(t, base, digestVocabulary(resources, actions, map[string]string{"/clusters": ResourceInstances}),
		"a path checked as another resource",
	)
	assert.Equal(t, digestVocabulary(AllResources, SupportedActions, resourcePathMap), vocabularyVersion())
}
