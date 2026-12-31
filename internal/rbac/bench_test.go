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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The benchmarks measure the checks of one API request or event through
// the Authorizer, in ns/op of one goroutine, so ns/op is CPU time. The
// budgets of openeverest#3806: a 256-item review takes at most 5 ms, and
// authorizing a LIST at most 10 ms with 5,000 rules.
//
// "warm" runs find the caller's rule set cached, as every request after
// the first does until the policy changes; "cold" runs resolve it first,
// as the first request after a policy change does.

// teamPolicy returns a policy of teams rules: team i holds ten rules on
// namespace ns-i of cluster c<i mod 10>, through role:team-i, which group
// group-i is bound to.
func teamPolicy(teams int) string {
	var b strings.Builder
	for i := range teams {
		role := fmt.Sprintf("role:team-%d", i)
		cluster := fmt.Sprintf("c%d", i%10)
		ns := fmt.Sprintf("%s/ns-%d", cluster, i)
		for _, rule := range [][3]string{
			{ResourceInstances, ActionRead, ns + "/*"},
			{ResourceInstances, ActionCreate, ns + "/*"},
			{ResourceInstances, ActionUpdate, ns + "/*"},
			{ResourceInstances, ActionDelete, ns + "/*"},
			{ResourceBackups, ActionRead, ns + "/*"},
			{ResourceBackups, ActionCreate, ns + "/*"},
			{ResourceRestores, ActionRead, ns + "/*"},
			{ResourceSecrets, ActionRead, ns + "/*"},
			{ResourceSecrets, ActionUse, ns + "/*-credentials"},
			{ResourceNamespaces, ActionRead, ns},
		} {
			fmt.Fprintf(&b, "p, %s, %s, %s, %s\n", role, rule[0], rule[1], rule[2])
		}
		fmt.Fprintf(&b, "g, group-%d, %s\n", i, role)
	}
	return b.String()
}

// groups returns group-0 to group-<n-1>.
func groups(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("group-%d", i)
	}
	return out
}

func benchAuthorizer(b *testing.B, policy string) *PolicyAuthorizer {
	b.Helper()
	snapshot, _, err := newSnapshotFromText(policy, true)
	require.NoError(b, err)
	a := &PolicyAuthorizer{}
	a.current.Store(snapshot)
	return a
}

// decideAll checks every request and returns how many are allowed.
func decideAll(ctx context.Context, b *testing.B, a Authorizer, user User, reqs []Request) int {
	b.Helper()
	allowed := 0
	for _, req := range reqs {
		d, err := a.Decide(ctx, user, req)
		if err != nil {
			b.Fatal(err)
		}
		if d.Allowed {
			allowed++
		}
	}
	return allowed
}

// runWarmAndCold runs the checks of one request, with the caller's rule
// set cached and resolved first.
func runWarmAndCold(b *testing.B, a *PolicyAuthorizer, user User, reqs []Request, wantAllowed int) {
	b.Helper()
	b.Run("warm", func(b *testing.B) {
		ctx := a.Pin(b.Context())
		require.Equal(b, wantAllowed, decideAll(ctx, b, a, user, reqs))
		b.ReportAllocs()
		for b.Loop() {
			decideAll(ctx, b, a, user, reqs)
		}
	})
	b.Run("cold", func(b *testing.B) {
		s := a.current.Load()
		ctx := a.Pin(b.Context())
		b.ReportAllocs()
		for b.Loop() {
			s.cache = newRuleSetCache(ruleSetCacheGeneration)
			decideAll(ctx, b, a, user, reqs)
		}
	})
}

