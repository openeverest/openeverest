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
	"slices"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/plugintoken"
)

// PrincipalKind is the kind of authenticated API principal.
type PrincipalKind string

const (
	// PrincipalUser is a human or external user.
	PrincipalUser PrincipalKind = "user"
	// PrincipalDelegated is a plugin acting for a user.
	PrincipalDelegated PrincipalKind = "delegated"
)

// ErrReservedSubject is returned for a user subject or group in a reserved
// non-human namespace.
var ErrReservedSubject = errors.New("reserved principal subject")

type delegationCtxKey struct{}

// Delegation is the server-verified state of a delegated user token.
type Delegation struct {
	Groups      []string
	Permissions []plugintoken.Permission
}

// WithDelegation stores verified delegated-token state in ctx.
func WithDelegation(ctx context.Context, delegation Delegation) context.Context {
	return context.WithValue(ctx, delegationCtxKey{}, delegation)
}

func delegationFromContext(ctx context.Context) (Delegation, bool) {
	delegation, ok := ctx.Value(delegationCtxKey{}).(Delegation)
	return delegation, ok
}

// ActorAllows reports whether a delegated user token's acting plugin
// declared exactly the action on the resource.
func ActorAllows(declared []plugintoken.Permission, resource, action string) bool {
	for _, p := range declared {
		if p.Resource == resource && p.Verb == action {
			return true
		}
	}
	return false
}

// ActorNarrow intersects a policy row's resource and action, which may be
// globs, with what a delegated token's acting plugin declared. It returns
// the resource/action pairs both allow.
func ActorNarrow(declared []plugintoken.Permission, resource, action string) [][2]string {
	var out [][2]string
	for _, p := range declared {
		if !matchesPolicy(p.Resource, resource) || !matchesPolicy(p.Verb, action) {
			continue
		}
		out = append(out, [2]string{p.Resource, p.Verb})
	}
	return out
}

// narrowRules narrows rules to what a delegated token's acting plugin
// declared: each rule's resource and action, which may be globs, become
// the declared pairs they match, its object and holder stay. It returns
// the rules each once, in canonical order.
func narrowRules(rules []Grant, declared []plugintoken.Permission) []Grant {
	var out []Grant
	seen := make(map[Grant]struct{})
	for _, r := range rules {
		for _, ra := range ActorNarrow(declared, r.Resource, r.Action) {
			g := Grant{Holder: r.Holder, Resource: ra[0], Action: ra[1], Object: r.Object}
			if _, ok := seen[g]; ok {
				continue
			}
			seen[g] = struct{}{}
			out = append(out, g)
		}
	}
	slices.SortFunc(out, compareGrants)
	return out
}

func matchesPolicy(declared, policy string) bool {
	if declared == "" || declared == ActionAll {
		return false
	}
	return globMatch(declared, policy)
}

func isReservedSubject(subject string) bool {
	return strings.HasPrefix(subject, plugintoken.SubjectPrefix) || strings.HasPrefix(subject, "svc:")
}
