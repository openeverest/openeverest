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
	"encoding/csv"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	"github.com/casbin/casbin/v2/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/data"
)

// The oracle is the engine the evaluator replaced: Casbin, with the model
// in data/rbac/model.conf and the policy loaded the way production loaded
// it before. It runs only in tests, which check that the evaluator answers
// as it does.

// casbinModel returns the policy model.
func casbinModel(tb testing.TB) model.Model {
	tb.Helper()
	modelData, err := fs.ReadFile(data.RBAC, "rbac/model.conf")
	require.NoError(tb, err)
	m, err := model.NewModelFromString(string(modelData))
	require.NoError(tb, err)
	return m
}

// textAdapter is a Casbin adapter that reads a policy's text, line by
// line, as the ConfigMap and file adapters did.
type textAdapter struct {
	text string
}

func (a *textAdapter) LoadPolicy(m model.Model) error {
	for line := range strings.SplitSeq(a.text, "\n") {
		if line == "" {
			continue
		}
		if err := casbinLoadPolicyLine(line, m); err != nil {
			return err
		}
	}
	return nil
}

func (a *textAdapter) SavePolicy(model.Model) error { return errors.New("not implemented") }

func (a *textAdapter) AddPolicy(string, string, []string) error { return errors.New("not implemented") }

func (a *textAdapter) RemovePolicy(string, string, []string) error {
	return errors.New("not implemented")
}

func (a *textAdapter) RemoveFilteredPolicy(string, string, int, ...string) error {
	return errors.New("not implemented")
}

// casbinLoadPolicyLine is the LoadPolicyLine production used: Casbin's,
// with the checks that keep it from panicking.
func casbinLoadPolicyLine(line string, m model.Model) error {
	if line == "" || strings.HasPrefix(line, "#") {
		return nil
	}
	r := csv.NewReader(strings.NewReader(line))
	r.Comma = ','
	r.Comment = '#'
	r.TrimLeadingSpace = true
	tokens, err := r.Read()
	if err != nil {
		return err
	}
	if len(tokens) < 2 {
		return fmt.Errorf("invalid policy line '%s'", line)
	}
	if tokens[0] != "p" && tokens[0] != "g" {
		return fmt.Errorf("invalid policy line '%s'", line)
	}
	return persist.LoadPolicyArray(tokens, m)
}

// newOracle returns a Casbin enforcer for the policy, built as production
// built it before the evaluator: load, add the admin rules, validate and
// drop the lines that never match.
func newOracle(tb testing.TB, text string) (*casbin.Enforcer, []DroppedRule, error) {
	tb.Helper()
	enf, err := casbin.NewEnforcer(casbinModel(tb), &textAdapter{text: text}, false)
	if err != nil {
		return nil, nil, err
	}
	for _, rule := range adminRules() {
		_, err := enf.AddPolicy(rule[0], rule[1], rule[2], rule[3])
		require.NoError(tb, err)
	}
	rules, err := enf.GetPolicy()
	require.NoError(tb, err)
	roles, err := enf.GetAllRoles()
	require.NoError(tb, err)
	dropped, err := validatePolicy(rules, roles)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range dropped {
		_, err := enf.RemovePolicy(d.Rule)
		require.NoError(tb, err)
	}
	return enf, dropped, nil
}

// oracleAllows answers a request as production did before the evaluator:
// one Enforce for the subject and each group.
func oracleAllows(tb testing.TB, enf *casbin.Enforcer, user User, req Request) bool {
	tb.Helper()
	for _, sub := range user.subjects() {
		ok, err := enf.Enforce(sub, req.Resource, req.Action, req.Object)
		if err != nil {
			tb.Fatalf("a valid policy must never make Enforce fail: %v", err)
		}
		if ok {
			return true
		}
	}
	return false
}

