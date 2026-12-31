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

// A self-access review answers, for each item, whether the caller may
// perform an API operation (spec 013 §4.10). It reads the operation's
// requirements from the table that drives enforcement (internal/rbac,
// generated from x-openeverest-authz) and asks the same Authorizer the
// handler asks, so a review and the request it stands for decide alike.
//
// A review answers from the item's params alone and reads nothing but the
// presets its items name (review_preset.go): the reviewer has no handler
// to fetch through, only a preset lister. Owner and source params are
// taken as given, and the checks they select run, including read-connection
// on the source of a clone or a restore (openeverest#3476). The real request
// still reads the stored object and checks its real owner, so a wrong
// owner in an item misleads only the client that sent it.
//
// An item that binds every param its checks are keyed on gets a decision:
//
//   - allowed;
//   - denied, with the causes the 403 of the request would carry;
//   - conditional: allowed, except that parts of the body need more, such
//     as backup schedules needing backups:create. Each unmet condition is
//     listed with its field and grant; a met one is not;
//   - error, for an item that could not be answered.
//
// An item that leaves a keyed param unbound asks about a scope instead,
// and gets all, some or none (review_scope.go).

// The reasons of a review item's error.
const (
	// reviewInvalidRequest is an item no version of the server answers,
	// such as a list asked about with a row's params: asking again
	// unchanged gets the same answer.
	reviewInvalidRequest = "InvalidRequest"
	// reviewNotImplemented is an item this version of the server can't
	// answer, such as an operation, param or expand it doesn't know, or a
	// preset copy that seeds from a backup without naming the instance it
	// was taken from. A newer server may answer it.
	reviewNotImplemented = "NotImplemented"
	// reviewInternalError is an item the policy could not be evaluated
	// for.
	reviewInternalError = "InternalError"
	// reviewUnavailable is an item whose answer depends on an object that
	// could not be read, such as a preset on a cluster that can't be
	// reached.
	reviewUnavailable = "Unavailable"
)

// reviewHookKind says what a review does with a hook the requirements
// table names. Hooks are hand-written checks on the request body or the
// stored object; a review has neither, only params.
type reviewHookKind int

const (
	// hookOnBody checks parts of the body a review does not name. The
	// references it checks are offered by pickers filtered by read, and the
	// changes it checks are settled by conditional and by the request
	// itself. What it derives from params the table also declares, as
	// requirements or conditions with EnforcedBy set, which a review runs.
	// On the preset path the body is the preset's exact copy, so a review
	// runs them on the copy once the preset is read (review_preset.go).
	hookOnBody reviewHookKind = iota
	// hookConditionPredicate tells whether a body triggers a condition.
	// A review has no body, so an unmet condition is listed instead.
	hookConditionPredicate
	// hookPresetMatch checks a body copies the preset it names. A review
	// asks about the exact copy, so it reads the preset and runs the
	// checks of the copy once every item has been decided this far
	// (review_preset.go).
	hookPresetMatch
	// hookObjectResolver builds a pseudo-operation's object from its
	// params.
	hookObjectResolver
	// hookNotReviewed decides what no review asks about: which list items
	// to keep, or which plugin proxy requests need nothing.
	hookNotReviewed
)

// reviewHooks classifies every hook the requirements table names for
// reviews. A hook the table gains must be added here, or reviews of the
// operations naming it are answered with an error.
//
//nolint:gochecknoglobals // the hooks, by name
var reviewHooks = map[string]reviewHookKind{
	"backupClassReadable":            hookOnBody,
	"copiesPreset":                   hookPresetMatch,
	"credentialsUsable":              hookOnBody,
	"credentialsUsableOnChange":      hookOnBody,
	"dataSourceReadable":             hookOnBody,
	"declaredPluginAsset":            hookNotReviewed,
	"eventObject":                    hookObjectResolver,
	"eventReadable":                  hookNotReviewed,
	"instanceChangeAuthorized":       hookOnBody,
	"instanceReferencesAuthorized":   hookOnBody,
	"monitoringClassReadable":        hookOnBody,
	"monitoringDestinationsReadable": hookOnBody,
	"presetChangeAuthorized":         hookOnBody,
	"presetReferencesAuthorized":     hookOnBody,
	"setsDataSource":                 hookConditionPredicate,
	"startsBackups":                  hookConditionPredicate,
	"startsVolumeSnapshotBackups":    hookConditionPredicate,
	"storageClassReadable":           hookOnBody,
	"userSecretReadable":             hookOnBody,
}

