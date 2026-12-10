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
	"cmp"
	"encoding/csv"
	"fmt"
	"slices"
	"strings"

	"github.com/openeverest/openeverest/v2/pkg/common"
)

// The kinds of policy line: a rule (p) and a role assignment (g).
const (
	sectionRule = "p"
	sectionRole = "g"
	// roleLineTerms is the number of values of a g line that count: the
	// member and the role. Further values are ignored.
	roleLineTerms = 2
)

// policyText is the lines of a policy as written, each once, in the order
// the policy has them: the format Casbin's CSV adapters read.
type policyText struct {
	// rules are the p lines without their leading "p": subject, resource,
	// action and object.
	rules [][]string
	// roles are the g lines without their leading "g": a member, then a
	// role it holds, then values that are ignored.
	roles [][]string
	seen  map[string]struct{}
}

// parsePolicy reads a policy in the CSV format of the RBAC ConfigMap. A
// line is a comma-separated list whose first value is "p" or "g"; empty
// lines and lines that start with "#" are skipped. A line repeated is
// kept once.
func parsePolicy(text string) (*policyText, error) {
	pt := &policyText{seen: make(map[string]struct{})}
	for line := range strings.SplitSeq(text, "\n") {
		if err := pt.addLine(line); err != nil {
			return nil, err
		}
	}
	return pt, nil
}

func (pt *policyText) addLine(line string) error {
	if line == "" || strings.HasPrefix(line, "#") {
		return nil
	}
	r := csv.NewReader(strings.NewReader(line))
	r.Comma = ','
	r.Comment = '#'
	r.TrimLeadingSpace = true
	values, err := r.Read()
	if err != nil {
		return err
	}
	if len(values) < 2 || (values[0] != sectionRule && values[0] != sectionRole) { //nolint:mnd // a section and a value
		return fmt.Errorf("invalid policy line '%s'", line)
	}
	return pt.add(values[0], values[1:])
}

// add adds a line, unless the policy has it already.
func (pt *policyText) add(section string, values []string) error {
	want := policyLineTerms
	if section == sectionRole {
		want = roleLineTerms
	}
	if len(values) != want && (section == sectionRule || len(values) < want) {
		return fmt.Errorf("invalid policy rule size: expected %d, got %d, rule: %v", want, len(values), values)
	}
	// Casbin's key for a line: the values joined with commas.
	key := section + "," + strings.Join(values, ",")
	if _, ok := pt.seen[key]; ok {
		return nil
	}
	pt.seen[key] = struct{}{}
	if section == sectionRule {
		pt.rules = append(pt.rules, values)
	} else {
		pt.roles = append(pt.roles, values)
	}
	return nil
}

// roleNames returns the roles that the g lines assign, each once.
func (pt *policyText) roleNames() []string {
	var out []string
	seen := make(map[string]struct{})
	for _, g := range pt.roles {
		if _, ok := seen[g[1]]; ok {
			continue
		}
		seen[g[1]] = struct{}{}
		out = append(out, g[1])
	}
	return out
}

// adminRules returns the rules of the built-in admin role: every action on
// every resource, at the wildcard object of the resource's scope tier
// (spec 013 §4.7), and only read on a resource the API serves no writes
// for.
func adminRules() [][]string {
	var out [][]string
	seen := make(map[string]struct{})
	for _, resource := range AllResources {
		if _, ok := seen[resource]; ok {
			continue
		}
		seen[resource] = struct{}{}
		action := ActionAll
		if isReadOnlyResource(resource) {
			action = ActionRead
		}
		object := "*/*" // v1 namespaced resources use namespace/name.
		switch {
		case IsGlobalResource(resource):
			object = "*"
		case IsClusterScopedResource(resource):
			object = "*/*"
		case IsClusterNamespacedResource(resource):
			object = "*/*/*"
		}
		out = append(out, []string{common.EverestAdminRole, resource, action, object})
	}
	return out
}

