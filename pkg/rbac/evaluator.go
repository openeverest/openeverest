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
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// The evaluator answers from the rules a user holds, resolved once and
// indexed (spec 013 §4.10: resolve once, match locally). It keeps the
// semantics of the policy model, data/rbac/model.conf, exactly:
//
//	m = g(r.sub, p.sub) && globMatch(r.res, p.res) && globMatch(r.act, p.act) && globMatch(r.obj, p.obj)
//
// A rule applies to a request whose subject is the rule's subject, or
// reaches it through at most maxRoleDepth g lines. Its resource, action
// and object patterns each match the request's value under globMatch,
// whose dialect validation narrows to one form: `/`-separated segments,
// each a literal or one `*` that matches any run of characters other than
// `/`, the empty run included (spec 013 §4.1, §4.6). The model is
// allow-only, so a request is allowed when any rule applies. Tests check
// the evaluator against Casbin over a policy corpus and by fuzzing.

// maxRoleDepth is how many g lines are followed from a subject: a role
// reached only through more is not held. It is the maxHierarchyLevel of
// Casbin's default role manager, which the policy has always been
// evaluated with.
const maxRoleDepth = 10

// globMatch reports whether value matches pattern, a pattern that passed
// validatePattern, as the model's globMatch (doublestar.Match) does: the
// two have as many `/`-separated segments, and each segment of value
// matches the pattern's segment.
func globMatch(value, pattern string) bool {
	for {
		p, pRest, pMore := strings.Cut(pattern, "/")
		v, vRest, vMore := strings.Cut(value, "/")
		if pMore != vMore || !compileSegment(p).match(v) {
			return false
		}
		if !pMore {
			return true
		}
		pattern, value = pRest, vRest
	}
}

// segmentPattern is one `/`-separated segment of a validated pattern: a
// literal, or a prefix and a suffix around one `*`.
type segmentPattern struct {
	prefix, suffix string
	star           bool
}

func compileSegment(segment string) segmentPattern {
	prefix, suffix, star := strings.Cut(segment, "*")
	return segmentPattern{prefix: prefix, suffix: suffix, star: star}
}

// match reports whether one segment of a value, which holds no `/`,
// matches the pattern.
func (p segmentPattern) match(value string) bool {
	if !p.star {
		return value == p.prefix
	}
	return len(value) >= len(p.prefix)+len(p.suffix) &&
		strings.HasPrefix(value, p.prefix) && strings.HasSuffix(value, p.suffix)
}

// MatchesSegment reports whether value matches pattern, one segment of a
// validated pattern, as the evaluator matches it: a literal, or one `*`
// that matches any run of characters other than `/`.
func MatchesSegment(pattern, value string) bool {
	return compileSegment(pattern).match(value)
}

// ruleSet is the rules a set of subjects holds in one snapshot, directly
// or through roles, each once, and an index to match requests against
// them. It is built once per snapshot and set of subjects, and never
// changed after, so it answers concurrently without locks.
//
// Rules lists the rules in canonical order: by resource, action, object
// and holder, byte-wise. The order depends only on the set of rules, not
// on the order of the policy's lines, of the user's groups, or of the g
// lines that resolved them.
type ruleSet struct {
	rules []Grant
	index resourceIndex
	// revisions caches the revisions of the principals that hold the
	// rules (see revision.go).
	revisions revisionCache
}

// Rules returns the rules in canonical order. The caller must not change
// the slice.
func (rs *ruleSet) Rules() []Grant {
	return rs.rules
}

// allows reports whether a rule matches the request. It is the hot path
// of every check, so it walks the index without closures or iterators,
// which would allocate.
func (rs *ruleSet) allows(resource, action, object string) bool {
	if ai, ok := rs.index.literal[resource]; ok && ai.allows(action, object) {
		return true
	}
	for _, g := range rs.index.globs {
		if globMatch(resource, g.pattern) && g.next.allows(action, object) {
			return true
		}
	}
	return false
}

func (ai *actionIndex) allows(action, object string) bool {
	if oi, ok := ai.literal[action]; ok && oi.root.match(object, nil) {
		return true
	}
	for _, g := range ai.globs {
		if globMatch(action, g.pattern) && g.next.root.match(object, nil) {
			return true
		}
	}
	return false
}

