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
	"fmt"
	"hash/fnv"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/plugintoken"
)

func TestScopeOperation(t *testing.T) {
	t.Parallel()

	const (
		instance = "{cluster}/{namespace}/{name}"
		source   = "{cluster}/{namespace}/{source}"
	)
	createFrom := func(params map[string]string) OperationRequest {
		return OperationRequest{
			Requirements: []OperationCheck{
				{Resource: ResourceInstances, Action: ActionCreate, Object: instance},
				{Resource: ResourceInstances, Action: ActionRead, Object: source},
			},
			Params: params,
		}
	}
	sameName := func(params map[string]string) OperationRequest {
		return OperationRequest{
			Requirements: []OperationCheck{
				{Resource: ResourceInstances, Action: ActionCreate, Object: instance},
				{Resource: ResourceBackups, Action: ActionCreate, Object: instance},
			},
			Params: params,
		}
	}
	prodDev := map[string]string{"cluster": "prod", "namespace": "dev"}

	testCases := []struct {
		desc   string
		policy []string
		user   User
		req    OperationRequest
		want   ScopeResult
	}{
		{
			desc:   "each requirement granted for the whole scope, by different rules",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/*/*"},
			req:    createFrom(prodDev),
			want:   ScopeAll,
		},
		{
			desc:   "each requirement on a different resource, granted for the whole scope",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, backups, *, */dev/*"},
			req:    sameName(prodDev),
			want:   ScopeAll,
		},
		{
			desc:   "one requirement granted only on some names",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/dev/db-*"},
			req:    createFrom(prodDev),
			want:   ScopeSome,
		},
		{
			desc:   "one requirement not granted",
			policy: []string{"p, alice, instances, create, prod/dev/*"},
			req:    createFrom(prodDev),
			want:   ScopeNone,
		},
		{
			desc:   "one requirement granted only in another namespace",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/ops/*"},
			req:    createFrom(prodDev),
			want:   ScopeNone,
		},
		{
			desc:   "a shared name granted on disjoint names",
			policy: []string{"p, alice, instances, create, prod/dev/a-*", "p, alice, backups, create, prod/dev/b-*"},
			req:    sameName(prodDev),
			want:   ScopeNone,
		},
		{
			desc:   "a shared name granted on names some of which both match",
			policy: []string{"p, alice, instances, create, prod/dev/a-*", "p, alice, backups, create, prod/dev/*-z"},
			req:    sameName(prodDev),
			want:   ScopeSome,
		},
		{
			desc: "a shared name granted on disjoint names, and on one both match",
			policy: []string{
				"p, alice, instances, create, prod/dev/a-*", "p, alice, backups, create, prod/dev/b-*",
				"p, alice, backups, create, prod/dev/a-1",
			},
			req:  sameName(prodDev),
			want: ScopeSome,
		},
		{
			desc:   "a shared name granted on literals that differ",
			policy: []string{"p, alice, instances, create, prod/dev/db", "p, alice, backups, create, prod/dev/web"},
			req:    sameName(prodDev),
			want:   ScopeNone,
		},
		{
			desc:   "a shared namespace granted in different namespaces",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/ops/*"},
			req:    createFrom(map[string]string{"cluster": "prod"}),
			want:   ScopeNone,
		},
		{
			desc:   "a shared namespace granted in namespaces some of which both match",
			policy: []string{"p, alice, instances, create, prod/dev-*/*", "p, alice, instances, read, prod/*-eu/*"},
			req:    createFrom(map[string]string{"cluster": "prod"}),
			want:   ScopeSome,
		},
		{
			desc:   "every parameter bound, allowed",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/dev/db-*"},
			req:    createFrom(map[string]string{"cluster": "prod", "namespace": "dev", "name": "new", "source": "db-1"}),
			want:   ScopeAll,
		},
		{
			desc:   "every parameter bound, denied",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/dev/db-*"},
			req:    createFrom(map[string]string{"cluster": "prod", "namespace": "dev", "name": "new", "source": "web"}),
			want:   ScopeNone,
		},
		{
			desc:   "an unbound parameter given as Unbound",
			policy: []string{"p, alice, instances, create, prod/dev/*", "p, alice, instances, read, prod/*/*"},
			req:    createFrom(map[string]string{"cluster": "prod", "namespace": "dev", "name": Unbound}),
			want:   ScopeAll,
		},
		{
			desc:   "a value in a template",
			policy: []string{"p, alice, namespaces, read, prod/dev", "p, alice, instances, create, prod/dev/*"},
			req: OperationRequest{
				Requirements: []OperationCheck{
					{Resource: ResourceNamespaces, Action: ActionRead, Object: "{cluster}/dev"},
					{Resource: ResourceInstances, Action: ActionCreate, Object: "{cluster}/dev/{name}"},
				},
				Params: map[string]string{"cluster": "prod"},
			},
			want: ScopeAll,
		},
		{
			desc:   "a value in a template that no rule matches",
			policy: []string{"p, alice, namespaces, read, prod/ops", "p, alice, instances, create, prod/dev/*"},
			req: OperationRequest{
				Requirements: []OperationCheck{
					{Resource: ResourceNamespaces, Action: ActionRead, Object: "{cluster}/dev"},
					{Resource: ResourceInstances, Action: ActionCreate, Object: "{cluster}/dev/{name}"},
				},
			},
			want: ScopeNone,
		},
		{
			desc:   "a parameter named twice in one template",
			policy: []string{"p, alice, instances, read, prod/a-*/*-b"},
			req: OperationRequest{
				Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "prod/{x}/{x}"}},
			},
			want: ScopeSome,
		},
		{
			desc:   "a parameter named twice in one template, on patterns no value matches together",
			policy: []string{"p, alice, instances, read, prod/a-*/b-*"},
			req: OperationRequest{
				Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "prod/{x}/{x}"}},
			},
			want: ScopeNone,
		},
		{
			desc:   "a delegated token whose plugin declared one requirement only",
			policy: []string{"p, alice, instances, *, prod/*/*"},
			user:   delegated("alice", plugintoken.Permission{Resource: ResourceInstances, Verb: ActionCreate}),
			req:    createFrom(prodDev),
			want:   ScopeNone,
		},
		{
			desc:   "a delegated token whose plugin declared every requirement",
			policy: []string{"p, alice, instances, *, prod/*/*"},
			user: delegated("alice",
				plugintoken.Permission{Resource: ResourceInstances, Verb: ActionCreate},
				plugintoken.Permission{Resource: ResourceInstances, Verb: ActionRead},
			),
			req:  createFrom(prodDev),
			want: ScopeAll,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			a := newTestAuthorizer(t, strings.Join(tc.policy, "\n"))
			user := tc.user
			if user.Subject == "" {
				user = User{Subject: "alice"}
			}
			got, err := a.ScopeOperation(t.Context(), user, tc.req)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("enforcement disabled", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		cm := cmWithPolicy("")
		cm.Data["enabled"] = "false"
		a.reload(cm)
		got, err := a.ScopeOperation(t.Context(), User{Subject: "alice"}, createFrom(nil))
		require.NoError(t, err)
		assert.Equal(t, ScopeAll, got)
	})

	t.Run("invalid requests", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "")
		for _, tc := range []struct {
			req  OperationRequest
			want string
		}{
			{req: OperationRequest{}, want: "at least one requirement"},
			{
				req:  OperationRequest{Requirements: []OperationCheck{{Resource: "database-clusters", Action: ActionRead, Object: "{name}"}}},
				want: "no scope tier",
			},
			{
				req:  OperationRequest{Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "{cluster}/{name}"}}},
				want: "has 2 segments",
			},
			{
				req:  OperationRequest{Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "{cluster}//{name}"}}},
				want: "neither a parameter nor a value",
			},
			{
				req:  OperationRequest{Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "{cluster}/dev-*/{name}"}}},
				want: "neither a parameter nor a value",
			},
			{
				req:  OperationRequest{Requirements: []OperationCheck{{Resource: ResourceInstances, Action: ActionRead, Object: "{cluster}/{1ns}/{name}"}}},
				want: "neither a parameter nor a value",
			},
			{
				req:  createFrom(map[string]string{"cluster": "prod", "owner": "db"}),
				want: "no requirement names the parameter 'owner'",
			},
			{
				req:  createFrom(map[string]string{"cluster": "prod/dev"}),
				want: "which holds '/'",
			},
		} {
			_, err := a.ScopeOperation(t.Context(), User{Subject: "alice"}, tc.req)
			require.ErrorContains(t, err, tc.want)
		}
		_, err := a.Scope(t.Context(), User{Subject: "alice"}, ScopeRequest{Resource: ResourceInstances, Action: ActionRead, Object: []string{"prod/dev"}})
		require.ErrorContains(t, err, "which holds '/'")
	})
}

