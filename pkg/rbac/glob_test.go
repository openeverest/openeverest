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
	"strings"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newUnvalidatedEnforcer returns an enforcer with the RBAC model and one
// policy line, which is not validated, so that the forms validation rejects
// can be matched too.
func newUnvalidatedEnforcer(t *testing.T, resource, action, object string) *casbin.Enforcer {
	t.Helper()
	enf, err := casbin.NewEnforcer(casbinModel(t))
	require.NoError(t, err)
	_, err = enf.AddPolicy("alice", resource, action, object)
	require.NoError(t, err)
	return enf
}

// TestGlobMatchSemantics characterises the matching of policy patterns
// through the RBAC model's matcher, which calls Casbin's globMatch, that is
// doublestar.Match (spec 013 §4.1). Validation and the scope tiers rely on
// these semantics, most of all on a single `*` never crossing `/`: a Casbin
// or doublestar upgrade that changes any of them must fail here instead of
// silently widening every policy. The evaluator must agree on every
// pattern validation accepts.
func TestGlobMatchSemantics(t *testing.T) {
	t.Parallel()
	testcases := []struct {
		pattern string
		object  string
		match   bool
	}{
		// A single `*` matches within one segment and never crosses `/`.
		{pattern: "*", object: "prod", match: true},
		{pattern: "*", object: "prod/db", match: false},
		{pattern: "*", object: "prod/ns/db", match: false},
		{pattern: "*/*", object: "prod/db", match: true},
		{pattern: "*/*", object: "prod", match: false},
		{pattern: "*/*", object: "prod/ns/db", match: false},
		{pattern: "*/*/*", object: "prod/ns/db", match: true},
		{pattern: "*/*/*", object: "prod", match: false},
		{pattern: "*/*/*", object: "prod/db", match: false},
		{pattern: "prod/*/*", object: "prod/ns/db", match: true},
		{pattern: "prod/*/*", object: "dev/ns/db", match: false},
		{pattern: "*/dev/*", object: "prod/dev/db", match: true},
		{pattern: "*/dev/*", object: "prod/test/db", match: false},
		// Prefix and suffix globs stay within the segment too.
		{pattern: "prod/team-*/*", object: "prod/team-a/db", match: true},
		{pattern: "prod/team-*/*", object: "prod/team-a/b/db", match: false},
		{pattern: "*/*/*-db", object: "prod/ns/my-db", match: true},
		{pattern: "*/*/*-db", object: "prod/ns/db", match: false},
		{pattern: "a*b", object: "ab", match: true},
		{pattern: "a*b", object: "a-x-b", match: true},
		{pattern: "a*b", object: "a/b", match: false},
		// `*` matches the empty string, so objects must never be built
		// with an empty segment (spec 013 §4.1).
		{pattern: "*", object: "", match: true},
		{pattern: "*/*", object: "prod/", match: true},
		{pattern: "*/*", object: "/", match: true},
		{pattern: "db-*", object: "db-", match: true},
		// `*` matches a leading dot.
		{pattern: "*", object: ".hidden", match: true},
		// Literal patterns match exactly.
		{pattern: "prod/ns/db", object: "prod/ns/db", match: true},
		{pattern: "prod/ns/db", object: "prod/ns/db2", match: false},
		// The forms validation rejects. `**` crosses `/`, so a single line
		// would match objects of every arity.
		{pattern: "**", object: "prod", match: true},
		{pattern: "**", object: "prod/db", match: true},
		{pattern: "**", object: "prod/ns/db", match: true},
		{pattern: "prod/**", object: "prod", match: true},
		{pattern: "prod/**", object: "prod/ns/db", match: true},
		{pattern: "?", object: "a", match: true},
		{pattern: "[a-c]", object: "b", match: true},
		{pattern: "{a,b}", object: "b", match: true},
		{pattern: `\*`, object: "*", match: true},
		{pattern: `\*`, object: "a", match: false},
	}

	for _, tc := range testcases {
		t.Run(tc.pattern+" "+tc.object, func(t *testing.T) {
			t.Parallel()
			enf := newUnvalidatedEnforcer(t, "instances", "read", tc.pattern)
			ok, err := enf.Enforce("alice", "instances", "read", tc.object)
			require.NoError(t, err)
			assert.Equal(t, tc.match, ok)
			if validatePattern(tc.pattern) == nil {
				assert.Equal(t, tc.match, globMatch(tc.object, tc.pattern), "the evaluator disagrees")
			}
		})
	}

	t.Run("resource and action terms", func(t *testing.T) {
		t.Parallel()
		enf := newUnvalidatedEnforcer(t, "*", "*", "*")
		for _, resource := range AllResources {
			ok, err := enf.Enforce("alice", resource, "read", "prod")
			require.NoError(t, err)
			assert.Equal(t, !strings.Contains(resource, "/"), ok, "'*' must match resource %q unless it is slashed", resource)
			assert.Equal(t, ok, globMatch(resource, "*"), "the evaluator disagrees on resource %q", resource)
		}
		for _, action := range SupportedActions {
			ok, err := enf.Enforce("alice", "clusters", action, "prod")
			require.NoError(t, err)
			assert.True(t, ok, "'*' must match action %q", action)
		}
		// The slash convention (spec 013 §4.2): `*` never matches a slashed
		// resource name.
		ok, err := enf.Enforce("alice", "policies/roles", "read", "prod")
		require.NoError(t, err)
		assert.False(t, ok)
		assert.False(t, globMatch("policies/roles", "*"))

		enf = newUnvalidatedEnforcer(t, "instances", "read", "*/*/*")
		ok, err = enf.Enforce("alice", "instances", "read-connection", "prod/ns/db")
		require.NoError(t, err)
		assert.False(t, ok, "read must not match read-connection")
		assert.False(t, globMatch("read-connection", "read"))
	})

	t.Run("malformed pattern fails enforce", func(t *testing.T) {
		t.Parallel()
		enf := newUnvalidatedEnforcer(t, "instances", "read", "prod/[db")
		_, err := enf.Enforce("alice", "instances", "read", "prod/db")
		require.Error(t, err)
	})
}