// objectResolver builds the resource and the object template of an
// operation whose object a template can't give, from the item's params.
type objectResolver func(params map[string]string) (string, rbac.ObjectTemplate, *api.SelfAccessReviewError)

//nolint:gochecknoglobals // the resolvers, by hook name
var objectResolvers = map[string]objectResolver{
	"eventObject": eventObject,
}

// eventObject is readEvents' object: the object of resource the events are
// about, named as its RBAC object is, with a namespace only for a
// namespaced resource.
func eventObject(params map[string]string) (string, rbac.ObjectTemplate, *api.SelfAccessReviewError) {
	resource := params["resource"]
	cluster, namespace, name := rbac.Segment{Param: "cluster"}, rbac.Segment{Param: "namespace"}, rbac.Segment{Param: "name"}
	switch {
	case resource == "":
		return "", nil, invalidItem("params.resource", "readEvents needs the resource whose events it asks about")
	case !slices.Contains(eventResourceNames(), resource):
		return "", nil, notImplementedItem("params.resource", fmt.Sprintf("no lifecycle events are recorded for resource %q", resource))
	case rbac.IsClusterNamespacedResource(resource):
		return resource, rbac.ObjectTemplate{cluster, namespace, name}, nil
	case params["namespace"] != "":
		return "", nil, invalidItem("params.namespace", fmt.Sprintf("%s is not namespaced", resource))
	}
	return resource, rbac.ObjectTemplate{cluster, name}, nil
}

// reviewer answers review items for one caller.
type reviewer struct {
	authorizer rbac.Authorizer
	user       rbac.User
	// presets reads the presets items name: the one read a review makes.
	presets presetLister
	// rows answers items about a list's rows, which a client may not ask
	// (listRow): for tests that check a list's scope against its rows.
	rows bool

	// clusterPresets are the presets of each cluster a create mode read,
	// read once however many items need them (review_create.go).
	clusterPresets map[string]*clusterPresets
}

// reviewResult is the answer to an item and the grants decided for it.
type reviewResult struct {
	answer api.SelfAccessReviewAnswer
	// checked are the grants the review decided, allowed or not, and
	// unmet the conditions it found unmet, which a denied answer does not
	// list: for tests that compare a review with the request it stands for.
	checked []handlers.Requirement
	unmet   []handlers.Cause
}

// itemReview is the review of one item.
type itemReview struct {
	*reviewer

	op     *rbac.Operation
	params map[string]string
	// resource and object are the operation's own grant.
	resource string
	object   rbac.ObjectTemplate

	reasons    []handlers.Cause
	conditions []condition
	checked    []handlers.Requirement

	// own is the decision of the operation's own grant.
	own rbac.Decision
	// preset is the preset the item asks to copy, once only the read of it
	// is left to decide (review_preset.go).
	preset *presetCopy
	// fallback is the answer of the own checks, which stands if the
	// alternative they fall back to denies too.
	fallback *ownAnswer
	// scopeAnswer is the answer of an item that leaves a keyed param
	// unbound (review_scope.go).
	scopeAnswer api.SelfAccessReviewAnswerScope
	// create is how the caller may create in a createInstance scope
	// (review_create.go).
	create *api.SelfAccessReviewCreate
}

// ownAnswer is what the own checks of an item found.
type ownAnswer struct {
	reasons    []handlers.Cause
	conditions []condition
}

// condition is an unmet condition of an item. scope is set when it is on
// an object the item leaves unbound: none when no object of the scope
// meets it, some when some may.
type condition struct {
	handlers.Cause

	scope api.SelfAccessReviewConditionScope
}

// boundConditions returns causes as conditions on the objects the item
// binds.
func boundConditions(causes []handlers.Cause) []condition {
	out := make([]condition, 0, len(causes))
	for _, c := range causes {
		out = append(out, condition{Cause: c})
	}
	return out
}

// conditionCauses returns the causes of conditions.
func conditionCauses(conditions []condition) []handlers.Cause {
	out := make([]handlers.Cause, 0, len(conditions))
	for _, c := range conditions {
		out = append(out, c.Cause)
	}
	return out
}

