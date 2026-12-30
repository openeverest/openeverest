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
	"errors"
	"fmt"
	"iter"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// ErrPolicySyntax is returned when a policy has a syntax error.
var errPolicySyntax = errors.New("policy syntax error")

// The values of a p line, in order.
const (
	termSubject = iota
	termResource
	termAction
	termObject
	policyLineTerms
)

// DroppedRule is a policy line that is valid but can never match, because a
// segment of its object is a pattern no DNS-1123 name matches. Such a line
// grants nothing, so it is dropped from the policy rather than rejecting
// the policy, and reported.
type DroppedRule struct {
	// Rule is the p line without its leading "p": subject, resource, action
	// and object.
	Rule []string
	// Reason says why no object matches the line.
	Reason string
}

func (d DroppedRule) String() string {
	return fmt.Sprintf("'p, %s': %s", strings.Join(d.Rule, ", "), d.Reason)
}

// validatePolicy rejects a policy with an invalid p line, given its p
// lines and the roles its g lines assign, and returns the lines that are
// valid but can never match, which the caller drops.
func validatePolicy(policy [][]string, roles []string) ([]DroppedRule, error) {
	// check basic policy syntax.
	for _, policy := range policy {
		if err := validateTerms(policy); err != nil {
			return nil, errors.Join(errPolicySyntax, err)
		}
	}

	// ensure that non-existent roles are not used.
	if err := checkRoles(roles, policy); err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}

	// lines naming a removed resource grant nothing: drop them rather than
	// check them against the resources that exist.
	removed, policy := removedResourceRules(policy)

	// ensure that non-existent resources are not used.
	if err := checkResourceNames(policy); err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}

	// ensure that non-existent actions are not used.
	if err := checkActionNames(policy); err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}

	// ensure that every object has the segment count of its resource's tier.
	if err := checkObjectArity(policy); err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}

	return append(removed, unsatisfiableRules(policy)...), nil
}

// removedResources are the resources a recent release removed, with why. A
// policy written for an earlier release may still name one, so a line that
// does is dropped and reported instead of rejecting the policy.
//
//nolint:gochecknoglobals // immutable lookup table
var removedResources = map[string]string{
	// TODO: remove after the first release without the InstalledExtension
	// CRD (the one after 2.0.0-alpha.2); from then on, the validator rejects
	// the name like any other unknown resource.
	"installed-extensions": "the InstalledExtension resource was removed, so the line grants nothing",
}

// removedResourceRules splits the lines naming a removed resource from the
// others, returning the former as dropped rules.
func removedResourceRules(policies [][]string) ([]DroppedRule, [][]string) {
	var (
		dropped []DroppedRule
		kept    = make([][]string, 0, len(policies))
	)
	for _, policy := range policies {
		if reason, ok := removedResources[policy[termResource]]; ok {
			dropped = append(dropped, DroppedRule{Rule: policy, Reason: reason})
			continue
		}
		kept = append(kept, policy)
	}
	return dropped, kept
}

func logDroppedRules(l *zap.SugaredLogger, dropped []DroppedRule) {
	for _, d := range dropped {
		l.Warnf("Ignoring RBAC policy line %s", d)
	}
}

// Validation is what validating a valid policy found.
type Validation struct {
	// Dropped are the lines that can never match: they are dropped, so
	// they grant nothing.
	Dropped []DroppedRule
	// Warnings are lines that work, but likely not as their author meant.
	Warnings []PolicyWarning
}

// ValidatePolicy validates a policy from either Kubernetes or local file.
//
// It returns an error if the policy is invalid, and otherwise what
// validating it found.
func ValidatePolicy(
	ctx context.Context,
	k kubernetes.KubernetesConnector,
	filepath string,
) (Validation, error) {
	snapshot, dropped, err := loadKubeOrFileSnapshot(ctx, k, filepath)
	if errors.Is(err, errPolicySyntax) {
		return Validation{}, err
	}
	if err != nil {
		return Validation{}, errors.Join(errPolicySyntax, err)
	}
	return Validation{Dropped: dropped, Warnings: namespaceReadWarnings(snapshot.policy)}, nil
}

// PolicyWarning is a policy line that works, but likely not as its author
// meant.
type PolicyWarning struct {
	// Rule is the p line without its leading "p": subject, resource, action
	// and object.
	Rule []string
	// Reason says what is likely wrong with it.
	Reason string
}

func (w PolicyWarning) String() string {
	return fmt.Sprintf("'p, %s': %s", strings.Join(w.Rule, ", "), w.Reason)
}