// TestValidatedPatternsKeepArity checks every short object pattern over an
// alphabet of glob metacharacters: each one validation accepts must be
// usable by the matcher without error, and must match only objects with as
// many segments as it has. This is the property arity validation relies on.
// The evaluator must match exactly the objects Casbin's globMatch does.
func TestValidatedPatternsKeepArity(t *testing.T) {
	t.Parallel()

	const alphabet = `a-*/?[]{}\:`
	const maxLen = 4
	var patterns []string
	var generate func(prefix string)
	generate = func(prefix string) {
		if prefix != "" {
			patterns = append(patterns, prefix)
		}
		if len(prefix) == maxLen {
			return
		}
		for _, c := range alphabet {
			generate(prefix + string(c))
		}
	}
	generate("")

	// Every object of one to four segments out of these.
	segments := []string{"a", "aa", "a-a", "b"}
	objects := make([]string, 0, 4+16+64+256)
	level := []string{""}
	for range 4 {
		next := make([]string, 0, len(level)*len(segments))
		for _, prefix := range level {
			for _, s := range segments {
				o := s
				if prefix != "" {
					o = prefix + "/" + s
				}
				next = append(next, o)
			}
		}
		objects = append(objects, next...)
		level = next
	}

	accepted := 0
	for _, pattern := range patterns {
		if validateTerms([]string{"alice", "*", "read", pattern}) != nil {
			continue
		}
		accepted++
		arity := strings.Count(pattern, "/") + 1
		for _, object := range objects {
			ok, err := util.GlobMatch(object, pattern)
			require.NoError(t, err, "pattern %q, object %q", pattern, object)
			assert.Equal(t, ok, globMatch(object, pattern), "the evaluator disagrees: pattern %q, object %q", pattern, object)
			if ok {
				assert.Equal(t, arity, strings.Count(object, "/")+1,
					"pattern %q matches object %q of another arity", pattern, object,
				)
			}
		}
	}
	assert.Positive(t, accepted)
}