// review answers item.
func (r *reviewer) review(ctx context.Context, item api.SelfAccessReviewItem) reviewResult {
	return r.reviewAll(ctx, []api.SelfAccessReviewItem{item})[0]
}

// reviewAll answers items in order. The presets they ask to copy are read
// together, once every item has been decided up to that read. Once ctx is
// done the items left are not decided, so a cancelled request stops at
// the next item and gives back its in-flight slot.
func (r *reviewer) reviewAll(ctx context.Context, items []api.SelfAccessReviewItem) []reviewResult {
	reviews := make([]*itemReview, len(items))
	failures := make([]*api.SelfAccessReviewError, len(items))
	for i, item := range items {
		if err := ctx.Err(); err != nil {
			failures[i] = cancelledItem(err)
			continue
		}
		reviews[i], failures[i] = r.decideItem(ctx, item)
	}
	r.decideCopies(ctx, reviews, failures)
	results := make([]reviewResult, 0, len(items))
	for i, item := range items {
		results = append(results, answer(item, reviews[i], failures[i]))
	}
	return results
}

// decideItem decides item as far as its params allow.
func (r *reviewer) decideItem(ctx context.Context, item api.SelfAccessReviewItem) (*itemReview, *api.SelfAccessReviewError) {
	ir, failure := r.prepare(item)
	switch {
	case failure != nil:
	case ir.refusedToDelegated():
	default:
		failure = ir.listRow()
		if failure != nil || ir.op.Access != rbac.AccessGranted {
			break
		}
		if failure = ir.backupSourceUnnamed(); failure != nil {
			break
		}
		if unbound := ir.unbound(); len(unbound) > 0 {
			ir.scopeAnswer, failure = ir.scope(ctx, unbound)
			if failure == nil && ir.asksCreateMode() {
				ir.create, failure = ir.createMode(ctx)
			}
		} else {
			failure = ir.decide(ctx)
		}
	}
	return ir, failure
}

// answer is the answer to item, decided as ir and failure say.
func answer(item api.SelfAccessReviewItem, ir *itemReview, failure *api.SelfAccessReviewError) reviewResult {
	res := reviewResult{answer: api.SelfAccessReviewAnswer{Id: item.Id}}
	if ir != nil {
		res.checked, res.unmet = ir.checked, conditionCauses(ir.conditions)
	}
	switch {
	case failure != nil:
		res.answer.Decision = decision(api.SelfAccessReviewAnswerDecisionError)
		res.answer.Error = failure
	case ir.scopeAnswer != "":
		res.answer.Scope = &ir.scopeAnswer
		res.answer.Create = ir.create
		if len(ir.conditions) > 0 {
			res.answer.Conditions = apiConditions(ir.conditions)
		}
	case len(ir.reasons) > 0:
		res.answer.Decision = decision(api.SelfAccessReviewAnswerDecisionDenied)
		res.answer.Reasons = apiCauses(ir.reasons)
	case len(ir.conditions) > 0:
		res.answer.Decision = decision(api.SelfAccessReviewAnswerDecisionConditional)
		res.answer.Conditions = apiConditions(ir.conditions)
	default:
		res.answer.Decision = decision(api.SelfAccessReviewAnswerDecisionAllowed)
	}
	return res
}

// prepare looks item's operation up and checks its params.
func (r *reviewer) prepare(item api.SelfAccessReviewItem) (*itemReview, *api.SelfAccessReviewError) {
	op, ok := rbac.LookupOperation(item.Operation)
	if !ok {
		return nil, notImplementedItem("operation", fmt.Sprintf("unknown operation %q", item.Operation))
	}
	if item.Expand != nil {
		// A client lists the namespaces the caller may read and asks about
		// each (openeverest#3819).
		return nil, notImplementedItem("expand", fmt.Sprintf("expand %q is not supported: list the namespaces the caller may read, and ask about each", *item.Expand))
	}
	params := make(map[string]string)
	if item.Params != nil {
		for _, name := range slices.Sorted(maps.Keys(*item.Params)) {
			if _, ok := operationParam(op, name); !ok {
				return nil, notImplementedItem("params."+name, fmt.Sprintf("operation %s takes no param %q", op.ID, name))
			}
			if value := (*item.Params)[name]; value != "" {
				params[name] = value
			}
		}
	}
	ir := &itemReview{reviewer: r, op: op, params: params, resource: op.Resource, object: op.Object}
	if op.ObjectResolver != "" {
		resolve, ok := objectResolvers[op.ObjectResolver]
		if !ok {
			return nil, &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("operation %s has no object resolver %s", op.ID, op.ObjectResolver)}
		}
		resource, object, failure := resolve(params)
		if failure != nil {
			return nil, failure
		}
		ir.resource, ir.object = resource, object
	}
	return ir, nil
}