// TestJointChoiceBudget checks that a search for a joint choice of
// options that takes more than scopeSearchBudget steps gives up and
// answers that one may exist: some, never a none it has not proven.
func TestJointChoiceBudget(t *testing.T) {
	t.Parallel()
	// options returns n options per requirement on the parameter x, each
	// on its own prefix, so no two requirements can choose together.
	options := func(requirements, n int) [][][]paramPattern {
		out := make([][][]paramPattern, requirements)
		for i := range out {
			for j := range n {
				p := compileSegment(fmt.Sprintf("r%d-%d-*", i, j))
				out[i] = append(out[i], []paramPattern{{param: "x", pattern: p}})
			}
		}
		return out
	}
	assert.False(t, jointChoiceExists(options(2, 10)), "a search within the budget proves there is none")
	assert.True(t, jointChoiceExists(options(2, 100)), "a search past the budget gives up")
	assert.True(t, jointChoiceExists([][][]paramPattern{{nil}, {nil}}), "options that require nothing")
}

func TestUnionedWithOpaque(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ScopeAll, ScopeAll.UnionedWithOpaque())
	assert.Equal(t, ScopeSome, ScopeSome.UnionedWithOpaque())
	assert.Equal(t, ScopeSome, ScopeNone.UnionedWithOpaque())
}

