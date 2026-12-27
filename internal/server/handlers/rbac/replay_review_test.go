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
	"maps"
	"slices"
	"strings"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// The differential test of self-access reviews: every call the replay
// harness sees is also asked as a review item, by the same caller, with
// the params the request binds. Those are the path params, the fields the
// operation declares read from the body, and the owner read from the
// stored object, as a client builds them from the object it renders. The
// review's decision is then compared with the RBAC handler's:
//
//   - a review that denies is a request the handler denies, and every grant
//     the review names is one the handler names, unless the handler answers
//     not found because the grant is on an object it read;
//   - a request the handler answers not found because of the object it read
//     is one the review denies;
//   - every grant the handler names that the review decided too, the review
//     names, as a reason or as an unmet condition.
//
// A review that is allowed while the handler denies is consistent when the
// handler's causes are all on parts of the body the review does not name,
// such as a monitoring destination a picker offers, or the edits of a
// preset copy the review answers conditional. A call that creates an exact
// copy of the preset its item names has no such parts: the review asks
// about that very body, so the handler denies it exactly when the review
// does (openeverest#3890). The one difference allowed is a review denied
// because the caller may not read the preset, or it does not exist: such a
// caller could not have built the copy, and the request, which reads no
// preset on the create path, may allow it. Calls that fail other than by a
// denial, lists, and items a review does not answer yet (one seeding from
// a backup without its instance) are not compared.
//
// The call is also one object of every scope that contains it, so each
// scope question it answers is compared too (compareScope): the item with
// each keyed param left out in turn, and with all of them left out. An
// item the client builds without an owner, as for an External backup, is
// itself a scope question; the handler checks such an object on the owner
// `*`, which is then the object compared.
//
// The reviewer has no handler to fetch through, only the presets the
// test's next answers, so every comparison also shows the review read
// nothing else. A copy of a preset is asked about with the preset the
// request names, and a data source from a backup with the instance the
// backup was taken from as sourceInstance, as a client names it from the
// backup it renders.
//
// TODO(openeverest#3818): also compare with the outcome of the same
// request with dryRun=Authorization.

// compareReview fails the test if the review of c disagrees with the
// handler's answer err.
func (r *replayHandler) compareReview(c *replayCall, err error) {
	r.t.Helper()
	if c.ctx == nil || c.op.List != nil {
		return
	}
	handlerDenied := errors.Is(err, ErrInsufficientPermissions)
	if err != nil && !handlerDenied {
		return
	}
	user, userErr := r.h.userGetter(c.ctx)
	if userErr != nil {
		return
	}
	bound := make(map[string]string, len(c.params))
	for name, value := range c.params {
		if value != "" {
			bound[name] = value
		}
	}
	next := r.shadow().next
	if bound["sourceBackup"] != "" && bound["sourceInstance"] == "" && answers(next, "GetBackup") {
		if backup, err := next.GetBackup(c.ctx, c.cluster, bound["namespace"], bound["sourceBackup"]); err == nil && backup.Spec.Origin.InstanceRef != nil {
			bound["sourceInstance"] = backup.Spec.Origin.InstanceRef.Name
		}
	}
	rev := &reviewer{authorizer: r.h.authorizer, user: user, presets: presetsByName{next: next, params: bound}}
	got := rev.review(c.ctx, api.SelfAccessReviewItem{Id: c.op.ID, Operation: c.op.ID, Params: &bound})
	if got.answer.Scope != nil {
		r.compareAbsentOwner(c, rev, bound, *got.answer.Scope, err)
		return
	}
	if r.compareDecision(c, bound, got, err, copyField(c, bound, next)) {
		r.compareScopes(c, rev, bound, got, err)
	}
}

