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
	"maps"
	"slices"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// An item that leaves a keyed param unbound asks about every object in
// that position (spec 013 §4.10): createInstance with {cluster, namespace}
// asks whether the caller may create an instance of any name there, and
// deleteBackup without an owner asks about every backup in the namespace.
// The answer comes from the policy's patterns through
// Authorizer.ScopeOperation, never from listing objects:
//
//   - all: one grant covers, for the whole scope, each check the operation
//     may make for its params, so every object is allowed. Its decision is
//     allowed or conditional: the conditions a body triggers are not part
//     of the scope, as they are not part of a decision.
//   - none: no object in the scope can be allowed.
//   - some: anything else, so ask per object. It does not mean that any
//     object is allowed.
//
// An all or some answer lists the conditions not every object of the
// scope meets, each with its own scope: none when no object meets it, so
// a form never offers that part of the body, and some when it depends on
// the params left out, which a bound item then answers (#3855).
//
// The checks are those a bound item of the scope would be decided on: the
// own grant, the requirements, and the conditions a bound param implies,
// each on the objects the item binds or leaves to the scope. A requirement
// whose When depends on an unbound param applies to some objects of the
// scope and not others: all counts it, since it may apply, and none does
// not, since it may not. A requirement on a body reference the item does
// not name is skipped, as for a bound item.
//
// An unbound param takes every value. An owner the object may lack, such
// as a backup's instance, also takes none: enforcement then checks the
// object on the owner's absent value, `*`, and its Whens see the owner
// unset, as getBackup's check on the storage of an External backup does.
// An owner is a keyed param, so an External backup, which has none, is
// asked about with its owner unbound, and is allowed exactly when the
// answer is all: only a grant on every owner matches `*`. A missing owner
// thus answers no more widely than all: it can hide an action but never
// allow one.
//
// A scope reads no preset. An item that names one asks about exact copies
// of it, which need whatever the preset's spec references, such as
// secrets:use on a Secret it names, on top of the grants a scope checks.
// So such an item is never all, only some or none, and lists no
// conditions: the bound item, with a name, answers the copy's
// (openeverest#3891).

// scope answers an item that leaves out the keyed params in unbound, with
// the conditions of an all or some answer.
func (ir *itemReview) scope(ctx context.Context, unbound []string) (api.SelfAccessReviewAnswerScope, *api.SelfAccessReviewError) {
	answer, failure := ir.scopeOf(ctx, unbound)
	if failure != nil || answer == api.SelfAccessReviewAnswerScopeNone || ir.namesPreset() {
		return answer, failure
	}
	return answer, ir.scopeConditions(ctx)
}

// scopeOf answers an item that leaves out the keyed params in unbound.
func (ir *itemReview) scopeOf(ctx context.Context, unbound []string) (api.SelfAccessReviewAnswerScope, *api.SelfAccessReviewError) {
	may, must := ir.scopeChecks(ir.op.Action, ir.requirements(), ir.op.Conditional, unbound)
	answer, failure := ir.askScope(ctx, may)
	if failure != nil {
		return "", failure
	}
	if answer == rbac.ScopeAll {
		// Every object is decided on the operation's own path, so its
		// hooks are the ones a bound item runs.
		if failure := ir.hooks(ir.op.Hooks); failure != nil {
			return "", failure
		}
		if ir.namesPreset() {
			return api.SelfAccessReviewAnswerScopeSome, nil
		}
		return api.SelfAccessReviewAnswerScopeAll, nil
	}
	if len(must) != len(may) {
		if answer, failure = ir.askScope(ctx, must); failure != nil {
			return "", failure
		}
	}
	if answer != rbac.ScopeNone {
		return api.SelfAccessReviewAnswerScopeSome, nil
	}
	// The own path allows no object. The alternative is taken for an
	// object whose own grant is denied, or, for a Fallback, whose own
	// checks deny it, so it must allow none either.
	return ir.alternativeScope(ctx, unbound)
}

