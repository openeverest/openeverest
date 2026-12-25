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
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// A scope question is answered from the rules a user holds, never from the
// objects that exist (spec 013 §4.10). Each requirement of an operation
// names its object with a template whose segments are values or
// parameters; the unbound parameters range over every value. Only the
// rules whose resource and action patterns match a requirement's can allow
// it, and of those only the ones whose object pattern matches the bound
// segments: they are its options.
//
// A requirement is covered for the whole scope when one of its options
// has `*` in every unbound position, because `*` matches every value; the
// operation is answered all when every requirement is covered. A pattern
// other than `*` matches only some values: by the star literal lemma, a
// valid pattern matches the value `*` only if it is `*`, so no other
// pattern, nor any union of them, matches every value.
//
// The operation is answered none when a requirement has no option, or
// when no choice of one option per requirement lets each parameter that
// several requirements share take one value that all the chosen patterns
// on it match. Whether patterns have a value in common is decided exactly
// (patternsIntersect), so none is never answered for an operation that
// some values allow. The choice is searched within scopeSearchBudget
// steps; past it the answer is some, which is never wrong.

// scopeSearchBudget is how many options the search for a joint choice of
// options tries before it gives up and answers some.
const scopeSearchBudget = 4096

// templateParamRegex matches a parameter segment of a requirement's
// object template.
var templateParamRegex = regexp.MustCompile(`^\{([a-zA-Z][a-zA-Z0-9]*)\}$`)

// templateSegment is one segment of a requirement's object: a parameter,
// with its value or Unbound, or a value.
type templateSegment struct {
	// param is the parameter's name, or "" for a value.
	param string
	value string
}

func (s templateSegment) unbound() bool {
	return s.value == Unbound
}

// boundRequirement is a requirement with its parameters bound.
type boundRequirement struct {
	resource string
	action   string
	object   []templateSegment
}

// scopeParams returns the parameters of the template of a ScopeRequest's
// object, by the arity of its scope tier.
func scopeParams(arity int) []string {
	switch arity {
	case arityGlobal:
		return []string{"name"}
	case arityClusterScoped:
		return []string{"cluster", "name"} //nolint:goconst // the params of a template, as the table names them
	default:
		return []string{"cluster", "namespace", "name"} //nolint:goconst // the params of a template, as the table names them
	}
}

// operationOf returns the operation of one requirement that req asks
// about.
func operationOf(req ScopeRequest) (OperationRequest, error) {
	arity, ok := objectArity(req.Resource)
	if !ok {
		return OperationRequest{}, fmt.Errorf("resource '%s' has no scope tier", req.Resource)
	}
	if len(req.Object) > arity {
		return OperationRequest{}, fmt.Errorf("scope %v has %d segments, but '%s' objects have %d",
			req.Object, len(req.Object), req.Resource, arity,
		)
	}
	params := scopeParams(arity)
	template := make([]string, arity)
	bound := make(map[string]string, len(req.Object))
	for i, param := range params {
		template[i] = "{" + param + "}"
		if i < len(req.Object) && req.Object[i] != Unbound {
			bound[param] = req.Object[i]
		}
	}
	return OperationRequest{
		Requirements: []OperationCheck{{Resource: req.Resource, Action: req.Action, Object: strings.Join(template, "/")}},
		Params:       bound,
	}, nil
}

// bindOperation checks req and binds the parameters of its requirements.
func bindOperation(req OperationRequest) ([]boundRequirement, error) {
	if len(req.Requirements) == 0 {
		return nil, errors.New("an operation has at least one requirement")
	}
	named := make(map[string]struct{})
	out := make([]boundRequirement, 0, len(req.Requirements))
	for _, r := range req.Requirements {
		arity, ok := objectArity(r.Resource)
		if !ok {
			return nil, fmt.Errorf("resource '%s' has no scope tier", r.Resource)
		}
		segments := strings.Split(r.Object, "/")
		if len(segments) != arity {
			return nil, fmt.Errorf("object template '%s' has %d segments, but '%s' objects have %d (%s)",
				r.Object, len(segments), r.Resource, arity, objectFormat(arity),
			)
		}
		br := boundRequirement{resource: r.Resource, action: r.Action, object: make([]templateSegment, arity)}
		for i, segment := range segments {
			if m := templateParamRegex.FindStringSubmatch(segment); m != nil {
				param := m[1]
				named[param] = struct{}{}
				br.object[i] = templateSegment{param: param, value: req.Params[param]}
				continue
			}
			if segment == "" || strings.ContainsAny(segment, "{}*") {
				return nil, fmt.Errorf("object template '%s' has the segment '%s', which is neither a parameter nor a value", r.Object, segment)
			}
			br.object[i] = templateSegment{value: segment}
		}
		out = append(out, br)
	}
	for _, param := range slices.Sorted(maps.Keys(req.Params)) {
		if _, ok := named[param]; !ok {
			return nil, fmt.Errorf("no requirement names the parameter '%s'", param)
		}
		if strings.Contains(req.Params[param], "/") {
			return nil, fmt.Errorf("the parameter '%s' has the value '%s', which holds '/'", param, req.Params[param])
		}
	}
	return out, nil
}

// paramPattern is a pattern that a rule puts on a parameter.
type paramPattern struct {
	param   string
	pattern segmentPattern
}