// compareDecision compares the decision got of the bound item with the
// handler's answer err. copied is the field naming the preset the call
// creates an exact copy of, or empty. It reports whether the review
// decided the item.
func (r *replayHandler) compareDecision(c *replayCall, bound map[string]string, got reviewResult, err error, copied string) bool {
	r.t.Helper()
	answer := got.answer
	handlerDenied := errors.Is(err, ErrInsufficientPermissions)
	if *answer.Decision == api.SelfAccessReviewAnswerDecisionError {
		if answer.Error.Reason != reviewNotImplemented {
			r.t.Errorf("review %s %v: %s: %s", c.op.ID, bound, answer.Error.Reason, answer.Error.Message)
		}
		return false
	}

	reviewDenied := *answer.Decision == api.SelfAccessReviewAnswerDecisionDenied
	_, handlerCausesOf := Denial(err)
	hidden := slices.ContainsFunc(handlerCausesOf, func(c handlers.Cause) bool {
		return c.Reason == handlers.ReasonNotFoundOrDenied && c.Field == ""
	})
	// A denied answer lists no conditions, but the 403 names those the
	// body triggers too.
	reported := append(handlerCauses(answer.Reasons), got.unmet...)

	// A denial about the preset a copy names: one the caller may not read,
	// or that does not exist.
	aboutPreset := func(c handlers.Cause) bool { return copied != "" && c.Field == copied }
	if reviewDenied && !slices.ContainsFunc(handlerCauses(answer.Reasons), aboutPreset) {
		assert.True(r.t, handlerDenied, "review %s %v: the review denies %v; the handler allows", c.op.ID, bound, handlerCauses(answer.Reasons))
	}
	if copied != "" && handlerDenied {
		assert.True(r.t, reviewDenied, "review %s %v: the handler denies an exact copy of the preset %v; the review answers %s", c.op.ID, bound, handlerCausesOf, *answer.Decision)
	}
	if hidden {
		assert.True(r.t, reviewDenied, "review %s %v: the handler hides the object; the review answers %s", c.op.ID, bound, *answer.Decision)
	}
	if reviewDenied && handlerDenied && !hidden {
		for _, reason := range handlerCauses(answer.Reasons) {
			if aboutPreset(reason) {
				continue
			}
			assert.True(
				r.t, slices.ContainsFunc(handlerCausesOf, sameGrant(reason)) || slices.ContainsFunc(handlerCausesOf, withholds(reason)),
				"review %s %v: the review names %v, which the handler does not: %v", c.op.ID, bound, reason, handlerCausesOf,
			)
		}
	}
	for _, cause := range handlerCausesOf {
		if len(cause.Required) != 1 || cause.Reason == handlers.ReasonPluginTokenDenied || !slices.Contains(got.checked, cause.Required[0]) {
			continue
		}
		assert.True(
			r.t, slices.ContainsFunc(reported, sameGrant(cause)),
			"review %s %v: the handler names %v, which the review decided but does not name: %v", c.op.ID, bound, cause, reported,
		)
	}
	return true
}

// sameGrant returns whether a cause names the grant want names. A plugin's
// missing declaration is about a resource and an action, whatever the
// object.
func sameGrant(want handlers.Cause) func(handlers.Cause) bool {
	return func(c handlers.Cause) bool {
		if c.Reason == handlers.ReasonPluginTokenDenied || want.Reason == handlers.ReasonPluginTokenDenied {
			if len(c.Required) == 0 && len(want.Required) == 0 {
				// Refused whatever the user holds: no grant to compare.
				return c.Reason == want.Reason
			}
			return c.Reason == want.Reason && len(c.Required) == 1 && len(want.Required) == 1 &&
				c.Required[0].Resource == want.Required[0].Resource && c.Required[0].Action == want.Required[0].Action
		}
		return slices.Equal(c.Required, want.Required)
	}
}

// withholds returns whether a cause denies the grant want names on an
// object the handler read rather than was given, so names no object: the
// backup of a data source, answered not found or not permitted, or the
// instance that backup was taken from. A review names that object, as the
// client gives it as a param (sourceInstance).
func withholds(want handlers.Cause) func(handlers.Cause) bool {
	return func(c handlers.Cause) bool {
		if len(c.Required) > 0 || len(want.Required) != 1 || want.Field == "" || !strings.HasPrefix(c.Field, want.Field) {
			return false
		}
		grant := want.Required[0].Resource + ":" + want.Required[0].Action
		return c.Reason == handlers.ReasonNotFoundOrDenied || strings.Contains(c.Message, grant)
	}
}