// matching returns the rules that match the request, in canonical order.
func (rs *ruleSet) matching(resource, action, object string) []Grant {
	var positions []int
	for oi := range rs.index.buckets(resource, action) {
		oi.root.match(object, &positions)
	}
	if len(positions) == 0 {
		return nil
	}
	slices.Sort(positions)
	out := make([]Grant, len(positions))
	for i, pos := range positions {
		out[i] = rs.rules[pos]
	}
	return out
}

// candidates yields the rules whose resource and action patterns match
// resource and action, whatever their object, each once. They are what a
// question about many objects, such as a Scope, has to consider.
func (rs *ruleSet) candidates(resource, action string) iter.Seq[Grant] {
	return func(yield func(Grant) bool) {
		for oi := range rs.index.buckets(resource, action) {
			for _, pos := range oi.rules {
				if !yield(rs.rules[pos]) {
					return
				}
			}
		}
	}
}

// newRuleSet indexes rules, which are in canonical order and distinct.
func newRuleSet(rules []Grant) *ruleSet {
	rs := &ruleSet{rules: rules}
	for pos, r := range rules {
		rs.index.add(r, pos)
	}
	return rs
}

// resourceIndex indexes rules by their resource pattern: a literal one
// by its value, one with a `*` in a list matched in turn. Validation
// admits only `*` and literal resource names, so the list has at most one
// entry.
type resourceIndex struct {
	literal map[string]*actionIndex
	globs   []globEntry[*actionIndex]
}

// actionIndex indexes the rules of one resource pattern by their action
// pattern, as resourceIndex does.
type actionIndex struct {
	literal map[string]*objectIndex
	globs   []globEntry[*objectIndex]
}

// objectIndex holds the rules of one resource and action pattern: their
// positions, and their object patterns in a trie of segments.
type objectIndex struct {
	rules []int
	root  trieNode
}

type globEntry[T any] struct {
	pattern string
	next    T
}

func (ri *resourceIndex) add(r Grant, pos int) {
	ai := lookupOrAdd(&ri.literal, &ri.globs, r.Resource, func() *actionIndex { return &actionIndex{} })
	oi := lookupOrAdd(&ai.literal, &ai.globs, r.Action, func() *objectIndex { return &objectIndex{} })
	oi.rules = append(oi.rules, pos)
	oi.root.add(r.Object, pos)
}

// lookupOrAdd returns the entry for pattern, adding one made by create if
// there is none.
func lookupOrAdd[T any](literal *map[string]T, globs *[]globEntry[T], pattern string, create func() T) T {
	if strings.Contains(pattern, "*") {
		for _, g := range *globs {
			if g.pattern == pattern {
				return g.next
			}
		}
		next := create()
		*globs = append(*globs, globEntry[T]{pattern: pattern, next: next})
		return next
	}
	if next, ok := (*literal)[pattern]; ok {
		return next
	}
	if *literal == nil {
		*literal = make(map[string]T)
	}
	next := create()
	(*literal)[pattern] = next
	return next
}

// buckets yields the object indexes whose resource and action patterns
// match resource and action.
func (ri *resourceIndex) buckets(resource, action string) iter.Seq[*objectIndex] {
	return func(yield func(*objectIndex) bool) {
		for ai := range matchingEntries(ri.literal, ri.globs, resource) {
			for oi := range matchingEntries(ai.literal, ai.globs, action) {
				if !yield(oi) {
					return
				}
			}
		}
	}
}

// matchingEntries yields the entries whose pattern matches value.
func matchingEntries[T any](literal map[string]T, globs []globEntry[T], value string) iter.Seq[T] {
	return func(yield func(T) bool) {
		if next, ok := literal[value]; ok && !yield(next) {
			return
		}
		for _, g := range globs {
			if globMatch(value, g.pattern) && !yield(g.next) {
				return
			}
		}
	}
}

// trieNode is a node of a trie of object patterns, one level per
// segment. The rules whose pattern ends at the node are listed in it.
type trieNode struct {
	rules   []int
	literal map[string]*trieNode
	globs   []globChild
}