// operationParam returns op's param named name: one of its own, or, for a
// list, one of its items'.
func operationParam(op *rbac.Operation, name string) (rbac.Param, bool) {
	if p, ok := op.Param(name); ok {
		return p, true
	}
	if op.List != nil {
		for _, p := range op.List.Params {
			if p.Name == name {
				return p, true
			}
		}
	}
	return rbac.Param{}, false
}

// unbound returns the params the item leaves unbound that its checks are
// keyed on: its own object's, and those a requirement that may apply reads
// from the stored object, as an owner. A requirement on a body reference
// the item does not name is not keyed: pickers filtered by read offer
// those. An item that binds every param it is keyed on gets nothing.
func (ir *itemReview) unbound() []string {
	var keyed []string
	addUnbound := func(object rbac.ObjectTemplate, ownObject bool) bool {
		added := false
		for _, name := range object.Params() {
			if ir.params[name] != "" || slices.Contains(keyed, name) {
				continue
			}
			if p, known := operationParam(ir.op, name); !ownObject && known && p.In == rbac.FromBody {
				continue
			}
			keyed = append(keyed, name)
			added = true
		}
		return added
	}
	addUnbound(ir.object, true)
	// A requirement's When may hold only once an unbound param is keyed,
	// and its object may then key another.
	for changed := true; changed; {
		changed = false
		for _, req := range ir.requirements() {
			if may, _ := ir.whenRange(req.When, keyed); may && addUnbound(req.Object, false) {
				changed = true
			}
		}
	}
	return keyed
}

// refusedToDelegated denies, and reports, an item about an operation the
// caller's delegated token may not call whatever the user holds, as the
// request is refused.
func (ir *itemReview) refusedToDelegated() bool {
	if !ir.op.RefusesDelegated || ir.user.Kind != rbac.PrincipalDelegated {
		return false
	}
	ir.reasons = append(ir.reasons, causesOf(refusedToDelegated("call "+ir.op.ID))...)
	return true
}

// listRow returns the error of an item about a list that binds a param of
// its rows, so asks whether one row is visible: the list response decides
// that, and a review asks only whether the list may show anything, with
// the rows' params left out.
func (ir *itemReview) listRow() *api.SelfAccessReviewError {
	if ir.op.List == nil || ir.rows {
		return nil
	}
	for _, p := range ir.op.List.Params {
		if _, own := ir.op.Param(p.Name); !own && ir.params[p.Name] != "" {
			return invalidItem("params."+p.Name, fmt.Sprintf("%s lists the items the caller may see: ask without a row's params whether it may show any", ir.op.ID))
		}
	}
	return nil
}

// backupSourceUnnamed returns the error of an item that seeds from a
// backup, as sourceBackup, without naming the instance the backup was
// taken from, as sourceInstance. The request reads the backup to find that
// instance and checks the caller may read its backups; a review reads no
// backups, so without it the check would go unanswered, and an answer
// would claim what the request may deny. A client names the instance from
// the backup it renders; for a backup with none, such as one of an
// External storage, it dry-runs the request instead (dryRun=Authorization).
// A preset copy whose preset seeds from a backup is answered the same way,
// once the preset is read (copyNeedsSource).
func (ir *itemReview) backupSourceUnnamed() *api.SelfAccessReviewError {
	if ir.params["sourceBackup"] == "" || ir.params["sourceInstance"] != "" {
		return nil
	}
	if _, ok := operationParam(ir.op, "sourceInstance"); !ok {
		return nil
	}
	return &api.SelfAccessReviewError{
		Reason: reviewNotImplemented,
		Message: fmt.Sprintf(
			"backup %q is answered only given the instance it was taken from, as sourceInstance: name it, or dry-run the request instead (dryRun=Authorization)",
			ir.params["sourceBackup"],
		),
		Field: new("params.sourceInstance"),
	}
}