// scopeConditions lists the conditions of a scope answer that not every
// object of the scope meets, each with its scope. One on an object the item
// leaves unbound is met by a grant for the whole scope, and is otherwise
// none or some as the policy's patterns say. One on an object the item
// binds is the same for every object of the scope, so it is none when
// denied. One a bound param implies is part of the scope already.
func (ir *itemReview) scopeConditions(ctx context.Context) *api.SelfAccessReviewError {
	for _, cond := range ir.op.Conditional {
		if kind, ok := reviewHooks[cond.When]; !ok || kind != hookConditionPredicate {
			return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("condition %s of operation %s is not a predicate reviews know", cond.When, ir.op.ID)}
		}
		if slices.ContainsFunc(cond.ImpliedBy, func(name string) bool { return ir.params[name] != "" }) {
			continue
		}
		unmet, failure := ir.scopeCondition(ctx, cond)
		if failure != nil {
			return failure
		}
		ir.conditions = append(ir.conditions, unmet...)
	}
	return nil
}

// scopeCondition returns cond as a scope answer lists it, or nothing when
// every object of the scope meets it.
func (ir *itemReview) scopeCondition(ctx context.Context, cond rbac.Condition) ([]condition, *api.SelfAccessReviewError) {
	segments, bound := cond.Object.Segments(ir.params, nil)
	scope, decided, object := rbac.ScopeNone, rbac.Decision{Reason: rbac.ReasonNoGrant}, strings.Join(segments, "/")
	if bound {
		d, failure := ir.check(ctx, cond.Resource, cond.Action, object)
		if failure != nil || d.Allowed {
			return nil, failure
		}
		decided = d
	} else {
		var err error
		if scope, err = ir.authorizer.Scope(ctx, ir.user, rbac.ScopeRequest{Resource: cond.Resource, Action: cond.Action, Object: segments}); err != nil {
			return nil, policyError(err)
		}
		if scope == rbac.ScopeAll {
			return nil, nil
		}
		object = strings.Join(wildcards(segments), "/")
	}
	g := grant{reason: handlers.ReasonMissingPermission, field: cond.Field}
	causes := causesOf(denialOf(ir.user, decided, g, handlers.NewRequirement(cond.Resource, cond.Action, object)))
	out := make([]condition, 0, len(causes))
	for _, c := range causes {
		out = append(out, condition{Cause: c, scope: conditionScope(scope)})
	}
	return out, nil
}

// alternativeScope answers none when the operation's alternative allows
// no object of the scope either, and some otherwise. A Fallback is entered
// with the own grant as well as with the alternative's action, so it
// allows none only when neither does.
func (ir *itemReview) alternativeScope(ctx context.Context, unbound []string) (api.SelfAccessReviewAnswerScope, *api.SelfAccessReviewError) {
	alt := ir.op.Alternative
	if alt == nil {
		return api.SelfAccessReviewAnswerScopeNone, nil
	}
	if altMay, _ := ir.whenRange(alt.When, unbound); !altMay {
		return api.SelfAccessReviewAnswerScopeNone, nil
	}
	_, altMust := ir.scopeChecks(alt.Action, alt.Requires, nil, unbound)
	answer, failure := ir.askScope(ctx, altMust)
	if failure == nil && answer == rbac.ScopeNone && alt.Fallback {
		_, fallbackMust := ir.scopeChecks(ir.op.Action, alt.Requires, nil, unbound)
		answer, failure = ir.askScope(ctx, fallbackMust)
	}
	switch {
	case failure != nil:
		return "", failure
	case answer == rbac.ScopeNone:
		return api.SelfAccessReviewAnswerScopeNone, nil
	default:
		return api.SelfAccessReviewAnswerScopeSome, nil
	}
}

// scopeChecks returns the checks of a path of the operation, the grant of
// action on the item's object and requires: those that may apply to an
// object of the scope, and those that must apply to every one. The
// conditions a param implies are required outright, as for a bound item.
func (ir *itemReview) scopeChecks(
	action string,
	requires []rbac.Requirement,
	conditions []rbac.Condition,
	unbound []string,
) ([]rbac.OperationCheck, []rbac.OperationCheck) {
	own := rbac.OperationCheck{Resource: ir.resource, Action: action, Object: scopeTemplate(ir.object)}
	may, must := []rbac.OperationCheck{own}, []rbac.OperationCheck{own}
	add := func(when rbac.When, resource, action string, object rbac.ObjectTemplate) {
		if ir.leavesUnkeyed(object, unbound) {
			return
		}
		mayApply, mustApply := ir.whenRange(when, unbound)
		check := rbac.OperationCheck{Resource: resource, Action: action, Object: scopeTemplate(object)}
		if mayApply {
			may = append(may, check)
		}
		if mustApply {
			must = append(must, check)
		}
	}
	for _, req := range requires {
		add(req.When, req.Resource, req.Action, req.Object)
	}
	for _, cond := range conditions {
		if len(cond.ImpliedBy) > 0 {
			add(rbac.When{AnySet: cond.ImpliedBy}, cond.Resource, cond.Action, cond.Object)
		}
	}
	return may, must
}