// policy is a loaded policy, ready to be evaluated: valid, with the admin
// rules, and without the lines that can never match.
type policy struct {
	// rules are the p lines in canonical order (see ruleSet), each once.
	rules []Grant
	// byHolder lists, for each subject or role, the positions in rules of
	// the rules written for it, in increasing order.
	byHolder map[string][]int
	// roles lists, for each member, the roles its g lines assign it.
	roles map[string][]string
}

// loadPolicy loads a policy from its text. It rejects an invalid policy,
// and drops the lines that can never match, returning them.
func loadPolicy(text string) (*policy, []DroppedRule, error) {
	pt, err := parsePolicy(text)
	if err != nil {
		return nil, nil, err
	}
	for _, rule := range adminRules() {
		if err := pt.add(sectionRule, rule); err != nil {
			return nil, nil, fmt.Errorf("failed to load admin policy: %w", err)
		}
	}
	dropped, err := validatePolicy(pt.rules, pt.roleNames())
	if err != nil {
		return nil, nil, err
	}
	return compilePolicy(pt, dropped), dropped, nil
}

func compilePolicy(pt *policyText, dropped []DroppedRule) *policy {
	drop := make(map[string]struct{}, len(dropped))
	for _, d := range dropped {
		drop[strings.Join(d.Rule, ",")] = struct{}{}
	}
	p := &policy{
		rules:    make([]Grant, 0, len(pt.rules)),
		byHolder: make(map[string][]int),
		roles:    make(map[string][]string),
	}
	for _, values := range pt.rules {
		if _, ok := drop[strings.Join(values, ",")]; ok {
			continue
		}
		p.rules = append(p.rules, Grant{
			Holder:   values[termSubject],
			Resource: values[termResource],
			Action:   values[termAction],
			Object:   values[termObject],
		})
	}
	slices.SortFunc(p.rules, compareGrants)
	for pos, r := range p.rules {
		p.byHolder[r.Holder] = append(p.byHolder[r.Holder], pos)
	}
	for _, g := range pt.roles {
		p.roles[g[0]] = append(p.roles[g[0]], g[1])
	}
	return p
}

// compareGrants orders rules canonically: by resource, action, object and
// holder.
func compareGrants(a, b Grant) int {
	return cmp.Or(
		strings.Compare(a.Resource, b.Resource),
		strings.Compare(a.Action, b.Action),
		strings.Compare(a.Object, b.Object),
		strings.Compare(a.Holder, b.Holder),
	)
}

// names reports whether a subject holds a rule or a role: only such a
// subject can give a user access.
func (p *policy) names(subject string) bool {
	_, holds := p.byHolder[subject]
	_, member := p.roles[subject]
	return holds || member
}

// holders returns the subjects and roles whose rules apply to a request
// made by any of subjects: the subjects themselves, and every role they
// reach through at most maxRoleDepth g lines.
func (p *policy) holders(subjects []string) []string {
	seen := make(map[string]struct{}, len(subjects))
	var out []string
	var frontier []string
	for _, s := range subjects {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
			frontier = append(frontier, s)
		}
	}
	for depth := 0; depth < maxRoleDepth && len(frontier) > 0; depth++ {
		var next []string
		for _, member := range frontier {
			for _, role := range p.roles[member] {
				if _, ok := seen[role]; ok {
					continue
				}
				seen[role] = struct{}{}
				out = append(out, role)
				next = append(next, role)
			}
		}
		frontier = next
	}
	return out
}

// rolesOf returns the roles subject holds: every role it reaches through
// at most maxRoleDepth g lines, without subject itself.
func (p *policy) rolesOf(subject string) []string {
	return p.holders([]string{subject})[1:]
}

// resolve returns the rules that subjects hold, directly or through
// roles, indexed.
func (p *policy) resolve(subjects []string) *ruleSet {
	var positions []int
	for _, h := range p.holders(subjects) {
		positions = append(positions, p.byHolder[h]...)
	}
	slices.Sort(positions)
	rules := make([]Grant, len(positions))
	for i, pos := range positions {
		rules[i] = p.rules[pos]
	}
	return newRuleSet(rules)
}