// oracleRules returns the rules the user holds, as Casbin resolves them,
// sorted.
func oracleRules(tb testing.TB, enf *casbin.Enforcer, user User) []Grant {
	tb.Helper()
	seen := make(map[Grant]struct{})
	for _, sub := range user.subjects() {
		perms, err := enf.GetImplicitPermissionsForUser(sub)
		require.NoError(tb, err)
		for _, p := range perms {
			seen[Grant{Holder: p[0], Resource: p[1], Action: p[2], Object: p[3]}] = struct{}{}
		}
	}
	out := make([]Grant, 0, len(seen))
	for g := range seen {
		out = append(out, g)
	}
	slices.SortFunc(out, compareGrants)
	return out
}

// casbinGlobMatch is the model's globMatch.
func casbinGlobMatch(tb testing.TB, value, pattern string) bool {
	tb.Helper()
	ok, err := util.GlobMatch(value, pattern)
	if err != nil {
		tb.Fatalf("globMatch(%q, %q): %v", value, pattern, err)
	}
	return ok
}

// differential loads text into the evaluator and the oracle and checks
// that both load the same policy, and answer every request alike.
func differential(tb testing.TB, text string, users []User, requests []Request) {
	tb.Helper()
	enf, oracleDropped, oracleErr := newOracle(tb, text)
	snapshot, dropped, err := newSnapshotFromText(text, true)
	if oracleErr != nil {
		require.Error(tb, err, "Casbin rejects the policy: %v", oracleErr)
		assert.Equal(tb, oracleErr.Error(), err.Error())
		return
	}
	require.NoError(tb, err)
	assert.Equal(tb, oracleDropped, dropped)
	requireSameLines(tb, enf, snapshot.policy)

	for _, user := range users {
		rs := snapshot.ruleSet(user)
		want := oracleRules(tb, enf, user)
		require.Equal(tb, want, rs.Rules(), "the rules of %v", user.subjects())
		for _, sub := range user.subjects() {
			wantRoles, err := enf.GetImplicitRolesForUser(sub)
			require.NoError(tb, err)
			assert.ElementsMatch(tb, wantRoles, snapshot.policy.rolesOf(sub), "the roles of %s", sub)
		}

		for _, req := range requests {
			allowed := oracleAllows(tb, enf, user, req)
			if rs.allows(req.Resource, req.Action, req.Object) != allowed {
				tb.Fatalf("%v %s: Casbin allows %t, the evaluator does not", user.subjects(), req, allowed)
			}

			// Explain lists the rules Casbin resolves that match req.
			var matching []Grant
			for _, g := range want {
				if casbinGlobMatch(tb, req.Resource, g.Resource) &&
					casbinGlobMatch(tb, req.Action, g.Action) &&
					casbinGlobMatch(tb, req.Object, g.Object) {
					matching = append(matching, g)
				}
			}
			if got := rs.matching(req.Resource, req.Action, req.Object); !slices.Equal(matching, got) {
				tb.Fatalf("%v %s: Casbin's rules %v match, the evaluator's %v", user.subjects(), req, matching, got)
			}
			if allowed != (len(matching) > 0) {
				tb.Fatalf("%v %s: Casbin allows %t, but its rules %v match", user.subjects(), req, allowed, matching)
			}
		}
	}
}

// requireSameLines checks that the evaluator holds the p and g lines that
// Casbin does.
func requireSameLines(tb testing.TB, enf *casbin.Enforcer, p *policy) {
	tb.Helper()
	rules, err := enf.GetPolicy()
	require.NoError(tb, err)
	want := make([]Grant, 0, len(rules))
	for _, r := range rules {
		want = append(want, Grant{Holder: r[0], Resource: r[1], Action: r[2], Object: r[3]})
	}
	slices.SortFunc(want, compareGrants)
	require.Equal(tb, want, p.rules)

	links, err := enf.GetGroupingPolicy()
	require.NoError(tb, err)
	wantLinks := make(map[[2]string]struct{})
	for _, l := range links {
		wantLinks[[2]string{l[0], l[1]}] = struct{}{}
	}
	gotLinks := make(map[[2]string]struct{})
	for member, roles := range p.roles {
		for _, role := range roles {
			gotLinks[[2]string{member, role}] = struct{}{}
		}
	}
	require.Equal(tb, wantLinks, gotLinks)
}