// namespaceReadWarnings warns about each rule in a namespace that someone
// it applies to may not read the namespace of: the UI offers only the
// namespaces a user may read, so it would not show them those (spec 013
// §4.6, §4.9). Someone is each subject the policy names that is not a
// role, whether assigned or named role:…: a user, or a group of the
// identity provider. A role no one holds warns about nothing. A user who
// gets namespaces:read through another group is still warned about, as
// the policy can't tell which groups a user is in.
func namespaceReadWarnings(p *policy) []PolicyWarning {
	roles := make(map[string]bool)
	for _, held := range p.roles {
		for _, role := range held {
			roles[role] = true
		}
	}
	subjects := make(map[string]bool)
	for _, names := range []iter.Seq[string]{maps.Keys(p.byHolder), maps.Keys(p.roles)} {
		for name := range names {
			if !roles[name] && !strings.HasPrefix(name, common.EverestRBACRolePrefix) {
				subjects[name] = true
			}
		}
	}

	// unread lists, for each rule, the subjects it applies to who may not
	// read its namespace.
	unread := make(map[Grant][]string)
	for _, subject := range slices.Sorted(maps.Keys(subjects)) {
		rules := p.resolve([]string{subject}).Rules()
		for _, r := range rules {
			segments := strings.Split(r.Object, "/")
			if len(segments) != 3 || slices.ContainsFunc(rules, readsNamespace(segments[0], segments[1])) {
				continue
			}
			unread[r] = append(unread[r], subject)
		}
	}
	var out []PolicyWarning
	for _, r := range p.rules {
		who, ok := unread[r]
		if !ok {
			continue
		}
		segments := strings.Split(r.Object, "/")
		out = append(out, PolicyWarning{
			Rule: []string{r.Holder, r.Resource, r.Action, r.Object},
			Reason: fmt.Sprintf(
				"%s may not read namespace %s/%s (namespaces:read), so the UI does not show it to them",
				strings.Join(who, ", "), segments[0], segments[1],
			),
		})
	}
	return out
}

// readsNamespace returns whether a rule allows namespaces:read on every
// namespace the patterns cluster/namespace match.
func readsNamespace(cluster, namespace string) func(Grant) bool {
	return func(g Grant) bool {
		segments := strings.Split(g.Object, "/")
		return len(segments) == 2 &&
			compileSegment(g.Resource).match(ResourceNamespaces) && compileSegment(g.Action).match(ActionRead) &&
			patternCovers(g.Object, cluster+"/"+namespace)
	}
}

func checkResourceNames(policies [][]string) error {
	knownResources := make(map[string]struct{})
	for _, resource := range AllResources {
		knownResources[resource] = struct{}{}
	}
	for _, policy := range policies {
		resourceName := policy[1]
		if resourceName == "*" {
			continue
		}
		if _, ok := knownResources[resourceName]; !ok {
			if resourceName == "monitoring-configs" {
				return fmt.Errorf("resource name '%s' was removed; use '%s' instead", resourceName, ResourceMonitoringDestinations)
			}
			return fmt.Errorf("unknown resource name '%s'", resourceName)
		}
	}
	return nil
}

func checkActionNames(policies [][]string) error {
	for _, policy := range policies {
		if policy[2] == "deploy" {
			return fmt.Errorf("action 'deploy' was renamed; use '%s' instead", ActionCreateFromPreset)
		}
		if !ValidateAction(policy[2]) {
			return fmt.Errorf("unknown action '%s'", policy[2])
		}
	}
	return nil
}

func checkRoles(roles []string, policies [][]string) error {
	for _, policy := range policies {
		roleName := policy[0]
		if !strings.HasPrefix(roleName, common.EverestRBACRolePrefix) {
			continue
		}
		if roleName == common.EverestAdminRole {
			// Its fine to not assign the admin role to any user.
			continue
		}
		if !slices.Contains(roles, roleName) {
			return fmt.Errorf("role '%s' does not exist", roleName)
		}
	}
	return nil
}

// checkObjectArity rejects a line whose object has a segment count other
// than its resource's tier: globMatch never lets `*` cross `/`, so
// such a line would silently never match (spec 013 §4.1). The `*` resource
// spans every tier, so its object may have the segment count of any tier.
func checkObjectArity(policies [][]string) error {
	for _, policy := range policies {
		resource, object := policy[termResource], policy[termObject]
		segments := strings.Count(object, "/") + 1
		if resource == "*" {
			if segments > objectTiers {
				return fmt.Errorf("object '%s' has %d segments, but objects have at most %d (%s)",
					object, segments, objectTiers, objectFormat(objectTiers),
				)
			}
			continue
		}
		want, ok := objectArity(resource)
		if !ok {
			return fmt.Errorf("resource '%s' has no scope tier", resource)
		}
		if segments != want {
			return fmt.Errorf("object '%s' has %d segments, but '%s' objects have %d (%s), so the line would never match",
				object, segments, resource, want, objectFormat(want),
			)
		}
	}
	return nil
}

// The number of `/`-separated segments in the objects of each scope tier
// (spec 013 §4.2).
const (
	arityGlobal            = 1 // name
	arityClusterScoped     = 2 // cluster/name
	arityClusterNamespaced = 3 // cluster/namespace/name
	objectTiers            = arityClusterNamespaced
)