// compareScopes compares the scopes that contain the bound item, which
// the review decided as got, with the handler's answer err: the item with
// each keyed param left out in turn, then with all of them left out.
//
// The handler is a ground truth for none: the call is an object of the
// scope, so the handler must deny it. It is not for all, because the
// handler also checks the parts of the body a review does not name; the
// decision got, which compareDecision held against the handler, is.
func (r *replayHandler) compareScopes(c *replayCall, rev *reviewer, bound map[string]string, got reviewResult, err error) {
	r.t.Helper()
	var keyed []string
	for _, name := range slices.Sorted(maps.Keys(bound)) {
		item := maps.Clone(bound)
		delete(item, name)
		if r.compareScope(c, rev, item, got, err) {
			keyed = append(keyed, name)
		}
	}
	if len(keyed) > 1 {
		item := maps.Clone(bound)
		for _, name := range keyed {
			delete(item, name)
		}
		r.compareScope(c, rev, item, got, err)
	}
}

// compareScope compares the answer to item, a scope that contains the
// bound item decided as got, with got and with the handler's answer err.
// It reports whether item is a scope question.
func (r *replayHandler) compareScope(c *replayCall, rev *reviewer, item map[string]string, got reviewResult, err error) bool {
	r.t.Helper()
	answer := rev.review(c.ctx, api.SelfAccessReviewItem{Id: c.op.ID, Operation: c.op.ID, Params: &item}).answer
	if answer.Scope == nil {
		if answer.Error != nil && answer.Error.Reason == reviewInternalError {
			r.t.Errorf("review %s %v: %s", c.op.ID, item, answer.Error.Message)
		}
		return false
	}
	decision := *got.answer.Decision
	switch *answer.Scope {
	case api.SelfAccessReviewAnswerScopeNone:
		if !errors.Is(err, ErrInsufficientPermissions) {
			r.t.Errorf("review %s %v: none, but the handler allows an object of it", c.op.ID, item)
		}
		assert.Equal(r.t, api.SelfAccessReviewAnswerDecisionDenied, decision, "review %s %v: none, but an object of it is %s", c.op.ID, item, decision)
	case api.SelfAccessReviewAnswerScopeAll:
		assert.Contains(
			r.t, []api.SelfAccessReviewAnswerDecision{api.SelfAccessReviewAnswerDecisionAllowed, api.SelfAccessReviewAnswerDecisionConditional}, decision,
			"review %s %v: all, but an object of it is %s", c.op.ID, item, decision,
		)
	case api.SelfAccessReviewAnswerScopeSome:
	}
	return true
}

// compareAbsentOwner compares the scope answer to the item a client builds
// for an object without an owner, such as an External backup, with the
// handler's answer err. The handler checks the object on the owner's
// absent value, `*`, which only a grant on every owner matches:
//
//   - the handler allows it only when the answer is all;
//   - when the answer is all, the handler denies it only for a grant the
//     scope does not check, on a part of the body the review does not name.
func (r *replayHandler) compareAbsentOwner(c *replayCall, rev *reviewer, item map[string]string, scope api.SelfAccessReviewAnswerScope, err error) {
	r.t.Helper()
	if err != nil && !errors.Is(err, ErrInsufficientPermissions) {
		return
	}
	ir, failure := rev.prepare(api.SelfAccessReviewItem{Id: c.op.ID, Operation: c.op.ID, Params: &item})
	if !assert.Nil(r.t, failure, "review %s %v", c.op.ID, item) {
		return
	}
	absent := c.op.Absent()
	unbound := ir.unbound()
	for _, name := range unbound {
		p, _ := operationParam(c.op, name)
		if _, ok := absent[name]; !ok || (p.In == rbac.FromStored && !c.fetched) {
			// The object is not known to lack it: the item left it out
			// because the call failed before reading it.
			return
		}
	}
	if err == nil {
		assert.Equal(r.t, api.SelfAccessReviewAnswerScopeAll, scope, "review %s %v: the handler allows the object without an owner", c.op.ID, item)
		return
	}
	if scope != api.SelfAccessReviewAnswerScopeAll {
		return
	}
	may, _ := ir.scopeChecks(c.op.Action, ir.requirements(), c.op.Conditional, unbound)
	_, causes := Denial(err)
	for _, cause := range causes {
		assert.NotEqual(r.t, handlers.ReasonNotFoundOrDenied, cause.Reason, "review %s %v: all, but the handler hides the object without an owner", c.op.ID, item)
		if len(cause.Required) != 1 {
			continue
		}
		for _, check := range may {
			assert.NotEqual(
				r.t, handlers.NewRequirement(check.Resource, check.Action, renderCheck(check.Object, item, absent)), cause.Required[0],
				"review %s %v: all, but the handler denies the object without an owner for a grant the scope checks", c.op.ID, item,
			)
		}
	}
}