// TestPatternsIntersect checks patternsIntersect against a search over
// every short value, for every pair of short patterns validation accepts
// and some of those it drops: it must be exact.
func TestPatternsIntersect(t *testing.T) {
	t.Parallel()
	var patterns []segmentPattern
	for _, s := range shortPatterns("ab-*", 3) {
		if validatePattern(s) == nil {
			patterns = append(patterns, compileSegment(s))
		}
	}
	// A value matching patterns of at most 3 characters, if there is one,
	// is found among the values of at most 2+1+2 characters.
	values := shortPatterns("ab-c", 5)
	intersect := func(ps ...segmentPattern) bool {
		for _, v := range values {
			if !slices.ContainsFunc(ps, func(p segmentPattern) bool { return !p.match(v) }) {
				return true
			}
		}
		return false
	}
	for _, p := range patterns {
		for _, q := range patterns {
			require.Equal(t, intersect(p, q), patternsIntersect([]segmentPattern{p, q}), "%+v and %+v", p, q)
		}
	}
	rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // reproducible test data
	for range 2000 {
		ps := make([]segmentPattern, 3+rnd.IntN(2))
		for i := range ps {
			ps[i] = patterns[rnd.IntN(len(patterns))]
		}
		require.Equal(t, intersect(ps...), patternsIntersect(ps), "%+v", ps)
	}
	assert.False(t, patternsIntersect([]segmentPattern{{}}), "no value is empty")
}

// TestScopeOperationProperties checks ScopeOperation against Decide over
// generated policies, users and operations: for an answer of none, every
// generated object is denied, and for an answer of all, every one is
// allowed. Some promises nothing, so it has no property. The objects are
// built from the pieces of the policy's patterns, so that for every choice
// of rules whose patterns some value matches together, one of them does.
func TestScopeOperationProperties(t *testing.T) {
	t.Parallel()
	counts := make(map[string]int)
	for seed := range uint64(2000) {
		c := randChooser{rand.New(rand.NewPCG(seed, 3807))} //nolint:gosec // reproducible test data
		sc := genScopeCase(c)
		got, ok := checkScopeCase(t, sc, nil, c.r)
		if !ok {
			continue
		}
		counts[string(got)]++
		if len(sc.req.Requirements) > 1 {
			counts["operation "+string(got)]++
			if got == ScopeNone && everyRequirementAlone(t, sc) != ScopeNone {
				counts["operation none, no requirement none"]++
			}
		}
	}
	t.Logf("answers: %v", counts)
	for _, k := range []string{
		"all", "some", "none", "operation all", "operation some", "operation none",
		"operation none, no requirement none",
	} {
		assert.Positive(t, counts[k], "the generator must produce %s answers", k)
	}
}