// objectArity returns the number of segments in the objects of the
// resource, or false for a resource in no scope tier.
func objectArity(resource string) (int, bool) {
	switch {
	case IsGlobalResource(resource):
		return arityGlobal, true
	case IsClusterScopedResource(resource):
		return arityClusterScoped, true
	case IsClusterNamespacedResource(resource):
		return arityClusterNamespaced, true
	default:
		return 0, false
	}
}

func objectFormat(arity int) string {
	return [...]string{"name", "cluster/name", "cluster/namespace/name"}[arity-1]
}

// unsatisfiableRules returns the lines with an object segment that no
// DNS-1123 name can match.
func unsatisfiableRules(policies [][]string) []DroppedRule {
	var dropped []DroppedRule
	for _, policy := range policies {
		for segment := range strings.SplitSeq(policy[termObject], "/") {
			if reason := unsatisfiableSegment(segment); reason != "" {
				dropped = append(dropped, DroppedRule{
					Rule:   policy,
					Reason: fmt.Sprintf("no DNS-1123 name matches '%s': %s", segment, reason),
				})
				break
			}
		}
	}
	return dropped
}

// unsatisfiableSegment returns why no DNS-1123 name matches the object
// segment, or "" if one does. Object segments are cluster, namespace and
// object names, which are DNS-1123 labels or subdomains: lowercase
// alphanumerics, `-` and `.`, starting and ending with an alphanumeric.
//
// The segment has passed validateTerms, so it is non-empty, holds at most
// one `*` and is otherwise made of lowercase alphanumerics, `-` and `:`.
// The `*` matches any string, the empty one included, so only the literal
// text around it can rule a name out. Length limits are deliberately not
// checked.
func unsatisfiableSegment(segment string) string {
	if strings.Contains(segment, ":") {
		return "names never contain ':'"
	}
	prefix, suffix, hasStar := strings.Cut(segment, "*")
	if !hasStar {
		suffix = prefix
	}
	// Without a `*`, the prefix and the suffix are the whole name. With
	// one, the `*` can supply the first or last character only when the
	// prefix or suffix next to it is empty.
	if strings.HasPrefix(prefix, "-") {
		return "names start with an alphanumeric character"
	}
	if strings.HasSuffix(suffix, "-") {
		return "names end with an alphanumeric character"
	}
	return ""
}

// Per-position charsets: the old single pattern `^[/*-_:a-zA-Z0-9]+$` hid a
// `*-_` range (0x2A-0x5F) that admitted glob metacharacters — an accepted term
// like `prod/[db` makes the matcher return ErrBadPattern at enforce time and
// fails every request. Subjects additionally allow `.`/`@`/`+` (email local
// parts, subaddressing included — they previously validated only *because* of
// that range bug).
var (
	subjectTermRegex = regexp.MustCompile(`^[/*_:.@+a-zA-Z0-9-]+$`)
	otherTermRegex   = regexp.MustCompile(`^[/*:a-z0-9-]+$`)
)

// validateTerms checks the values of a p line one by one: their count, the
// characters each position allows and, in the positions matched with
// globMatch (resource, action and object), the pattern grammar.
func validateTerms(terms []string) error {
	if len(terms) != policyLineTerms {
		return fmt.Errorf("policy line 'p, %s' has %d values, want %d",
			strings.Join(terms, ", "), len(terms), policyLineTerms,
		)
	}
	for i, term := range terms {
		if i != termSubject {
			if err := validatePattern(term); err != nil {
				return fmt.Errorf("invalid policy term '%s': %w", term, err)
			}
		}
		re := otherTermRegex
		if i == termSubject {
			re = subjectTermRegex
		}
		if !re.MatchString(term) {
			return fmt.Errorf("invalid policy term '%s'", term)
		}
	}
	return nil
}

// validatePattern enforces the only glob form policies may use, a single `*`
// matching within one `/`-separated segment (spec 013 §4.1, §4.6). The
// policy model's globMatch is doublestar.Match, whose other forms would
// defeat arity checks: `**` crosses `/`, so one line would grant objects of
// every arity. The evaluator implements only the form validation admits.
func validatePattern(term string) error {
	if strings.ContainsAny(term, `?[]{}\`) {
		return errors.New("'?', '[...]', '{...}' and '\\' are not supported: the only wildcard is a single '*' per segment")
	}
	for segment := range strings.SplitSeq(term, "/") {
		switch {
		case segment == "":
			return errors.New("empty segment")
		case strings.Contains(segment, "**"):
			return errors.New("'**' is not supported: it crosses '/', so it would match objects of every scope; use '*', one line per scope")
		case strings.Count(segment, "*") > 1:
			return errors.New("at most one '*' per segment")
		}
	}
	return nil
}
