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
	"regexp"
	"slices"
	"strings"

	"github.com/casbin/casbin/v2"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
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
// grants nothing, so it is dropped from the enforcer rather than rejecting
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

// validatePolicy rejects a policy with an invalid p line and returns the
// lines that are valid but can never match, which the caller drops.
func validatePolicy(enforcer *casbin.Enforcer) ([]DroppedRule, error) {
	// check basic policy syntax.
	policy, err := enforcer.GetPolicy()
	if err != nil {
		return nil, err
	}
	for _, policy := range policy {
		if err := validateTerms(policy); err != nil {
			return nil, errors.Join(errPolicySyntax, err)
		}
	}

	// ensure that non-existent roles are not used.
	roles, err := enforcer.GetAllRoles()
	if err != nil {
		return nil, err
	}
	if err := checkRoles(roles, policy); err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}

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

	return unsatisfiableRules(policy), nil
}

// dropRules removes the dropped rules from the enforcer.
func dropRules(enforcer casbin.IEnforcer, dropped []DroppedRule) error {
	for _, d := range dropped {
		// RemovePolicies needs a batch adapter, which ours are not.
		if _, err := enforcer.RemovePolicy(d.Rule); err != nil {
			return fmt.Errorf("drop %s: %w", d, err)
		}
	}
	return nil
}

func logDroppedRules(l *zap.SugaredLogger, dropped []DroppedRule) {
	for _, d := range dropped {
		l.Warnf("Ignoring RBAC policy line %s", d)
	}
}

// ValidatePolicy validates a policy from either Kubernetes or local file.
//
// It returns an error if the policy is invalid, and otherwise the lines that
// can never match: the enforcer drops them, so they grant nothing.
func ValidatePolicy(
	ctx context.Context,
	k kubernetes.KubernetesConnector,
	filepath string,
) ([]DroppedRule, error) {
	_, dropped, err := newKubeOrFileEnforcer(ctx, k, filepath)
	if errors.Is(err, errPolicySyntax) {
		return nil, err
	}
	if err != nil {
		return nil, errors.Join(errPolicySyntax, err)
	}
	return dropped, nil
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
// than its resource's tier: casbin's globMatch never lets `*` cross `/`, so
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
// matching within one `/`-separated segment (spec 013 §4.1, §4.6). Casbin's
// globMatch is doublestar.Match, whose other forms would defeat arity
// checks: `**` crosses `/`, so one line would grant objects of every arity.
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

//nolint:nonamedreturns
func newKubeOrFileEnforcer(
	ctx context.Context,
	kubeClient kubernetes.KubernetesConnector,
	filePath string,
) (e *casbin.Enforcer, dropped []DroppedRule, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cannot create enforcer: %v", r)
			e = nil
			dropped = nil
		}
	}()
	if filePath != "" {
		return newFileEnforcer(filePath)
	}
	return newConfigMapEnforcer(ctx, kubeClient, zap.NewNop().Sugar())
}