// answerScope answers the scope question of reqs from the rules in rs.
func answerScope(rs *ruleSet, reqs []boundRequirement) ScopeResult {
	// shared counts, for each unbound parameter, the segments that name
	// it. A parameter named once takes any value its one pattern matches,
	// and every pattern matches some value, so only one named more than
	// once can rule an operation out.
	shared := make(map[string]int)
	for _, r := range reqs {
		for _, s := range r.object {
			if s.param != "" && s.unbound() {
				shared[s.param]++
			}
		}
	}
	all := true
	options := make([][][]paramPattern, len(reqs))
	for i, r := range reqs {
		opts, covered := r.options(rs, shared)
		if len(opts) == 0 {
			return ScopeNone
		}
		all = all && covered
		options[i] = opts
	}
	if all {
		return ScopeAll
	}
	if !jointChoiceExists(options) {
		return ScopeNone
	}
	return ScopeSome
}

// options returns the options of r: what each rule in rs that can allow
// r requires of the parameters that segments of reqs share, each once.
// It also reports whether one rule covers r for the whole scope. A rule
// that requires nothing of them, such as one that covers r, is the only
// option returned: it can be chosen whatever the other requirements
// choose.
func (r boundRequirement) options(rs *ruleSet, shared map[string]int) ([][]paramPattern, bool) {
	var out [][]paramPattern
	seen := make(map[string]struct{})
	unconstrained := false
	for g := range rs.candidates(r.resource, r.action) {
		constraint, covers, ok := r.constraint(g.Object, shared)
		switch {
		case !ok:
			continue
		case covers:
			return [][]paramPattern{nil}, true
		case len(constraint) == 0:
			unconstrained = true
			continue
		case unconstrained:
			continue
		}
		key := constraintKey(constraint)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, constraint)
	}
	if unconstrained {
		return [][]paramPattern{nil}, false
	}
	return out, false
}

// constraint matches the object pattern of a rule against r's object. It
// reports false if the rule cannot allow r: the pattern has another
// number of segments, a bound segment does not match it, or no value
// matches the pattern in an unbound position. Otherwise it returns the
// patterns other than `*` the rule puts on the shared parameters, and
// whether the rule covers r for the whole scope: `*` in every unbound
// position.
func (r boundRequirement) constraint(object string, shared map[string]int) ([]paramPattern, bool, bool) {
	if strings.Count(object, "/")+1 != len(r.object) {
		return nil, false, false
	}
	var constraint []paramPattern
	covers := true
	for i, segment := range strings.Split(object, "/") {
		p := compileSegment(segment)
		s := r.object[i]
		switch {
		case !s.unbound():
			if !p.match(s.value) {
				return nil, false, false
			}
		case p == segmentPattern{star: true}:
			// `*` matches every value.
		case shared[s.param] > 1:
			covers = false
			constraint = append(constraint, paramPattern{param: s.param, pattern: p})
		default:
			covers = false
			if !patternsIntersect([]segmentPattern{p}) {
				return nil, false, false
			}
		}
	}
	return constraint, covers, true
}

// constraintKey identifies a constraint, to keep each option once.
func constraintKey(constraint []paramPattern) string {
	var b strings.Builder
	for _, pp := range constraint {
		b.WriteString(pp.param)
		b.WriteByte('=')
		b.WriteString(pp.pattern.prefix)
		if pp.pattern.star {
			b.WriteByte('*')
			b.WriteString(pp.pattern.suffix)
		}
		b.WriteByte('/')
	}
	return b.String()
}

// jointChoiceExists reports whether one option of each requirement can be
// chosen so that, on every parameter, the chosen patterns have a value in
// common. It reports true, which can only turn a none into a some, when
// the search takes more than scopeSearchBudget steps.
func jointChoiceExists(options [][][]paramPattern) bool {
	var order []int
	for i, opts := range options {
		// A requirement with an option that requires nothing takes it.
		if len(opts[0]) > 0 {
			order = append(order, i)
		}
	}
	// Requirements with fewer options first prune the search sooner.
	slices.SortStableFunc(order, func(a, b int) int { return len(options[a]) - len(options[b]) })

	budget := scopeSearchBudget
	chosen := make(map[string][]segmentPattern)
	var search func(k int) bool
	search = func(k int) bool {
		if k == len(order) {
			return true
		}
		for _, opt := range options[order[k]] {
			if budget == 0 {
				return true
			}
			budget--
			for _, pp := range opt {
				chosen[pp.param] = append(chosen[pp.param], pp.pattern)
			}
			ok := true
			for _, pp := range opt {
				if !patternsIntersect(chosen[pp.param]) {
					ok = false
					break
				}
			}
			if ok && search(k+1) {
				return true
			}
			for _, pp := range opt {
				chosen[pp.param] = chosen[pp.param][:len(chosen[pp.param])-1]
			}
		}
		return false
	}
	return search(0)
}

// patternsIntersect reports whether some value, not empty and without
// '/', matches every pattern. It is exact. A literal is the only value
// that can match it, so the other patterns must match it. Patterns with
// a `*` all match a value when their prefixes are each a prefix of the
// longest one, and their suffixes each a suffix of the longest one: the
// longest prefix, a character, then the longest suffix is such a value,
// long enough for every pattern. Otherwise two of them need different
// characters at the start or at the end of every value.
//
// For a pattern that validation keeps, that value is a DNS-1123 name too,
// so the answer holds for names: such a pattern starts and ends with an
// alphanumeric, or with the `*`, and has no character a name cannot.
func patternsIntersect(patterns []segmentPattern) bool {
	var prefix, suffix string
	for _, p := range patterns {
		if !p.star {
			literal := p.prefix
			if literal == "" {
				return false
			}
			for _, q := range patterns {
				if !q.match(literal) {
					return false
				}
			}
			return true
		}
		switch {
		case strings.HasPrefix(p.prefix, prefix):
			prefix = p.prefix
		case !strings.HasPrefix(prefix, p.prefix):
			return false
		}
		switch {
		case strings.HasSuffix(p.suffix, suffix):
			suffix = p.suffix
		case !strings.HasSuffix(suffix, p.suffix):
			return false
		}
	}
	return true
}