// vocabulary returns the subjects and object segments a policy names, to
// build requests from.
func vocabulary(text string) ([]string, []string) {
	nameSet := map[string]struct{}{"nobody": {}, "": {}}
	segmentSet := map[string]struct{}{"": {}, "*": {}, "prod": {}, "dev": {}, "x": {}, "a-b": {}, "a:b": {}, "-x": {}}
	for line := range strings.SplitSeq(text, "\n") {
		values := strings.Split(line, ",")
		for i := range values {
			values[i] = strings.TrimSpace(values[i])
		}
		switch {
		case len(values) == 3 && values[0] == "g":
			nameSet[values[1]] = struct{}{}
			nameSet[values[2]] = struct{}{}
		case len(values) == 5 && values[0] == "p":
			nameSet[values[1]] = struct{}{}
			for segment := range strings.SplitSeq(values[4], "/") {
				prefix, suffix, star := strings.Cut(segment, "*")
				segmentSet[segment] = struct{}{}
				if star {
					segmentSet[prefix+suffix] = struct{}{}
					segmentSet[prefix+"x"+suffix] = struct{}{}
					segmentSet[prefix+"x-y"+suffix] = struct{}{}
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(nameSet)), slices.Sorted(maps.Keys(segmentSet))
}

// sampleRequests returns n requests on every resource and action, with
// objects of one to four segments taken from segments.
func sampleRequests(rnd *rand.Rand, segments []string, n int) []Request {
	resources := append(slices.Clone(AllResources), "*", "unknown", "policies/roles", "")
	actions := append(slices.Clone(SupportedActions), "deploy", "")
	out := make([]Request, 0, n)
	for range n {
		object := make([]string, 1+rnd.IntN(4))
		for i := range object {
			object[i] = segments[rnd.IntN(len(segments))]
		}
		out = append(out, Request{
			Resource: resources[rnd.IntN(len(resources))],
			Action:   actions[rnd.IntN(len(actions))],
			Object:   strings.Join(object, "/"),
		})
	}
	return out
}

// sampleUsers returns every name as a subject alone, and n users with a
// subject and up to three groups.
func sampleUsers(rnd *rand.Rand, names []string, n int) []User {
	out := make([]User, 0, len(names)+n)
	for _, name := range names {
		out = append(out, User{Subject: name})
	}
	for range n {
		u := User{Subject: names[rnd.IntN(len(names))]}
		for range rnd.IntN(4) {
			u.Groups = append(u.Groups, names[rnd.IntN(len(names))])
		}
		out = append(out, u)
	}
	return out
}

// corpus is the policies the evaluator is checked against Casbin with,
// besides the good policies in testdata.
var corpus = map[string]string{ //nolint:gochecknoglobals // test corpus
	"empty": "",
	"spec 013 §4.1 table": strings.Join([]string{
		"p, alice, clusters, read, *",
		"p, alice, providers, read, */*",
		"p, alice, instances, read, */*/*",
		"p, bob, instances, read, prod/*/*",
		"p, carol, instances, read, */dev/*",
	}, "\n",
	),
	"prefix and suffix globs": strings.Join([]string{
		"p, alice, instances, *, prod/team-*/*-db",
		"p, alice, instance-presets, read, */*/small-*",
		"p, alice, namespaces, read, *-staging/*",
		"p, alice, plugins, use, */sql-*",
		"p, alice, clusters, read, a*b",
	}, "\n",
	),
	"any resource at every tier": strings.Join([]string{
		"p, alice, *, read, *",
		"p, alice, *, read, prod/*",
		"p, alice, *, *, prod/dev/*",
		"p, alice, enginefeatures/split-horizon-dns-configs, *, */*",
	}, "\n",
	),
	"roles, groups and cycles": strings.Join([]string{
		"p, role:a, instances, read, prod/a/*",
		"p, role:b, instances, read, prod/b/*",
		"p, role:c, instances, read, prod/c/*",
		"p, devs, backups, *, prod/*/*",
		"g, alice, role:a",
		"g, role:a, role:b",
		"g, role:b, role:a",
		"g, role:b, role:c",
		"g, devs, role:c",
		"g, bob, alice",
		"g, carol, carol",
		"g, , role:admin",
		"g, dave, role:c, ignored",
		"p, role:unused, clusters, read, *",
		"g, x, role:unused",
	}, "\n",
	),
	"duplicates, comments and blank lines": strings.Join([]string{
		"# a comment",
		"",
		"p, alice, instances, read, prod/*/*",
		"p, alice, instances, read, prod/*/*",
		"p,alice,instances,read,prod/*/*",
		`p, "alice", "instances", read, prod/*/*`,
		"g, bob, alice",
		"g, bob, alice",
		"p, role:admin, clusters, *, *",
	}, "\n",
	),
	"lines that never match": strings.Join([]string{
		"p, alice, instances, read, prod/ns/db",
		"p, alice, instances, read, prod/-*/*",
		"p, alice, namespaces, read, prod/ns-",
		"p, alice, providers, read, prod:1/*",
		"p, alice, clusters, read, a:b",
	}, "\n",
	),
	"invalid: bad pattern":      "p, alice, instances, read, prod/**/*",
	"invalid: bad arity":        "p, alice, instances, read, prod/*",
	"invalid: unknown resource": "p, alice, nope, read, *",
	"invalid: unknown role":     "p, role:nope, clusters, read, *",
	"invalid: rule size":        "p, alice, clusters, read",
	"invalid: g rule size":      "g, alice",
	"invalid: section":          "x, alice, clusters, read, *",
	"invalid: quote":            `p, alice, clusters, read, "*`,
	"invalid: whitespace line":  "p, alice, clusters, read, *\n   ",
	"invalid: carriage return":  "p, alice, clusters, read, *\r\n\r\n",
}

// roleChain returns a policy whose role:0 holds a rule on clusters
// through a chain of n g lines.
func roleChain(n int) string {
	lines := []string{"p, role:0, clusters, read, *", "g, user, role:" + fmt.Sprint(n)}
	for i := n; i > 0; i-- {
		lines = append(lines, fmt.Sprintf("g, role:%d, role:%d", i, i-1))
	}
	return strings.Join(lines, "\n")
}

// TestEvaluatorMatchesCasbin checks the evaluator against Casbin over the
// policy corpus: the good policies in testdata, among them the examples
// of spec 013 §4.9, and the corpus above.
func TestEvaluatorMatchesCasbin(t *testing.T) {
	t.Parallel()
	policies := maps.Clone(corpus)
	files, err := filepath.Glob("testdata/*good*.csv")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		content, err := os.ReadFile(f) //nolint:gosec // test data
		require.NoError(t, err)
		policies[f] = string(content)
	}
	// Casbin follows at most maxRoleDepth g lines.
	for _, n := range []int{maxRoleDepth - 1, maxRoleDepth, maxRoleDepth + 1, maxRoleDepth + 2} {
		policies[fmt.Sprintf("a chain of %d roles", n)] = roleChain(n)
	}

	for name, text := range policies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // reproducible test data
			names, segments := vocabulary(text)
			differential(t, text, sampleUsers(rnd, names, 12), sampleRequests(rnd, segments, 300))
		})
	}
}