// leavesUnkeyed reports whether object has a param the item leaves
// unbound that is not keyed: a body reference it does not name.
func (ir *itemReview) leavesUnkeyed(object rbac.ObjectTemplate, unbound []string) bool {
	return slices.ContainsFunc(object.Params(), func(name string) bool {
		return ir.params[name] == "" && !slices.Contains(unbound, name)
	})
}

// starParam names, in a scope check, a template's literal segment `*`, an
// object that stands for every object in that position, such as
// createBackupImport's {cluster}/{namespace}/*. A scope check's template
// holds no `*`, so the segment is a param bound to the value `*`, which
// only a grant of `*` there matches, as when it is decided.
const starParam = "anyObject"

// scopeTemplate returns object as a scope check's template.
func scopeTemplate(object rbac.ObjectTemplate) string {
	parts := make([]string, 0, len(object))
	for _, s := range object {
		switch {
		case s.Param != "":
			parts = append(parts, "{"+s.Param+"}")
		case s.Literal == "*":
			parts = append(parts, "{"+starParam+"}")
		default:
			parts = append(parts, s.Literal)
		}
	}
	return strings.Join(parts, "/")
}

// askScope asks the authorizer about checks, with the item's params bound
// and the keyed params it leaves out unbound.
func (ir *itemReview) askScope(ctx context.Context, checks []rbac.OperationCheck) (rbac.ScopeResult, *api.SelfAccessReviewError) {
	params := make(map[string]string)
	for _, c := range checks {
		for segment := range strings.SplitSeq(c.Object, "/") {
			name, isParam := strings.CutPrefix(segment, "{")
			name = strings.TrimSuffix(name, "}")
			value := ir.params[name]
			if name == starParam {
				value = "*"
			}
			if !isParam || value == "" {
				continue
			}
			if strings.Contains(value, "/") {
				return "", invalidItem("params."+name, fmt.Sprintf("%q names no object: a name holds no '/'", value))
			}
			params[name] = value
		}
	}
	answer, err := ir.authorizer.ScopeOperation(ctx, ir.user, rbac.OperationRequest{Requirements: checks, Params: params})
	if err != nil {
		return "", policyError(err)
	}
	return answer, nil
}

// whenRange reports whether w holds for some value of the unbound params,
// and whether it holds for every value. An unbound param takes any
// non-empty value, or none if the object may lack it; a param neither
// bound nor unbound is unset. A When only tells set params from unset
// ones and compares two, so it is evaluated on one value of each kind:
// unset, a value no other param has, one the unbound params share, and
// each bound value it compares with.
func (ir *itemReview) whenRange(w rbac.When, unbound []string) (bool, bool) {
	if len(unbound) == 0 {
		holds := w.Holds(ir.params)
		return holds, holds
	}
	absent := ir.op.Absent()
	choices := make([][]string, len(unbound))
	for i, name := range unbound {
		choices[i] = []string{"\x00" + name, "\x00shared"}
		if _, ok := absent[name]; ok {
			choices[i] = append(choices[i], "")
		}
		for _, other := range w.Differ {
			if value := ir.params[other]; value != "" {
				choices[i] = append(choices[i], value)
			}
		}
	}
	params := make(map[string]string, len(ir.params)+len(unbound))
	maps.Copy(params, ir.params)
	may, must := false, true
	var try func(i int)
	try = func(i int) {
		if i == len(unbound) {
			holds := w.Holds(params)
			may, must = may || holds, must && holds
			return
		}
		for _, value := range choices[i] {
			params[unbound[i]] = value
			try(i + 1)
		}
	}
	try(0)
	return may, must
}