// BenchmarkReview256 is a 256-item self-access review: 8 resources, 8
// actions and 4 objects, for a user in 10 groups, with 5,000 rules.
func BenchmarkReview256(b *testing.B) {
	a := benchAuthorizer(b, teamPolicy(500))
	user := User{Subject: "alice", Groups: groups(10)}
	resources := []struct {
		resource string
		objects  []string
	}{
		{ResourceInstances, []string{"c0/ns-0/db", "c1/ns-1/db", "c0/ns-10/db", "c9/ns-499/db"}},
		{ResourceBackups, []string{"c0/ns-0/db", "c2/ns-2/db", "c0/ns-20/db", "c9/ns-499/db"}},
		{ResourceRestores, []string{"c0/ns-0/db", "c3/ns-3/db", "c0/ns-30/db", "c9/ns-499/db"}},
		{ResourceSecrets, []string{"c0/ns-0/db-credentials", "c4/ns-4/db", "c0/ns-40/db", "c9/ns-499/db"}},
		{ResourceConfigMaps, []string{"c0/ns-0/cm", "c5/ns-5/cm", "c0/ns-50/cm", "c9/ns-499/cm"}},
		{ResourceNamespaces, []string{"c0/ns-0", "c6/ns-6", "c0/ns-60", "c9/ns-499"}},
		{ResourceProviders, []string{"c0/psmdb", "c7/pxc", "c0/pg", "c9/psmdb"}},
		{ResourceClusters, []string{"c0", "c8", "c10", "c9"}},
	}
	actions := []string{
		ActionRead, ActionCreate, ActionUpdate, ActionDelete, ActionUse, ActionReadConnection, ActionReadEvents, ActionCreateFromPreset,
	}
	var reqs []Request
	for _, r := range resources {
		for _, action := range actions {
			for _, object := range r.objects {
				reqs = append(reqs, Request{Resource: r.resource, Action: action, Object: object})
			}
		}
	}
	require.Len(b, reqs, 256)
	runWarmAndCold(b, a, user, reqs, 19)
}

// BenchmarkList500MostlyDenied authorizes a LIST of 500 instances, one in
// each of 500 namespaces, for a user in 10 groups that may read 10 of
// them, with 5,000 rules.
func BenchmarkList500MostlyDenied(b *testing.B) {
	a := benchAuthorizer(b, teamPolicy(500))
	user := User{Subject: "alice", Groups: groups(10)}
	reqs := make([]Request, 500)
	for i := range reqs {
		reqs[i] = Request{Resource: ResourceInstances, Action: ActionRead, Object: fmt.Sprintf("c%d/ns-%d/db-%d", i%10, i, i)}
	}
	runWarmAndCold(b, a, user, reqs, 10)
}

// BenchmarkEventStream delivers one event to many subscribers: each is
// checked for read on the event's object, from the snapshot the event
// pins. Subscribers are users in two of 50 groups, with 5,000 rules.
func BenchmarkEventStream(b *testing.B) {
	a := benchAuthorizer(b, teamPolicy(500))
	for _, subscribers := range []int{100, 1000, 10000} {
		users := make([]User, subscribers)
		for i := range users {
			users[i] = User{Subject: fmt.Sprintf("user-%d", i), Groups: []string{
				fmt.Sprintf("group-%d", i%50), fmt.Sprintf("group-%d", (i/50)%50),
			}}
		}
		event := Request{Resource: ResourceInstances, Action: ActionRead, Object: "c3/ns-3/db"}
		b.Run(fmt.Sprintf("subscribers=%d", subscribers), func(b *testing.B) {
			deliver := func() int {
				ctx := a.Pin(b.Context())
				delivered := 0
				for _, u := range users {
					d, err := a.Decide(ctx, u, event)
					if err != nil {
						b.Fatal(err)
					}
					if d.Allowed {
						delivered++
					}
				}
				return delivered
			}
			require.Positive(b, deliver())
			b.ReportAllocs()
			for b.Loop() {
				deliver()
			}
		})
	}
}