// unboundIn returns the first param of object the item leaves unbound.
func (ir *itemReview) unboundIn(object rbac.ObjectTemplate) (string, bool) {
	for _, name := range object.Params() {
		if ir.params[name] == "" {
			return name, true
		}
	}
	return "", false
}

// requirements returns the grants the operation needs besides its own:
// its requirements and, for a list, each item's.
func (ir *itemReview) requirements() []rbac.Requirement {
	if ir.op.List == nil {
		return ir.op.Requires
	}
	return append(slices.Clone(ir.op.Requires), ir.op.List.Requires...)
}

// decide decides a bound item in the order enforcement does: the own grant,
// or the alternative when that is denied and applies; then requirements;
// then conditions; then the alternative, if the own grant opens it too.
// Denials after the own grant are collected, so the item names everything
// it lacks, like the 403 of the request.
func (ir *itemReview) decide(ctx context.Context) *api.SelfAccessReviewError {
	object, _ := ir.object.Render(ir.params, nil)
	d, err := ir.check(ctx, ir.resource, ir.op.Action, object)
	if err != nil {
		return err
	}
	ir.own = d
	if !d.Allowed {
		if alt := ir.op.Alternative; alt != nil && alt.When.Holds(ir.params) {
			return ir.decideAlternative(ctx, alt, object)
		}
		ir.deny(d, grant{reason: handlers.ReasonMissingPermission}, ir.resource, ir.op.Action, object)
		return nil
	}
	if err := ir.require(ctx, ir.requirements()); err != nil {
		return err
	}
	if err := ir.conditional(ctx); err != nil {
		return err
	}
	if err := ir.hooks(ir.op.Hooks); err != nil {
		return err
	}
	if alt := ir.op.Alternative; alt != nil && alt.Fallback && alt.When.Holds(ir.params) {
		return ir.decideFallback(ctx, alt)
	}
	return nil
}

// decideFallback decides an item that names a preset, which the own grant
// allows, by the alternative the own grant opens too: a caller with
// instances:create may create an exact copy of a preset it can read,
// whatever the preset pins (openeverest#3563). The item asks about the
// exact copy, so the own checks the table leaves to the body are run on it
// too, even when the table's allow it outright (openeverest#3890). As in
// enforcement, the own answer stands when the alternative denies too.
// Otherwise the alternative allows the item, and what the own checks found
// becomes the conditions of a body it does not allow, such as an edited
// copy. A preset is read with the other items' first (review_preset.go).
//
// A preset the caller may not read is one it can't copy: the item is
// denied, whatever the own grant allows, as it is on the alternative.
func (ir *itemReview) decideFallback(ctx context.Context, alt *rbac.Alternative) *api.SelfAccessReviewError {
	ir.fallback = &ownAnswer{reasons: ir.reasons, conditions: ir.conditions}
	ir.reasons, ir.conditions = nil, nil
	if err := ir.require(ctx, alt.Requires); err != nil {
		return err
	}
	if len(ir.reasons) > 0 {
		ir.denyCopy(ir.reasons)
		return nil
	}
	if err := ir.hooks(alt.Hooks); err != nil {
		return err
	}
	if ir.preset == nil {
		ir.allowFallback()
	}
	return nil
}

// allowFallback answers an item the alternative allows after its own
// checks did not: what they found is what a body the alternative does not
// allow needs.
func (ir *itemReview) allowFallback() {
	ir.conditions = append(boundConditions(ir.fallback.reasons), ir.fallback.conditions...)
}

// denyFallback answers an item the alternative denies too, as its own
// checks did, as enforcement tells only their denial.
func (ir *itemReview) denyFallback() {
	ir.reasons, ir.conditions = ir.fallback.reasons, ir.fallback.conditions
}

// decideAlternative decides an item whose own grant is denied by the
// operation's alternative: instances:create-from-preset for an exact copy
// of the preset the item names. The preset must be readable. Whether the
// caller may create a copy of it, with everything it pins, depends on the
// preset, which is read with the other items' (review_preset.go).
func (ir *itemReview) decideAlternative(ctx context.Context, alt *rbac.Alternative, object string) *api.SelfAccessReviewError {
	d, err := ir.check(ctx, ir.resource, alt.Action, object)
	if err != nil {
		return err
	}
	if !d.Allowed {
		ir.deny(d, grant{reason: handlers.ReasonMissingPermission}, ir.resource, alt.Action, object)
		return nil
	}
	if err := ir.require(ctx, alt.Requires); err != nil {
		return err
	}
	if len(ir.reasons) > 0 {
		return nil
	}
	return ir.hooks(alt.Hooks)
}