// everyRequirementAlone answers each requirement of sc alone, and
// returns none if one is none.
func everyRequirementAlone(tb testing.TB, sc scopeCase) ScopeResult {
	tb.Helper()
	snapshot, _, err := newSnapshotFromText(sc.policy, sc.enabled)
	require.NoError(tb, err)
	for _, r := range sc.req.Requirements {
		params := make(map[string]string)
		for segment := range strings.SplitSeq(r.Object, "/") {
			if param, ok := strings.CutPrefix(segment, "{"); ok {
				param = strings.TrimSuffix(param, "}")
				params[param] = sc.req.Params[param]
			}
		}
		got, err := snapshot.scopeOperation(sc.user, OperationRequest{Requirements: []OperationCheck{r}, Params: params})
		require.NoError(tb, err)
		if got == ScopeNone {
			return ScopeNone
		}
	}
	return ScopeSome
}

// FuzzScopeOperation checks the properties of TestScopeOperationProperties
// over policies, users and operations drawn from the fuzz input, against
// Decide and against Casbin.
func FuzzScopeOperation(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("alice creates from a backup"))
	f.Add([]byte{5, 1, 2, 0, 3, 1, 4, 2, 2, 0, 1, 0, 7, 3, 1, 2, 0, 0, 2, 1, 1, 0, 3, 3, 2, 1})

	f.Fuzz(func(t *testing.T, data []byte) {
		h := fnv.New64a()
		_, _ = h.Write(data)
		sc := genScopeCase(&fuzzSource{data: data})
		enf, _, err := newOracle(t, sc.policy)
		if err != nil {
			return
		}
		checkScopeCase(t, sc, enf, rand.New(rand.NewPCG(h.Sum64(), 3807))) //nolint:gosec // reproducible test data
	})
}

// chooser makes the choices of a generator.
type chooser interface {
	intn(n int) int
}

type randChooser struct {
	r *rand.Rand
}

func (c randChooser) intn(n int) int {
	return c.r.IntN(n)
}

func choose(c chooser, values []string) string {
	return values[c.intn(len(values))]
}

//nolint:gochecknoglobals // generator vocabulary
var (
	scopeSubjects  = []string{"alice", "bob", "devs", "role:a", "role:b"}
	scopeResources = []string{ResourceClusters, ResourceNamespaces, ResourceProviders, ResourceInstances, ResourceBackups}
	scopeActions   = []string{ActionRead, ActionCreate, ActionDelete}
	// scopeLiterals are literal patterns, and the values of bound
	// parameters and of templates.
	scopeLiterals = []string{"prod", "dev", "db", "a", "db-1", "a-b", "x"}
	// scopePrefixes and scopeSuffixes surround the `*` of glob patterns;
	// "-a" and "b-" make patterns that no name matches, which validation
	// drops.
	scopePrefixes = []string{"", "a", "d", "db", "a-", "-a"}
	scopeSuffixes = []string{"", "b", "1", "-1", "db", "b-"}
	scopeParamSet = []string{"c", "n", "x", "y"}
)

type scopeCase struct {
	policy  string
	enabled bool
	user    User
	req     OperationRequest
}