// BenchmarkNamespaces1000Roles150 has 150 roles over 1,000 namespaces of
// one cluster: role k manages namespaces 7k to 7k+9, and reads every
// namespace whose name ends in its digit. A user in 5 groups lists the
// 1,000 namespaces, and an instance in each.
func BenchmarkNamespaces1000Roles150(b *testing.B) {
	var sb strings.Builder
	for k := range 150 {
		role := fmt.Sprintf("role:r%d", k)
		for j := range 10 {
			ns := fmt.Sprintf("prod/ns-%d", 7*k+j)
			for _, action := range []string{ActionRead, ActionCreate, ActionUpdate, ActionDelete} {
				fmt.Fprintf(&sb, "p, %s, %s, %s, %s/*\n", role, ResourceInstances, action, ns)
			}
			fmt.Fprintf(&sb, "p, %s, %s, %s, %s/*\n", role, ResourceBackups, ActionRead, ns)
			fmt.Fprintf(&sb, "p, %s, %s, %s, %s\n", role, ResourceNamespaces, ActionRead, ns)
		}
		fmt.Fprintf(&sb, "p, %s, %s, %s, prod/ns-*%d\n", role, ResourceNamespaces, ActionRead, k%10)
		fmt.Fprintf(&sb, "g, group-%d, %s\n", k, role)
	}
	a := benchAuthorizer(b, sb.String())
	user := User{Subject: "alice", Groups: []string{"group-0", "group-30", "group-60", "group-90", "group-120"}}

	namespaces := make([]Request, 1000)
	instances := make([]Request, 1000)
	for i := range 1000 {
		namespaces[i] = Request{Resource: ResourceNamespaces, Action: ActionRead, Object: fmt.Sprintf("prod/ns-%d", i)}
		instances[i] = Request{Resource: ResourceInstances, Action: ActionRead, Object: fmt.Sprintf("prod/ns-%d/db", i)}
	}
	b.Run("namespaces", func(b *testing.B) { runWarmAndCold(b, a, user, namespaces, 145) })
	b.Run("instances", func(b *testing.B) { runWarmAndCold(b, a, user, instances, 50) })
}

// BenchmarkCasbinVsEvaluator compares one denied check by Casbin, one
// Enforce per subject and group as before the evaluator, with the
// evaluator, at 5,000 and 50,000 rules, for a user alone and for a user
// in 10 groups.
func BenchmarkCasbinVsEvaluator(b *testing.B) {
	for _, teams := range []int{500, 5000} {
		policy := teamPolicy(teams)
		enf, _, err := newOracle(b, policy)
		require.NoError(b, err)
		a := benchAuthorizer(b, policy)
		denied := Request{Resource: ResourceInstances, Action: ActionDelete, Object: "c9/ns-999999/db"}
		for _, user := range []User{{Subject: "alice"}, {Subject: "alice", Groups: groups(10)}} {
			name := fmt.Sprintf("rules=%d/groups=%d", 10*teams, len(user.Groups))
			b.Run(name+"/casbin", func(b *testing.B) {
				for b.Loop() {
					if oracleAllows(b, enf, user, denied) {
						b.Fatal("allowed")
					}
				}
			})
			b.Run(name+"/evaluator", func(b *testing.B) {
				ctx := a.Pin(b.Context())
				b.ReportAllocs()
				for b.Loop() {
					if decideAll(ctx, b, a, user, []Request{denied}) != 0 {
						b.Fatal("allowed")
					}
				}
			})
		}
	}
}

// BenchmarkRevision computes the revision of a user holding 10, 500 and
// 5,000 rules: "cold" from the rule set, as the first request of a user
// after a policy change does, "warm" from the cache, as every other
// request does.
func BenchmarkRevision(b *testing.B) {
	a := benchAuthorizer(b, teamPolicy(500))
	a.revisionKey = make([]byte, minRevisionKeyLength)
	for _, n := range []int{1, 50, 500} {
		user := User{Subject: "alice", Groups: groups(n)}
		rules := a.current.Load().ruleSet(user).Rules()
		name := fmt.Sprintf("rules=%d", len(rules))
		b.Run(name+"/cold", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				computeRevision(a.revisionKey, true, PrincipalUser, nil, rules)
			}
		})
		b.Run(name+"/warm", func(b *testing.B) {
			ctx := a.Pin(b.Context())
			b.ReportAllocs()
			for b.Loop() {
				if _, err := a.Revision(ctx, user); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