// TestRoleDepth pins the depth Casbin follows roles to, which the
// evaluator keeps.
func TestRoleDepth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		depth   int
		allowed bool
	}{
		{depth: 1, allowed: true},
		{depth: maxRoleDepth, allowed: true},
		{depth: maxRoleDepth + 1, allowed: false},
	} {
		t.Run(fmt.Sprint(tc.depth), func(t *testing.T) {
			t.Parallel()
			// roleChain(n) puts role:0 n+1 links from user.
			snapshot, _, err := newSnapshotFromText(roleChain(tc.depth-1), true)
			require.NoError(t, err)
			d, err := snapshot.decide(User{Subject: "user"}, Request{Resource: ResourceClusters, Action: ActionRead, Object: "prod"})
			require.NoError(t, err)
			assert.Equal(t, tc.allowed, d.Allowed)
		})
	}
}

// TestStarLiteralLemma checks, over every short object pattern that
// validation accepts, that a valid pattern matches the literal `*` only
// if it is `*`. A request that carries `*` as a value is then matched
// only by a rule that grants everything in that position.
func TestStarLiteralLemma(t *testing.T) {
	t.Parallel()
	accepted := 0
	for _, pattern := range shortPatterns(`a-*/:`, 4) {
		if validateTerms([]string{"alice", "*", "read", pattern}) != nil {
			continue
		}
		accepted++
		assert.Equal(t, pattern == "*", globMatch("*", pattern), "pattern %q", pattern)
		assert.Equal(t, pattern == "*", casbinGlobMatch(t, "*", pattern), "pattern %q", pattern)
	}
	assert.Positive(t, accepted)
}