// renderCheck returns the object of a scope check's template for params,
// an unbound param taking its absent value.
func renderCheck(template string, params, absent map[string]string) string {
	segments := strings.Split(template, "/")
	for i, segment := range segments {
		name, isParam := strings.CutPrefix(segment, "{")
		if !isParam {
			continue
		}
		name = strings.TrimSuffix(name, "}")
		if name == starParam {
			segments[i] = "*"
		} else if value := params[name]; value != "" {
			segments[i] = value
		} else {
			segments[i] = absent[name]
		}
	}
	return strings.Join(segments, "/")
}

// presetsByName lists the preset a review item names, as the test's next
// answers when it is got by name. It lists nothing else: a create mode,
// which needs every preset of a cluster, is left out, as when a list fails.
type presetsByName struct {
	next   handlers.Handler
	params map[string]string
}

func (p presetsByName) ListInstancePresets(ctx context.Context, cluster, namespace, _ string) (*corev1alpha1.InstancePresetList, error) {
	name := p.params["instancePreset"]
	if name == "" {
		return nil, errOnlyNamedPresets
	}
	preset, err := p.next.GetInstancePreset(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	item := *preset.DeepCopy()
	item.SetName(name)
	item.SetNamespace(namespace)
	return &corev1alpha1.InstancePresetList{Items: []corev1alpha1.InstancePreset{item}}, nil
}

func (p presetsByName) ListClusterInstancePresets(ctx context.Context, cluster, _ string) (*corev1alpha1.ClusterInstancePresetList, error) {
	name := p.params["clusterInstancePreset"]
	if name == "" {
		return nil, errOnlyNamedPresets
	}
	preset, err := p.next.GetClusterInstancePreset(ctx, cluster, name)
	if err != nil {
		return nil, err
	}
	item := *preset.DeepCopy()
	item.SetName(name)
	return &corev1alpha1.ClusterInstancePresetList{Items: []corev1alpha1.ClusterInstancePreset{item}}, nil
}

// errOnlyNamedPresets is the error of a list presetsByName can't answer.
var errOnlyNamedPresets = errors.New("the replay harness lists only the preset an item names")

// answers reports whether next answers method: a mock answers only the
// calls a test expects.
func answers(next handlers.Handler, method string) bool {
	m, ok := next.(*handlers.MockHandler)
	if !ok {
		return true
	}
	return slices.ContainsFunc(m.ExpectedCalls, func(c *mock.Call) bool { return c.Method == method })
}

// copyField returns the field naming the preset c's item names, when c
// creates an exact copy of it, as the handler tells one: the preset's spec,
// and no metadata besides the name, the namespace and the annotation
// naming it. It returns empty for any other call.
func copyField(c *replayCall, bound map[string]string, next handlers.Handler) string {
	instance, ok := c.body.(*corev1alpha1.Instance)
	if !ok || c.op.ID != "createInstance" {
		return ""
	}
	var (
		spec       corev1alpha1.InstanceSpec
		kind       string
		name       string
		annotation string
	)
	switch {
	case bound["instancePreset"] != "" && answers(next, "GetInstancePreset"):
		kind, name, annotation = instancePresetKind, bound["instancePreset"], common.InstancePresetAnnotation
		preset, err := next.GetInstancePreset(c.ctx, c.cluster, instance.GetNamespace(), name)
		if err != nil {
			return ""
		}
		spec = preset.Spec.InstanceSpec
	case bound["instancePreset"] == "" && bound["clusterInstancePreset"] != "" && answers(next, "GetClusterInstancePreset"):
		kind, name, annotation = clusterInstancePresetKind, bound["clusterInstancePreset"], common.ClusterInstancePresetAnnotation
		preset, err := next.GetClusterInstancePreset(c.ctx, c.cluster, name)
		if err != nil {
			return ""
		}
		spec = preset.Spec.InstanceSpec
	default:
		return ""
	}
	if presetMismatch(instance, spec, kind, name, annotation) != nil {
		return ""
	}
	return (&presetCopy{annotation: annotation}).field()
}