// genScopeCase returns a policy, a user and an operation. Most of the
// policy's rules are written for the operation's requirements and on
// patterns made from its values, so that every answer is common.
func genScopeCase(c chooser) scopeCase {
	var sc scopeCase
	named := make(map[string]struct{})
	for range 1 + c.intn(3) {
		resource := choose(c, scopeResources)
		arity, _ := objectArity(resource)
		template := make([]string, arity)
		for i := range template {
			switch {
			case c.intn(7) == 0:
				template[i] = choose(c, scopeLiterals)
			case i == 0 && arity > 1 && c.intn(4) != 0:
				template[i] = "{c}"
			default:
				template[i] = "{" + choose(c, scopeParamSet) + "}"
			}
			if strings.HasPrefix(template[i], "{") {
				named[strings.Trim(template[i], "{}")] = struct{}{}
			}
		}
		sc.req.Requirements = append(sc.req.Requirements, OperationCheck{
			Resource: resource, Action: choose(c, scopeActions), Object: strings.Join(template, "/"),
		})
	}
	sc.req.Params = make(map[string]string)
	for _, param := range slices.Sorted(maps.Keys(named)) {
		switch c.intn(5) {
		case 0, 1:
			sc.req.Params[param] = choose(c, append([]string{"*", "zz"}, scopeLiterals...))
		case 2:
			sc.req.Params[param] = Unbound
		}
	}

	// Most users hold the rules of some subjects; carol holds none.
	users := []User{
		{Subject: "alice"},
		{Subject: "alice"},
		{Subject: "bob", Groups: []string{"devs"}},
		{Subject: "bob", Groups: []string{"devs"}},
		{Subject: "carol"},
		delegated("alice",
			plugintoken.Permission{Resource: sc.req.Requirements[0].Resource, Verb: sc.req.Requirements[0].Action},
			plugintoken.Permission{Resource: choose(c, scopeResources), Verb: choose(c, scopeActions)},
		),
	}
	sc.user = users[c.intn(len(users))]
	holders := map[string][]string{"alice": {"alice", "role:a"}, "bob": {"bob", "devs", "role:b"}}[sc.user.Subject]

	lines := []string{"g, alice, role:a", "g, devs, role:b"}
	if c.intn(2) == 0 {
		lines = append(lines, "g, role:a, role:b")
	}
	for k := range 1 + c.intn(8) {
		r := sc.req.Requirements[k%len(sc.req.Requirements)]
		resource, action := r.Resource, r.Action
		template := strings.Split(r.Object, "/")
		if c.intn(4) == 0 {
			resource, action = choose(c, scopeResources), choose(c, scopeActions)
			arity, _ := objectArity(resource)
			template = make([]string, arity)
		}
		if c.intn(8) == 0 {
			resource = "*"
		}
		if c.intn(6) == 0 {
			action = "*"
		}
		object := make([]string, len(template))
		for i, segment := range template {
			value := segment
			if strings.HasPrefix(segment, "{") {
				value = sc.req.Params[strings.Trim(segment, "{}")]
			}
			object[i] = genPattern(c)
			if value != Unbound && value != "*" && c.intn(2) == 0 {
				object[i] = value
			}
		}
		subject := choose(c, scopeSubjects)
		if len(holders) > 0 && c.intn(4) != 0 {
			subject = choose(c, holders)
		}
		lines = append(lines, fmt.Sprintf("p, %s, %s, %s, %s", subject, resource, action, strings.Join(object, "/")))
	}
	sc.policy = strings.Join(lines, "\n")
	sc.enabled = c.intn(16) != 0

	return sc
}

// genPattern returns an object pattern segment: `*`, a literal, or a glob.
func genPattern(c chooser) string {
	switch c.intn(4) {
	case 0:
		return "*"
	case 1:
		return choose(c, scopeLiterals)
	default:
		return choose(c, scopePrefixes) + "*" + choose(c, scopeSuffixes)
	}
}

// maxScopeExamples is how many objects checkScopeCase checks at most for
// one answer, and maxOracleExamples how many when it asks Casbin too.
const (
	maxScopeExamples  = 1024
	maxOracleExamples = 512
)

