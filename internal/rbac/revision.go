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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/openeverest/openeverest/v2/internal/plugintoken"
)

// A revision is an HMAC-SHA256, keyed with the Authorizer's revision key,
// of a canonical encoding of what decides a principal's access (spec 013
// §4.10):
//
//   - the revision format, revisionFormat;
//   - the vocabulary version, vocabularyVersion;
//   - the evaluator version, evaluatorVersion, and maxRoleDepth;
//   - the principal's kind;
//   - whether enforcement is enabled;
//   - with enforcement enabled, the principal's effective rules: the rules
//     its subject and groups hold, directly or through roles, narrowed for
//     a delegated token to what its acting plugin declared, without
//     holders and without the rules another one covers (effectiveRules);
//   - with enforcement disabled, which allows every request a rule could,
//     no rules, and for a delegated token the resource and action pairs
//     its acting plugin declared, which still limit it;
//   - for a plugin workload, whether enforcement is enabled or not, what
//     the workload ceiling allows it (grantsWorkload) in place of the
//     rules its subject holds, as neither changes what it may do.
//
// Strings are prefixed with their length and lists with their count, both
// as uvarints, so no two inputs share an encoding. The first
// revisionBytes bytes of the HMAC are encoded as unpadded base64url, a
// fixed-length value that is safe in a header and a URL.
//
// Nothing else goes in: not the subject, nor its groups, nor the rules of
// anyone else. So a revision changes only when one of these does, and a
// policy edit that does not change a user's effective rules does not
// change the user's revision, which is how no user can observe another's
// edits through it. Users with the same effective access share a value;
// a user sees only their own.
//
// Binding scope (spec 014 §4.4) is a planned field of the policy store
// that narrows a binding's rules to some clusters and namespaces. It is
// applied when the store compiles the policy, before the rules reach a
// snapshot, so the rules a revision is computed from are already
// narrowed and nothing here changes when it lands. A narrowing applied
// when a request is evaluated instead, as a delegated token's is, belongs
// in effectiveRules' input, where narrowRules is.

const (
	// RevisionKeyInfo is the HKDF info that derives the revision key from
	// the session signing key.
	RevisionKeyInfo = "authz-rev"

	// minRevisionKeyLength is the shortest revision key accepted: 256
	// bits, the length of HMAC-SHA256's hash.
	minRevisionKeyLength = 32

	// revisionFormat names the encoding a revision is computed from. A
	// new encoding gets a new name, so it never gives an old value.
	revisionFormat = "openeverest.io/authz-revision/v1"

	// revisionBytes is how many bytes of the HMAC a revision keeps: 128
	// bits, so a change goes unnoticed with probability 2^-128.
	revisionBytes = 16

	// evaluatorVersion is the version of the evaluator's semantics. Bump
	// it when the same rules come to allow other requests: the pattern
	// dialect or globMatch, how roles resolve, how a delegated token's
	// declared permissions or disabled enforcement combine with the rules.
	// Every revision then changes once, so clients recheck what they
	// cached under the old semantics.
	evaluatorVersion = 1

	// vocabularyEpoch is the version of the vocabulary's meaning. Bump it
	// when what a resource or an action grants changes in a way the lists
	// vocabularyVersion digests do not show, such as an action coming to
	// imply another, or an endpoint coming to need another action.
	vocabularyEpoch = 1

	// maxCachedRevisions bounds how many principals a rule set caches a
	// revision for. Only tokens of plugins that declare different
	// permissions need more than one.
	maxCachedRevisions = 64
)

// vocabularyVersion returns the version of the RBAC vocabulary this binary
// enforces: a digest of vocabularyEpoch, the resources with their scope
// tiers, the actions, and the resource each API path is checked as. It
// changes by itself when any of them does: a release that adds a resource
// changes every revision once, which makes clients recheck, as a rule
// whose resource is `*` now grants it too.
//
//nolint:gochecknoglobals // computed once from immutable tables
var vocabularyVersion = sync.OnceValue(func() []byte {
	return digestVocabulary(AllResources, SupportedActions, resourcePathMap)
})

// digestVocabulary returns the digest of a vocabulary. The order of the
// lists and repeated entries do not matter.
func digestVocabulary(resources, actions []string, paths map[string]string) []byte {
	var b []byte
	b = binary.AppendUvarint(b, vocabularyEpoch)
	resources = sortedSet(resources)
	b = binary.AppendUvarint(b, uint64(len(resources)))
	for _, r := range resources {
		b = appendString(b, r)
		arity, _ := objectArity(r)
		b = binary.AppendVarint(b, int64(arity))
	}
	b = appendStrings(b, sortedSet(actions))
	keys := slices.Sorted(maps.Keys(paths))
	b = binary.AppendUvarint(b, uint64(len(keys)))
	for _, k := range keys {
		b = appendString(b, k)
		b = appendString(b, paths[k])
	}
	sum := sha256.Sum256(b)
	return sum[:]
}