// require decides the requirements that apply to the item's params and
// whose objects it binds, collecting their denials. A requirement a hook
// enforces is decided too: the hook reads from the body or the stored
// object what the item gives as a param.
func (ir *itemReview) require(ctx context.Context, requires []rbac.Requirement) *api.SelfAccessReviewError {
	for _, req := range requires {
		if !req.When.Holds(ir.params) {
			continue
		}
		if _, unbound := ir.unboundIn(req.Object); unbound {
			continue
		}
		object, _ := req.Object.Render(ir.params, nil)
		d, err := ir.check(ctx, req.Resource, req.Action, object)
		if err != nil {
			return err
		}
		if d.Allowed {
			continue
		}
		g := grant{reason: handlers.ReasonMissingPermission, field: req.Field}
		if req.Reference {
			g.reason = handlers.ReasonReferenceNotPermitted
		}
		ir.deny(d, g, req.Resource, req.Action, object)
	}
	return nil
}

// conditional decides the operation's conditions. One a bound param
// implies, such as the data source a clone's sourceInstance implies, is
// required outright. Any other is listed when it is unmet: the item is
// then allowed only for a body that does not trigger it. A condition met
// for every object it may be about is not listed.
func (ir *itemReview) conditional(ctx context.Context) *api.SelfAccessReviewError {
	for _, cond := range ir.op.Conditional {
		if kind, ok := reviewHooks[cond.When]; !ok || kind != hookConditionPredicate {
			return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("condition %s of operation %s is not a predicate reviews know", cond.When, ir.op.ID)}
		}
		g := grant{reason: handlers.ReasonMissingPermission, field: cond.Field}
		implied := slices.ContainsFunc(cond.ImpliedBy, func(name string) bool { return ir.params[name] != "" })
		segments, bound := cond.Object.Segments(ir.params, nil)
		if !bound {
			// Only a grant for the whole scope meets it.
			scope, err := ir.authorizer.Scope(ctx, ir.user, rbac.ScopeRequest{Resource: cond.Resource, Action: cond.Action, Object: segments})
			if err != nil {
				return policyError(err)
			}
			if scope != rbac.ScopeAll {
				object := strings.Join(wildcards(segments), "/")
				causes := causesOf(denialOf(ir.user, rbac.Decision{Reason: rbac.ReasonNoGrant}, g, handlers.NewRequirement(cond.Resource, cond.Action, object)))
				for _, c := range causes {
					ir.conditions = append(ir.conditions, condition{Cause: c, scope: conditionScope(scope)})
				}
			}
			continue
		}
		object := strings.Join(segments, "/")
		d, err := ir.check(ctx, cond.Resource, cond.Action, object)
		if err != nil {
			return err
		}
		switch {
		case d.Allowed:
		case implied:
			ir.deny(d, g, cond.Resource, cond.Action, object)
		default:
			ir.conditions = append(ir.conditions, boundConditions(causesOf(denialOf(ir.user, d, g, handlers.NewRequirement(cond.Resource, cond.Action, object))))...)
		}
	}
	return nil
}

// conditionScope returns the scope of a condition not every object of the
// scope meets.
func conditionScope(scope rbac.ScopeResult) api.SelfAccessReviewConditionScope {
	if scope == rbac.ScopeNone {
		return api.SelfAccessReviewConditionScopeNone
	}
	return api.SelfAccessReviewConditionScopeSome
}

// hooks answers for the hooks the table names on the item's path: those
// on the body are not a review's to run, and a preset match leaves the
// item to be decided once its preset is read.
func (ir *itemReview) hooks(names []string) *api.SelfAccessReviewError {
	for _, name := range names {
		kind, ok := reviewHooks[name]
		switch {
		case !ok:
			return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("operation %s names hook %s, which reviews do not know", ir.op.ID, name)}
		case kind == hookOnBody:
		case kind == hookPresetMatch:
			ir.preset = ir.presetCopy()
		default:
			return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("operation %s names hook %s, which reviews do not run", ir.op.ID, name)}
		}
	}
	return nil
}