// checkScopeCase answers sc and, for an answer of all or none, checks it
// against Decide, and against Casbin if enf is not nil, on objects in
// the scope. It reports false for a policy that does not load.
func checkScopeCase(tb testing.TB, sc scopeCase, enf *casbin.Enforcer, rnd *rand.Rand) (ScopeResult, bool) {
	tb.Helper()
	snapshot, _, err := newSnapshotFromText(sc.policy, sc.enabled)
	if err != nil {
		return "", false
	}
	got, err := snapshot.scopeOperation(sc.user, sc.req)
	require.NoError(tb, err)
	if got == ScopeSome {
		return got, true
	}

	unbound, values := scopeExamples(sc)
	check := func(assignment map[string]string) {
		allowed, oracleAllowed := true, true
		for _, r := range sc.req.Requirements {
			req := Request{Resource: r.Resource, Action: r.Action, Object: substitute(r.Object, assignment)}
			d, err := snapshot.decide(sc.user, req)
			require.NoError(tb, err)
			allowed = allowed && d.Allowed
			if enf != nil && sc.enabled {
				oracleAllowed = oracleAllowed && oracleAllows(tb, enf, sc.user, req) &&
					(sc.user.Kind != PrincipalDelegated || ActorAllows(sc.user.ActorPermissions, r.Resource, r.Action))
			}
		}
		if (got == ScopeAll) != allowed {
			tb.Fatalf("policy:\n%s\nenabled: %t\nuser: %+v\nrequirements: %+v\nparams: %v\nanswered %s, but Decide allows %v: %t",
				sc.policy, sc.enabled, sc.user, sc.req.Requirements, sc.req.Params, got, assignment, allowed,
			)
		}
		if enf != nil && sc.enabled && (got == ScopeAll) != oracleAllowed {
			tb.Fatalf("policy:\n%s\nuser: %+v\nrequirements: %+v\nparams: %v\nanswered %s, but Casbin allows %v: %t",
				sc.policy, sc.user, sc.req.Requirements, sc.req.Params, got, assignment, oracleAllowed,
			)
		}
	}

	limit := maxScopeExamples
	if enf != nil {
		limit = maxOracleExamples
	}
	total := 1
	for range unbound {
		total *= len(values)
		if total > limit {
			break
		}
	}
	assignment := maps.Clone(sc.req.Params)
	if assignment == nil {
		assignment = make(map[string]string)
	}
	if total <= limit {
		var each func(i int)
		each = func(i int) {
			if i == len(unbound) {
				check(assignment)
				return
			}
			for _, v := range values {
				assignment[unbound[i]] = v
				each(i + 1)
			}
		}
		each(0)
		return got, true
	}
	for range limit {
		for _, param := range unbound {
			assignment[param] = values[rnd.IntN(len(values))]
		}
		check(assignment)
	}
	return got, true
}

// scopeExamples returns the unbound parameters of sc, and the values to
// give them: built from the pieces of the policy's patterns and the
// template's values, so that whenever some value matches a set of the
// policy's patterns together, one of them does (patternsIntersect), and
// adversarial ones that match only part of a pattern, or are not names.
func scopeExamples(sc scopeCase) ([]string, []string) {
	named := make(map[string]struct{})
	pieces := map[string]struct{}{"": {}}
	for _, r := range sc.req.Requirements {
		for segment := range strings.SplitSeq(r.Object, "/") {
			if strings.HasPrefix(segment, "{") {
				named[strings.Trim(segment, "{}")] = struct{}{}
			} else {
				pieces[segment] = struct{}{}
			}
		}
	}
	prefixes := maps.Clone(pieces)
	suffixes := maps.Clone(pieces)
	for line := range strings.SplitSeq(sc.policy, "\n") {
		terms := strings.Split(line, ", ")
		if terms[0] != "p" {
			continue
		}
		for segment := range strings.SplitSeq(terms[len(terms)-1], "/") {
			p := compileSegment(segment)
			prefixes[p.prefix] = struct{}{}
			suffixes[p.suffix] = struct{}{}
		}
	}
	values := map[string]struct{}{"*": {}, "a.b": {}, "UP": {}, "x": {}}
	for prefix := range prefixes {
		for suffix := range suffixes {
			for _, middle := range []string{"", "x", "-"} {
				if v := prefix + middle + suffix; v != "" {
					values[v] = struct{}{}
				}
			}
		}
	}
	var unbound []string
	for _, param := range slices.Sorted(maps.Keys(named)) {
		if sc.req.Params[param] == Unbound {
			unbound = append(unbound, param)
		}
	}
	return unbound, slices.Sorted(maps.Keys(values))
}

// substitute returns template with the parameters given their values.
func substitute(template string, values map[string]string) string {
	segments := strings.Split(template, "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, "{") {
			segments[i] = values[strings.Trim(segment, "{}")]
		}
	}
	return strings.Join(segments, "/")
}