// revision returns the user's revision in the snapshot, computing it with
// key once per rule set and principal.
func (s *policySnapshot) revision(key []byte, user User) Revision {
	rs := s.ruleSet(user)
	if user.Kind == PrincipalWorkload {
		return s.workloadRevision(key, rs, user)
	}
	kind := user.Kind
	if kind == "" {
		// Decide treats a user without a kind as a user.
		kind = PrincipalUser
	}
	var declared []plugintoken.Permission
	cacheKey := string(kind)
	if kind == PrincipalDelegated {
		declared = canonicalPermissions(user.ActorPermissions)
		cacheKey = string(appendPermissions(appendString(nil, cacheKey), declared))
	}
	return rs.revisions.get(cacheKey, func() Revision {
		return computeRevision(key, s.enabled, kind, declared, rs.Rules())
	})
}

// workloadRevision returns the revision of a plugin workload, which holds
// what the ceiling allows it rather than the rules of rs, its subject's. rs
// caches it: those rules are all that grantsWorkload reads of the policy.
func (s *policySnapshot) workloadRevision(key []byte, rs *ruleSet, user User) Revision {
	cacheKey := appendString(nil, string(PrincipalWorkload))
	if w := user.Workload; w != nil {
		cacheKey = appendString(cacheKey, w.Plugin.Cluster)
		cacheKey = appendPermissions(cacheKey, canonicalPermissions(w.Permissions))
	}
	return rs.revisions.get(string(cacheKey), func() Revision {
		// The ceiling is enforced even when the policy is not.
		return computeRevision(key, true, PrincipalWorkload, nil, s.grantsWorkload(user))
	})
}

// computeRevision computes the revision of a principal of kind that holds
// rules, with declared the canonical permissions of its acting plugin if
// it is a delegated token.
func computeRevision(key []byte, enabled bool, kind PrincipalKind, declared []plugintoken.Permission, rules []Grant) Revision {
	b := appendString(nil, revisionFormat)
	b = append(b, vocabularyVersion()...)
	b = binary.AppendUvarint(b, evaluatorVersion)
	b = binary.AppendUvarint(b, maxRoleDepth)
	b = appendString(b, string(kind))
	if !enabled {
		b = append(b, 0)
		if kind == PrincipalDelegated {
			b = appendPermissions(b, declared)
		}
	} else {
		b = append(b, 1)
		if kind == PrincipalDelegated {
			rules = narrowRules(rules, declared)
		}
		effective := effectiveRules(rules)
		b = binary.AppendUvarint(b, uint64(len(effective)))
		for _, r := range effective {
			b = appendString(b, r.Resource)
			b = appendString(b, r.Action)
			b = appendString(b, r.Object)
		}
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(b)
	return Revision(base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:revisionBytes]))
}

// effectiveRules returns the patterns of rules, each once, without the
// rules another one covers, in canonical order, with no holder.
//
// Holders are left out because who a rule is written for is provenance,
// not access: the same rule granted through another role, or through two,
// gives the same set. A rule another one covers allows nothing the other
// does not, so leaving it out keeps what the set allows; two sets that
// allow different requests therefore never give the same patterns.
// A rule is left out only when one other rule covers it: a rule that only
// several others cover together is kept, so a revision can change when
// access did not, at the cost of one needless recheck, but never stays the
// same when access changed.
func effectiveRules(rules []Grant) []Grant {
	distinct := make([]Grant, 0, len(rules))
	for _, r := range rules {
		distinct = append(distinct, Grant{Resource: r.Resource, Action: r.Action, Object: r.Object})
	}
	slices.SortFunc(distinct, compareGrants)
	distinct = slices.Compact(distinct)

	index := newRuleSet(distinct)
	out := make([]Grant, 0, len(distinct))
	for _, r := range distinct {
		if !index.coversOther(r) {
			out = append(out, r)
		}
	}
	return out
}

// coversOther reports whether a rule of the set other than r covers r,
// which the set holds once: whether every request r allows, that rule
// allows too. It walks the index along the patterns that cover r's, so
// it costs about what matching a request does.
func (rs *ruleSet) coversOther(r Grant) bool {
	for ai, sameResource := range coveringEntries(rs.index.literal, rs.index.globs, r.Resource) {
		for oi, sameAction := range coveringEntries(ai.literal, ai.globs, r.Action) {
			if oi.root.covers(r.Object, sameResource && sameAction) {
				return true
			}
		}
	}
	return false
}