// check decides resource:action:object for the caller.
func (ir *itemReview) check(ctx context.Context, resource, action, object string) (rbac.Decision, *api.SelfAccessReviewError) {
	ir.checked = append(ir.checked, handlers.NewRequirement(resource, action, object))
	d, err := ir.authorizer.Decide(ctx, ir.user, rbac.Request{Resource: resource, Action: action, Object: object})
	if err != nil {
		return rbac.Decision{}, policyError(err)
	}
	return d, nil
}

// deny records the denial d of resource:action:object, named as g says.
// The item names every object it is keyed on, so the denial names the
// grant even where the request, which reads its owner from the stored
// object, answers not found.
func (ir *itemReview) deny(d rbac.Decision, g grant, resource, action, object string) {
	ir.reasons = append(ir.reasons, causesOf(denialOf(ir.user, d, g, handlers.NewRequirement(resource, action, object)))...)
}

// wildcards returns segments with each unbound one "*", as the grant
// covering every value names it.
func wildcards(segments []string) []string {
	out := make([]string, 0, len(segments))
	for _, s := range segments {
		if s == rbac.Unbound {
			s = "*"
		}
		out = append(out, s)
	}
	return out
}

// decision returns a pointer to d, as an answer holds it.
//
//nolint:modernize // go-consistent reads new(d) as a zero-value allocation
func decision(d api.SelfAccessReviewAnswerDecision) *api.SelfAccessReviewAnswerDecision {
	return &d
}

func invalidItem(field, message string) *api.SelfAccessReviewError {
	return &api.SelfAccessReviewError{Reason: reviewInvalidRequest, Message: message, Field: new(field)}
}

func notImplementedItem(field, message string) *api.SelfAccessReviewError {
	return &api.SelfAccessReviewError{Reason: reviewNotImplemented, Message: message, Field: new(field)}
}

// cancelledItem answers an item left undecided because the request was
// cancelled. Nobody reads it: the handler returns the cancellation instead.
func cancelledItem(err error) *api.SelfAccessReviewError {
	return &api.SelfAccessReviewError{Reason: reviewUnavailable, Message: fmt.Sprintf("the review was not answered: %v", err)}
}

func policyError(err error) *api.SelfAccessReviewError {
	return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("the policy could not be evaluated: %v", err)}
}

// apiCauses returns causes as the API writes them.
// oneVerdict returns answer if it has exactly one of a decision and a
// scope, as the contract promises a client, and an error answer otherwise.
func oneVerdict(answer api.SelfAccessReviewAnswer) api.SelfAccessReviewAnswer {
	if (answer.Decision == nil) != (answer.Scope == nil) {
		return answer
	}
	return api.SelfAccessReviewAnswer{
		Id:       answer.Id,
		Decision: decision(api.SelfAccessReviewAnswerDecisionError),
		Error:    &api.SelfAccessReviewError{Reason: reviewInternalError, Message: "the answer has no single verdict"},
	}
}

// apiConditions returns the conditions an answer lists.
func apiConditions(conditions []condition) *[]api.SelfAccessReviewCondition {
	causes := *apiCauses(conditionCauses(conditions))
	out := make([]api.SelfAccessReviewCondition, 0, len(conditions))
	for i, c := range causes {
		cond := api.SelfAccessReviewCondition{Reason: c.Reason, Message: c.Message, Field: c.Field, Required: c.Required}
		if scope := conditions[i].scope; scope != "" {
			cond.Scope = &scope
		}
		out = append(out, cond)
	}
	return &out
}

func apiCauses(causes []handlers.Cause) *[]api.APIErrorCause {
	out := make([]api.APIErrorCause, 0, len(causes))
	for _, c := range causes {
		cause := api.APIErrorCause{Reason: new(c.Reason), Message: new(c.Message)}
		if c.Field != "" {
			cause.Field = new(c.Field)
		}
		if len(c.Required) > 0 {
			required := make([]api.PermissionRequirement, 0, len(c.Required))
			for _, r := range c.Required {
				req := api.PermissionRequirement{Resource: r.Resource, Action: r.Action, Cluster: r.Cluster}
				if r.Namespace != "" {
					req.Namespace = new(r.Namespace)
				}
				if r.Name != "" {
					req.Name = new(r.Name)
				}
				required = append(required, req)
			}
			cause.Required = &required
		}
		out = append(out, cause)
	}
	return &out
}