// shortPatterns returns every non-empty string of up to maxLen characters
// of alphabet.
func shortPatterns(alphabet string, maxLen int) []string {
	var out []string
	var generate func(prefix string)
	generate = func(prefix string) {
		if prefix != "" {
			out = append(out, prefix)
		}
		if len(prefix) == maxLen {
			return
		}
		for _, c := range alphabet {
			generate(prefix + string(c))
		}
	}
	generate("")
	return out
}

// fuzzSource turns fuzz input into choices.
type fuzzSource struct {
	data []byte
}

func (s *fuzzSource) intn(n int) int {
	if len(s.data) == 0 {
		return 0
	}
	b := s.data[0]
	s.data = s.data[1:]
	return int(b) % n
}

func (s *fuzzSource) pick(values []string) string {
	return values[s.intn(len(values))]
}

//nolint:gochecknoglobals // fuzz vocabulary
var (
	fuzzNames     = []string{"alice", "bob", "devs", "ops", "role:a", "role:b", "role:c", "role:admin", ""}
	fuzzResources = []string{
		"*", ResourceClusters, ResourcePlatformEvents, ResourceNamespaces, ResourcePlugins, ResourceProviders,
		ResourceInstances, ResourceSecrets, ResourceBackups, ResourceDatabaseClusters,
		ResourceEngineFeaturesSplitHorizonDNSConfigs, "nope",
	}
	fuzzActions = []string{
		"*", ActionRead, ActionCreate, ActionUpdate, ActionDelete, ActionUse, ActionReadConnection,
		ActionReadEvents, ActionCreateFromPreset, "deploy",
	}
	// fuzzSegments are object pattern segments: literals and globs, some
	// that no name matches, and a few that validation rejects.
	fuzzSegments = []string{
		"*", "*", "prod", "dev", "db", "p*", "*d", "pr*d", "a-*", "*-b", "a*b", "x", "-*", "*-", "a:b", "**", "?", "",
	}
	// fuzzValues are request object segments.
	fuzzValues = []string{"prod", "dev", "db", "p", "pd", "prd", "pd-x", "a-b", "a--b", "ab", "x", "*", "", "a:b", "-x", "x-", "é", "**"}
	// fuzzLines are raw lines, valid and not.
	fuzzLines = []string{"", "# comment", "   ", "p, alice", "x, a, b", `p, "a,b", clusters, read, *`, "g, bob", "g, alice, devs, extra", "\r"}
)