// coveringEntries yields the entries whose pattern covers pattern, and
// whether it is pattern itself. A literal covers only itself.
func coveringEntries[T any](literal map[string]T, globs []globEntry[T], pattern string) iter.Seq2[T, bool] {
	return func(yield func(T, bool) bool) {
		if next, ok := literal[pattern]; ok && !yield(next, true) {
			return
		}
		for _, g := range globs {
			if patternCovers(g.pattern, pattern) && !yield(g.next, g.pattern == pattern) {
				return
			}
		}
	}
}

// covers reports whether a pattern in the trie covers object, a pattern,
// leaving out object itself if same says the patterns of the path so far
// are object's own.
func (n *trieNode) covers(object string, same bool) bool {
	segment, rest, more := strings.Cut(object, "/")
	p := compileSegment(segment)
	if c, ok := n.literal[segment]; ok && !p.star && c.coversRest(rest, more, same) {
		return true
	}
	for _, g := range n.globs {
		if segmentCovers(g.pattern, p) && g.node.coversRest(rest, more, same && g.pattern == p) {
			return true
		}
	}
	return false
}

// coversRest covers the rest of object at a child: more segments in the
// trie, or the end of a pattern other than object if it has none left.
func (n *trieNode) coversRest(rest string, more, same bool) bool {
	if more {
		return n.covers(rest, same)
	}
	return len(n.rules) > 0 && !same
}

// patternCovers reports whether every value specific matches, general
// matches too. Both are patterns validation admits: `/`-separated
// segments, each a literal or one `*` between a prefix and a suffix.
func patternCovers(general, specific string) bool {
	for {
		g, gRest, gMore := strings.Cut(general, "/")
		s, sRest, sMore := strings.Cut(specific, "/")
		if gMore != sMore || !segmentCovers(compileSegment(g), compileSegment(s)) {
			return false
		}
		if !gMore {
			return true
		}
		general, specific = gRest, sRest
	}
}

// segmentCovers reports whether every segment specific matches, general
// matches too. A `*` matches any run of characters other than `/`, so a
// specific `p*s` matches values that start with any extension of p and
// end with any extension of s, and general must accept them all.
func segmentCovers(general, specific segmentPattern) bool {
	switch {
	case !general.star:
		return !specific.star && specific.prefix == general.prefix
	case !specific.star:
		return general.match(specific.prefix)
	default:
		return strings.HasPrefix(specific.prefix, general.prefix) &&
			strings.HasSuffix(specific.suffix, general.suffix)
	}
}

// canonicalPermissions returns declared, sorted by resource and verb, each
// once.
func canonicalPermissions(declared []plugintoken.Permission) []plugintoken.Permission {
	out := slices.Clone(declared)
	slices.SortFunc(out, func(a, b plugintoken.Permission) int {
		return cmp.Or(strings.Compare(a.Resource, b.Resource), strings.Compare(a.Verb, b.Verb))
	})
	return slices.Compact(out)
}

func appendPermissions(b []byte, declared []plugintoken.Permission) []byte {
	b = binary.AppendUvarint(b, uint64(len(declared)))
	for _, p := range declared {
		b = appendString(b, p.Resource)
		b = appendString(b, p.Verb)
	}
	return b
}

func appendStrings(b []byte, values []string) []byte {
	b = binary.AppendUvarint(b, uint64(len(values)))
	for _, v := range values {
		b = appendString(b, v)
	}
	return b
}

func appendString(b []byte, s string) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func sortedSet(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

// revisionCache holds a rule set's revisions by principal: its kind and,
// for a delegated token, the permissions its acting plugin declared. A
// rule set belongs to one snapshot of one Authorizer, whose revision key
// never changes, so a revision it caches stays right while it is used.
type revisionCache struct {
	mu        sync.RWMutex
	revisions map[string]Revision
}

// get returns the revision cached for key, computing and caching it if
// there is none. Past maxCachedRevisions it computes without caching.
func (c *revisionCache) get(key string, compute func() Revision) Revision {
	c.mu.RLock()
	rev, ok := c.revisions[key]
	c.mu.RUnlock()
	if ok {
		return rev
	}
	rev = compute()
	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.revisions[key]; ok {
		return cached
	}
	if len(c.revisions) < maxCachedRevisions {
		if c.revisions == nil {
			c.revisions = make(map[string]Revision)
		}
		c.revisions[key] = rev
	}
	return rev
}