type globChild struct {
	pattern segmentPattern
	node    *trieNode
}

func (n *trieNode) add(pattern string, pos int) {
	for {
		segment, rest, more := strings.Cut(pattern, "/")
		n = n.child(segment)
		if !more {
			n.rules = append(n.rules, pos)
			return
		}
		pattern = rest
	}
}

func (n *trieNode) child(segment string) *trieNode {
	p := compileSegment(segment)
	if !p.star {
		if c, ok := n.literal[segment]; ok {
			return c
		}
		if n.literal == nil {
			n.literal = make(map[string]*trieNode)
		}
		c := &trieNode{}
		n.literal[segment] = c
		return c
	}
	for _, g := range n.globs {
		if g.pattern == p {
			return g.node
		}
	}
	c := &trieNode{}
	n.globs = append(n.globs, globChild{pattern: p, node: c})
	return c
}

// match reports whether a pattern in the trie matches object. With a nil
// collect it stops at the first match; otherwise it appends to collect
// the rules of every pattern that matches.
func (n *trieNode) match(object string, collect *[]int) bool {
	segment, rest, more := strings.Cut(object, "/")
	found := false
	if c, ok := n.literal[segment]; ok && c.matchRest(rest, more, collect) {
		if collect == nil {
			return true
		}
		found = true
	}
	for _, g := range n.globs {
		if g.pattern.match(segment) && g.node.matchRest(rest, more, collect) {
			if collect == nil {
				return true
			}
			found = true
		}
	}
	return found
}

// matchRest matches the rest of an object at a child: more segments in
// the trie, or the end of a pattern if the object has none left.
func (n *trieNode) matchRest(rest string, more bool, collect *[]int) bool {
	if more {
		return n.match(rest, collect)
	}
	if len(n.rules) == 0 {
		return false
	}
	if collect != nil {
		*collect = append(*collect, n.rules...)
	}
	return true
}

// subjectsKey returns the cache key of a set of subjects: the distinct
// subjects, sorted, each prefixed with its length so that no two sets
// share a key.
func subjectsKey(subjects []string) string {
	sorted := slices.Clone(subjects)
	slices.Sort(sorted)
	return string(appendSubjectsKey(nil, slices.Compact(sorted)))
}

// appendSubjectsKey appends the key of subjects, which are sorted and
// distinct, to dst.
func appendSubjectsKey(dst []byte, subjects []string) []byte {
	for _, s := range subjects {
		dst = strconv.AppendInt(dst, int64(len(s)), 10)
		dst = append(dst, ':')
		dst = append(dst, s...)
	}
	return dst
}

// ruleSetCacheGeneration is how many rule sets a generation of the cache
// holds. The cache holds at most two generations.
const ruleSetCacheGeneration = 2048

// ruleSetCache memoizes the rule sets of one snapshot by subjectsKey. It
// keeps two generations: when the current one is full it becomes the
// previous one, and the previous one is dropped. A hit in the previous
// generation moves the entry to the current one, so a rule set in use
// stays, and the cache never holds more than two generations.
type ruleSetCache struct {
	limit    int
	mu       sync.RWMutex
	current  map[string]*ruleSet
	previous map[string]*ruleSet
}

func newRuleSetCache(limit int) *ruleSetCache {
	return &ruleSetCache{limit: limit, current: make(map[string]*ruleSet)}
}

// get looks key up. It takes the key as bytes so that a hit allocates
// nothing.
func (c *ruleSetCache) get(key []byte) (*ruleSet, bool) {
	c.mu.RLock()
	rs, ok := c.current[string(key)]
	promote := false
	if !ok {
		rs, ok = c.previous[string(key)]
		promote = ok
	}
	c.mu.RUnlock()
	if promote {
		c.put(string(key), rs)
	}
	return rs, ok
}

func (c *ruleSetCache) put(key string, rs *ruleSet) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.current[key]; ok {
		return
	}
	if len(c.current) >= c.limit {
		c.previous = c.current
		c.current = make(map[string]*ruleSet, c.limit)
	}
	c.current[key] = rs
}