// generate returns the policy and the requests the fuzz input describes.
func generate(s *fuzzSource) (string, []User, []Request) {
	var lines []string
	for range 1 + s.intn(24) {
		switch s.intn(8) {
		case 0, 1:
			lines = append(lines, fmt.Sprintf("g, %s, %s", s.pick(fuzzNames), s.pick(fuzzNames)))
		case 2:
			if s.intn(4) == 0 {
				lines = append(lines, s.pick(fuzzLines))
				continue
			}
			fallthrough
		default:
			resource := s.pick(fuzzResources)
			arity, ok := objectArity(resource)
			if !ok || s.intn(16) == 0 {
				arity = 1 + s.intn(4)
			}
			object := make([]string, arity)
			for i := range object {
				object[i] = s.pick(fuzzSegments)
			}
			lines = append(lines, fmt.Sprintf("p, %s, %s, %s, %s",
				s.pick(fuzzNames), resource, s.pick(fuzzActions), strings.Join(object, "/"),
			))
		}
	}
	extra := s.intn(3)
	users := make([]User, 0, 1+extra)
	users = append(users, User{Subject: s.pick(fuzzNames)})
	for range extra {
		u := User{Subject: s.pick(fuzzNames)}
		for range s.intn(4) {
			u.Groups = append(u.Groups, s.pick(fuzzNames))
		}
		users = append(users, u)
	}
	resources := append(slices.Clone(fuzzResources), AllResources...)
	var requests []Request
	for len(s.data) > 0 && len(requests) < 64 {
		object := make([]string, s.intn(5))
		for i := range object {
			object[i] = s.pick(fuzzValues)
		}
		requests = append(requests, Request{
			Resource: s.pick(resources),
			Action:   s.pick(fuzzActions),
			Object:   strings.Join(object, "/"),
		})
	}
	return strings.Join(lines, "\n"), users, requests
}

// FuzzEvaluator checks the evaluator against Casbin over generated
// policies and requests: both must load the same policy, or reject it
// with the same error, and answer every request alike. It also checks the
// star literal lemma on every pattern of the policy.
func FuzzEvaluator(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("alice reads prod"))
	f.Add([]byte{3, 3, 7, 6, 1, 0, 1, 2, 0, 0, 3, 3, 5, 6, 1, 0, 4, 2, 1, 1, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{0, 0, 4, 1, 0, 4, 1, 0, 5, 1, 3, 3, 6, 1, 0, 7, 7, 7, 0, 4, 1, 1, 0, 6, 0, 0, 0, 0, 0, 0, 0, 0})

	f.Fuzz(func(t *testing.T, data []byte) {
		text, users, requests := generate(&fuzzSource{data: data})
		differential(t, text, users, requests)

		for line := range strings.SplitSeq(text, "\n") {
			values := strings.Split(line, ", ")
			if len(values) != 5 || values[0] != "p" || validatePattern(values[4]) != nil {
				continue
			}
			pattern := values[4]
			require.Equal(t, pattern == "*", globMatch("*", pattern), "pattern %q", pattern)
			for _, req := range requests {
				require.Equal(t, casbinGlobMatch(t, req.Object, pattern), globMatch(req.Object, pattern),
					"pattern %q, value %q", pattern, req.Object,
				)
			}
		}
	})
}

// FuzzPolicyText checks that the evaluator reads any policy text as
// Casbin does: both accept it, with the same lines, or both reject it
// with the same error; and that they answer a request alike.
func FuzzPolicyText(f *testing.F) {
	files, err := filepath.Glob("testdata/*.csv")
	require.NoError(f, err)
	for _, file := range files {
		content, err := os.ReadFile(file) //nolint:gosec // test data
		require.NoError(f, err)
		f.Add(string(content), "alice", "instances", "read", "prod/ns1/db")
	}
	for _, text := range corpus {
		f.Add(text, "bob", "clusters", "read", "prod")
	}

	f.Fuzz(func(t *testing.T, text, subject, resource, action, object string) {
		differential(t, text,
			[]User{{Subject: subject}, {Subject: "alice", Groups: []string{subject, "role:admin"}}},
			[]Request{{Resource: resource, Action: action, Object: object}},
		)
	})
}
