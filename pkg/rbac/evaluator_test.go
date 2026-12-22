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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGlobMatch(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		value   string
		pattern string
		want    bool
	}{
		{value: "prod", pattern: "prod", want: true},
		{value: "prod", pattern: "pro", want: false},
		{value: "prod", pattern: "*", want: true},
		{value: "", pattern: "*", want: true},
		{value: "", pattern: "a", want: false},
		{value: "prod/db", pattern: "*", want: false},
		{value: "prod/db", pattern: "*/*", want: true},
		{value: "prod/", pattern: "*/*", want: true},
		{value: "/", pattern: "*/*", want: true},
		{value: "prod/ns/db", pattern: "prod/*/*", want: true},
		{value: "dev/ns/db", pattern: "prod/*/*", want: false},
		{value: "prod/team-a/db", pattern: "prod/team-*/*", want: true},
		{value: "prod/team-/db", pattern: "prod/team-*/*", want: true},
		{value: "prod/team/db", pattern: "prod/team-*/*", want: false},
		{value: "ab", pattern: "a*b", want: true},
		{value: "aXb", pattern: "a*b", want: true},
		{value: "a", pattern: "a*b", want: false},
		{value: "b", pattern: "a*b", want: false},
		{value: "aba", pattern: "a*b", want: false},
		{value: "a/b", pattern: "a*b", want: false},
		{value: "*", pattern: "*", want: true},
		{value: "*", pattern: "a*", want: false},
		{value: "*/*", pattern: "*/*", want: true},
		{value: "read-connection", pattern: "read", want: false},
		{value: "enginefeatures/split-horizon-dns-configs", pattern: "*", want: false},
		{value: "é", pattern: "*", want: true},
	}
	for _, tc := range testCases {
		t.Run(tc.pattern+" "+tc.value, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, globMatch(tc.value, tc.pattern))
			assert.Equal(t, tc.want, casbinGlobMatch(t, tc.value, tc.pattern), "Casbin disagrees")
		})
	}
}

func TestRuleSet(t *testing.T) {
	t.Parallel()
	rules := []Grant{
		{Holder: "alice", Resource: "*", Action: "read", Object: "prod"},
		{Holder: "alice", Resource: "*", Action: "read", Object: "prod/*"},
		{Holder: "alice", Resource: "instances", Action: "*", Object: "prod/dev/*"},
		{Holder: "role:dev", Resource: "instances", Action: "read", Object: "*/dev/db"},
		{Holder: "role:ops", Resource: "instances", Action: "read", Object: "*/dev/db"},
		{Holder: "role:ops", Resource: "instances", Action: "read", Object: "prod/dev/db"},
	}
	slices.SortFunc(rules, compareGrants)
	rs := newRuleSet(rules)

	testCases := []struct {
		req  Request
		want []Grant
	}{
		{
			req: Request{Resource: "instances", Action: "read", Object: "prod/dev/db"},
			want: []Grant{
				{Holder: "alice", Resource: "instances", Action: "*", Object: "prod/dev/*"},
				{Holder: "role:dev", Resource: "instances", Action: "read", Object: "*/dev/db"},
				{Holder: "role:ops", Resource: "instances", Action: "read", Object: "*/dev/db"},
				{Holder: "role:ops", Resource: "instances", Action: "read", Object: "prod/dev/db"},
			},
		},
		{
			req: Request{Resource: "instances", Action: "delete", Object: "prod/dev/web"},
			want: []Grant{
				{Holder: "alice", Resource: "instances", Action: "*", Object: "prod/dev/*"},
			},
		},
		{
			req:  Request{Resource: "instances", Action: "delete", Object: "prod/ops/web"},
			want: nil,
		},
		{
			// A node of the trie both ends a pattern and continues others.
			req:  Request{Resource: "clusters", Action: "read", Object: "prod"},
			want: []Grant{{Holder: "alice", Resource: "*", Action: "read", Object: "prod"}},
		},
		{
			req:  Request{Resource: "providers", Action: "read", Object: "prod/psmdb"},
			want: []Grant{{Holder: "alice", Resource: "*", Action: "read", Object: "prod/*"}},
		},
		{
			req:  Request{Resource: "providers", Action: "read", Object: "prod/psmdb/x"},
			want: nil,
		},
		{
			// `*` never matches a slashed resource name.
			req:  Request{Resource: "a/b", Action: "read", Object: "prod"},
			want: nil,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.req.String(), func(t *testing.T) {
			t.Parallel()
			got := rs.matching(tc.req.Resource, tc.req.Action, tc.req.Object)
			assert.Equal(t, tc.want, got)
			assert.True(t, slices.IsSortedFunc(got, compareGrants), "matching rules come in canonical order")
			assert.Equal(t, len(tc.want) > 0, rs.allows(tc.req.Resource, tc.req.Action, tc.req.Object))
		})
	}

	t.Run("candidates", func(t *testing.T) {
		t.Parallel()
		var got []Grant
		for g := range rs.candidates("instances", "read") {
			got = append(got, g)
		}
		slices.SortFunc(got, compareGrants)
		var want []Grant
		for _, g := range rules {
			if g.Resource != "*" || g.Action == "read" {
				want = append(want, g)
			}
		}
		assert.Equal(t, want, got)

		n := 0
		for range rs.candidates("instances", "read") {
			n++
			break
		}
		assert.Equal(t, 1, n, "candidates stops when asked to")
	})
}

func TestSubjectsKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, subjectsKey([]string{"alice", "dba", "devs"}), subjectsKey([]string{"devs", "alice", "dba", "devs"}),
		"the order of the subjects and repeated subjects do not matter",
	)
	assert.NotEqual(t, subjectsKey([]string{"a", "bc"}), subjectsKey([]string{"ab", "c"}))
	assert.NotEqual(t, subjectsKey([]string{"1:a"}), subjectsKey([]string{"1", "a"}))
	assert.NotEqual(t, subjectsKey([]string{""}), subjectsKey(nil))
}

func TestRuleSetCache(t *testing.T) {
	t.Parallel()

	t.Run("a snapshot resolves a set of subjects once", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "p, role:dev, instances, read, prod/dev/*\ng, dba, role:dev")
		s := a.current.Load()
		rs := s.ruleSet(User{Subject: "alice", Groups: []string{"dba", "ops"}})
		assert.Same(t, rs, s.ruleSet(User{Subject: "alice", Groups: []string{"ops", "dba", "ops"}}))
		assert.Same(t, rs, s.ruleSet(User{Subject: "dba", Groups: []string{"alice", "ops"}}),
			"the policy does not tell a subject from a group",
		)
		assert.NotSame(t, rs, s.ruleSet(User{Subject: "alice"}))
	})

	t.Run("a new snapshot starts a new cache", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "p, alice, instances, read, prod/dev/*")
		alice := User{Subject: "alice"}
		pinned := a.Pin(t.Context())
		before := a.snapshot(pinned).ruleSet(alice)

		a.reload(cmWithPolicy("p, alice, instances, read, prod/ops/*"))

		assert.Same(t, before, a.snapshot(pinned).ruleSet(alice), "a pinned context keeps its rule sets")
		after := a.snapshot(t.Context()).ruleSet(alice)
		assert.NotSame(t, before, after)
		assert.Equal(t, []Grant{{Holder: "alice", Resource: "instances", Action: "read", Object: "prod/ops/*"}}, after.Rules())
	})

	t.Run("bounded to two generations", func(t *testing.T) {
		t.Parallel()
		c := newRuleSetCache(2)
		sets := make([]*ruleSet, 6)
		for i := range sets {
			sets[i] = newRuleSet(nil)
		}
		c.put("0", sets[0])
		c.put("1", sets[1])
		c.put("2", sets[2]) // the generation is full: 0 and 1 become the previous one
		rs, ok := c.get([]byte("0"))
		require.True(t, ok)
		assert.Same(t, sets[0], rs, "a hit in the previous generation moves to the current one")
		c.put("3", sets[3]) // 2 and 0 become the previous one; 1 is dropped
		_, ok = c.get([]byte("1"))
		assert.False(t, ok, "an entry unused for a generation is dropped")
		for _, key := range []string{"0", "2", "3"} {
			_, ok := c.get([]byte(key))
			assert.True(t, ok, key)
		}
		assert.LessOrEqual(t, len(c.current)+len(c.previous), 4)
	})

	t.Run("concurrent use", func(t *testing.T) {
		t.Parallel()
		a := newTestAuthorizer(t, "p, role:dev, instances, read, prod/dev/*\ng, dba, role:dev")
		s := a.current.Load()
		s.cache = newRuleSetCache(8)
		var (
			wg     sync.WaitGroup
			denied atomic.Int64
		)
		for w := range 8 {
			wg.Go(func() {
				for i := range 500 {
					user := User{Subject: fmt.Sprintf("user-%d", (w+i)%20), Groups: []string{"dba"}}
					d, err := s.decide(user, Request{Resource: ResourceInstances, Action: ActionRead, Object: "prod/dev/db"})
					if err != nil || !d.Allowed {
						denied.Add(1)
					}
				}
			})
		}
		wg.Wait()
		assert.Zero(t, denied.Load())
	})
}

func TestPolicyHolders(t *testing.T) {
	t.Parallel()
	text := strings.Join([]string{
		"g, alice, role:a",
		"g, role:a, role:b",
		"g, role:b, role:a",
		"g, dba, role:c",
	}, "\n",
	)
	p, _, err := loadPolicy(text)
	require.NoError(t, err)
	assert.Equal(t, []string{"alice", "dba", "role:a", "role:c", "role:b"}, p.holders([]string{"alice", "dba", "alice"}))
	assert.Equal(t, []string{"nobody"}, p.holders([]string{"nobody"}))
}
