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
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// The replay harness runs every call a test makes to the RBAC handler
// through the requirements table too (internal/rbac, generated from the
// x-openeverest-authz extensions of the OpenAPI document), and fails the test
// when the table's verdict differs from the handler's. A test opts in by
// building its handler with replay. The test's own assertions keep checking
// the handler, so when openeverest#3820 replaces a hand-written method with
// one generated from the table, the tests that pass through replay keep
// both honest.
//
// The table is interpreted here the way generated gates will run it: the
// operation's own grant, then the alternative, then requirements and hooks,
// with denials collected; fetch-then-enforce when the own grant is keyed on
// the stored object; and lists filtered item by item. Hooks are the
// hand-written helpers they name, run on a shadow handler whose next answers
// as the test's does without counting the calls.

// replayHandler is an RBAC handler whose every operation is replayed
// through the requirements table.
type replayHandler struct {
	h *rbacHandler
	t testing.TB
}

var _ handlers.Handler = (*replayHandler)(nil)

// replay returns h with every operation replayed through the requirements
// table, failing t when a verdict differs.
func replay(tb testing.TB, h *rbacHandler) *replayHandler {
	tb.Helper()
	return &replayHandler{h: h, t: tb}
}

func (r *replayHandler) SetNext(next handlers.Handler) {
	r.h.SetNext(next)
}

// replayCall is an operation called with its arguments.
type replayCall struct {
	op      *rbac.Operation
	cluster string
	// params are the path params; those the body holds are added.
	params map[string]string
	// body is the request body: an object, or a merge patch.
	body any
	// stored fetches the object the path names.
	stored func(next handlers.Handler) (any, error)
	// list fetches the unfiltered list.
	list func(next handlers.Handler) (any, error)
	// ctx is the context the call was made with, for the review of the
	// same call (replay_review_test.go).
	ctx context.Context //nolint:containedctx // the call's, kept until it is compared
	// fetched is set once the stored object is read, and params hold its
	// fields.
	fetched bool
}

// verdict is what the table decides for a call.
type verdict struct {
	err error
	// kept are the items a list keeps; hidden is an unknown cluster
	// answered empty.
	kept   []json.RawMessage
	hidden bool
	// mismatch is a difference the interpretation itself found, such as a
	// fetch the test's next does not expect.
	mismatch string
}

func (r *replayHandler) call(id, cluster string, params map[string]string) *replayCall {
	r.t.Helper()
	op, ok := rbac.LookupOperation(id)
	if !ok {
		r.t.Fatalf("replay: operation %s is not in the requirements table", id)
	}
	params["cluster"] = cluster
	return &replayCall{op: op, cluster: cluster, params: params}
}

// shadow returns a handler that decides as r's and whose next answers as
// r's without recording the calls on it, so a test's call counts are its
// handler's alone.
func (r *replayHandler) shadow() *rbacHandler {
	next := r.h.next
	if m, ok := next.(*handlers.MockHandler); ok {
		copied := &handlers.MockHandler{}
		for _, expected := range m.ExpectedCalls {
			c := copied.On(expected.Method, expected.Arguments...).Return(expected.ReturnArguments...)
			if expected.RunFn != nil {
				c.Run(expected.RunFn)
			}
		}
		next = copied
	}
	return &rbacHandler{authorizer: r.h.authorizer, log: zap.NewNop().Sugar(), userGetter: r.h.userGetter, next: next}
}

// evaluate decides c with the requirements table.
func (r *replayHandler) evaluate(ctx context.Context, c *replayCall) (v verdict) { //nolint:nonamedreturns // the recover sets it
	c.ctx = ctx
	defer func() {
		if p := recover(); p != nil {
			v = verdict{mismatch: fmt.Sprintf("the table's checks panicked: %v", p)}
		}
	}()
	sh := r.shadow()
	if c.op.RefusesDelegated {
		if user, err := sh.userGetter(ctx); err == nil && user.Kind == rbac.PrincipalDelegated {
			return verdict{err: refusedToDelegated("call " + c.op.ID)}
		}
	}
	if c.op.List != nil {
		return evaluateList(ctx, sh, c)
	}
	if c.op.Access != rbac.AccessGranted {
		return verdict{}
	}
	if err := bodyParams(c); err != nil {
		return verdict{mismatch: err.Error()}
	}
	return verdict{err: evaluateOne(ctx, sh, c)}
}

func evaluateOne(ctx context.Context, sh *rbacHandler, c *replayCall) error {
	op, params := c.op, c.params
	for _, p := range op.Params {
		if p.Required && params[p.Name] == "" {
			return noInstanceNamed(p.Field())
		}
	}

	// Fetch-then-enforce: the own grant is keyed on the stored object, so
	// a plugin's missing declaration is told before the fetch, and every
	// later denial is answered as not found.
	fetched := false
	fetch := func() error {
		if fetched {
			return nil
		}
		fetched = true
		stored, err := c.stored(sh.next)
		if err != nil {
			return err
		}
		c.fetched = true
		return objectParams(stored, op.Params, rbac.FromStored, params)
	}
	if op.FetchesStored() {
		if err := evaluateStoredGrant(ctx, sh, c, fetch); err != nil {
			return err
		}
		return evaluateChecks(ctx, sh, c, op.Requires, op.Hooks, fetch)
	}
	if err := evaluateOwnGrant(ctx, sh, c); err != nil {
		return err
	}
	alt := op.Alternative
	if alt != nil && usesAlternative(ctx, sh, c) {
		return evaluateChecks(ctx, sh, c, alt.Requires, alt.Hooks, fetch)
	}
	ownErr := evaluateChecks(ctx, sh, c, op.Requires, op.Hooks, fetch)
	if ownErr == nil || alt == nil || !alt.Fallback || !alt.When.Holds(c.params) || !errors.Is(ownErr, ErrInsufficientPermissions) {
		return ownErr
	}
	// The own grant opens the alternative too: it allows what the own
	// checks deny, and the alternative's denial is not told.
	err := evaluateChecks(ctx, sh, c, alt.Requires, alt.Hooks, fetch)
	if errors.Is(err, ErrInsufficientPermissions) {
		return ownErr
	}
	return err
}

// evaluateStoredGrant checks an own grant keyed on the stored object: a
// plugin's missing declaration is told before the fetch, and a denial
// after it is answered as not found.
func evaluateStoredGrant(ctx context.Context, sh *rbacHandler, c *replayCall, fetch func() error) error {
	op := c.op
	if err := sh.requireDeclared(ctx, c.cluster, c.params["namespace"], op.Resource, op.Action); err != nil {
		return err
	}
	if err := fetch(); err != nil {
		return sh.fetchError(ctx, err, c.cluster, op.Action, op.Resource)
	}
	object, _ := op.Object.Render(c.params, op.Absent())
	return sh.requireFetched(ctx, op.Resource, op.Action, object)
}

// evaluateOwnGrant checks the operation's own grant, or its alternative
// when that is denied and applies.
func evaluateOwnGrant(ctx context.Context, sh *rbacHandler, c *replayCall) error {
	op := c.op
	object, _ := op.Object.Render(c.params, op.Absent())
	if op.Alternative == nil {
		return sh.require(ctx, op.Resource, op.Action, object)
	}
	user, d, err := sh.decide(ctx, rbac.Request{Resource: op.Resource, Action: op.Action, Object: object})
	if err != nil || d.Allowed {
		return err
	}
	if !op.Alternative.When.Holds(c.params) {
		return denialOf(user, d, grant{reason: handlers.ReasonMissingPermission}, handlers.NewRequirement(op.Resource, op.Action, object))
	}
	return sh.require(ctx, op.Resource, op.Alternative.Action, object)
}

// usesAlternative reports whether the own grant was denied, so the
// alternative's checks run instead of the operation's. It asks again
// rather than thread the answer through, as a decision has no side effect.
func usesAlternative(ctx context.Context, sh *rbacHandler, c *replayCall) bool {
	object, _ := c.op.Object.Render(c.params, c.op.Absent())
	_, d, err := sh.decide(ctx, rbac.Request{Resource: c.op.Resource, Action: c.op.Action, Object: object})
	return err == nil && !d.Allowed
}

// evaluateChecks runs requirements, then hooks, collecting their denials.
// A requirement keyed on the stored object fetches it, and its denial is
// answered as not found.
func evaluateChecks(ctx context.Context, sh *rbacHandler, c *replayCall, requires []rbac.Requirement, hooks []string, fetch func() error) error {
	var denied denials
	for _, req := range requires {
		if req.EnforcedBy != "" {
			continue
		}
		stored := usesStored(c.op, req)
		if stored {
			if err := fetch(); err != nil {
				return err
			}
		}
		if !req.When.Holds(c.params) {
			continue
		}
		if stored {
			object, _ := req.Object.Render(c.params, c.op.Absent())
			if err := sh.requireFetched(ctx, req.Resource, req.Action, object); err != nil {
				return err
			}
			continue
		}
		object, _ := req.Object.Render(c.params, c.op.Absent())
		var err error
		switch {
		case req.Reference:
			err = sh.requireRef(ctx, req.Field, req.Resource, req.Action, object)
		case req.Field != "":
			err = sh.requireAt(ctx, req.Field, req.Resource, req.Action, object)
		default:
			err = sh.require(ctx, req.Resource, req.Action, object)
		}
		if err := denied.add(err); err != nil {
			return err
		}
	}
	for _, name := range hooks {
		hook, ok := replayHooks[name]
		if !ok {
			return fmt.Errorf("replay: no hook %s", name)
		}
		if err := denied.add(hook(ctx, sh, c)); err != nil {
			return err
		}
	}
	return denied.err()
}

func usesStored(op *rbac.Operation, req rbac.Requirement) bool {
	for _, name := range req.Object.Params() {
		if p, ok := op.Param(name); ok && p.In == rbac.FromStored {
			return true
		}
	}
	return false
}

// listErrorVerdict is the verdict when listing fails: on a cluster the
// server does not know, an empty list unless the caller holds a grant
// there.
func listErrorVerdict(ctx context.Context, sh *rbacHandler, c *replayCall, err error) verdict {
	uc := c.op.List.UnknownCluster
	if !handlers.IsClusterNotFound(err) || uc.Action == "" {
		return verdict{err: err}
	}
	held, grantErr := sh.holdsGrantIn(ctx, c.cluster, uc.Action, uc.Resources...)
	switch {
	case grantErr != nil:
		return verdict{err: grantErr}
	case !held:
		return verdict{hidden: true}
	}
	return verdict{err: err}
}

// evaluateList filters a list item by item.
func evaluateList(ctx context.Context, sh *rbacHandler, c *replayCall) verdict {
	op, l := c.op, c.op.List
	resp, err := c.list(sh.next)
	if err != nil {
		return listErrorVerdict(ctx, sh, c, err)
	}
	items, err := itemsOf(resp, l.Items)
	if err != nil {
		return verdict{mismatch: err.Error()}
	}
	absent := op.Absent()
	kept := []json.RawMessage{}
	for _, item := range items {
		params := make(map[string]string, len(c.params))
		maps.Copy(params, c.params)
		if err := objectParams(item, l.Params, rbac.FromItem, params); err != nil {
			return verdict{mismatch: err.Error()}
		}
		var grants []rbac.Requirement
		if op.Access == rbac.AccessGranted {
			grants = append(grants, rbac.Requirement{Resource: op.Resource, Action: op.Action, Object: op.Object})
		}
		allowed := true
		for _, g := range append(grants, l.Requires...) {
			if !g.When.Holds(params) {
				continue
			}
			object, _ := g.Object.Render(params, absent)
			err := sh.enforce(ctx, g.Resource, g.Action, object)
			if errors.Is(err, ErrInsufficientPermissions) {
				allowed = false
				break
			}
			if err != nil {
				return verdict{err: err}
			}
		}
		for _, name := range l.Hooks {
			if !allowed {
				break
			}
			hook, ok := replayListHooks[name]
			if !ok {
				return verdict{mismatch: "replay: no list hook " + name}
			}
			if allowed, err = hook(ctx, sh, c, item); err != nil {
				return verdict{err: err}
			}
		}
		if allowed {
			kept = append(kept, item)
		}
	}
	return verdict{kept: kept}
}

// bodyParams adds to c's params those its body holds.
func bodyParams(c *replayCall) error {
	if c.body == nil {
		return nil
	}
	if _, isPatch := c.body.([]byte); isPatch {
		return nil
	}
	return objectParams(c.body, c.op.Params, rbac.FromBody, c.params)
}

// objectParams sets in params the params of source found in object.
func objectParams(object any, params []rbac.Param, source rbac.ParamSource, into map[string]string) error {
	doc, err := jsonDocument(object)
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	for _, p := range params {
		if p.In != source {
			continue
		}
		value := valueAt(doc, p.From)
		if s, ok := value.(string); ok {
			into[p.Name] = s
		} else {
			delete(into, p.Name)
		}
	}
	return nil
}

func valueAt(doc any, path []string) any {
	for _, key := range path {
		m, ok := doc.(map[string]any)
		if !ok {
			return nil
		}
		doc = m[key]
	}
	return doc
}

// itemsOf returns the items of a list response at path.
func itemsOf(resp any, path []string) ([]json.RawMessage, error) {
	doc, err := jsonDocument(resp)
	if err != nil {
		return nil, fmt.Errorf("replay: %w", err)
	}
	value := valueAt(doc, path)
	if value == nil {
		return nil, nil
	}
	array, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("replay: the list response has no array at %v", path)
	}
	items := make([]json.RawMessage, 0, len(array))
	for _, item := range array {
		raw, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		items = append(items, raw)
	}
	return items, nil
}

// compare fails the test if the handler's err is not the verdict.
func (r *replayHandler) compare(c *replayCall, want verdict, err error) {
	r.t.Helper()
	r.compareReview(c, err)
	if want.mismatch != "" {
		r.t.Errorf("replay %s: %s", c.op.ID, want.mismatch)
		return
	}
	wantDenied := errors.Is(want.err, ErrInsufficientPermissions)
	gotDenied := errors.Is(err, ErrInsufficientPermissions)
	switch {
	case wantDenied || gotDenied:
		if !assert.Equal(r.t, wantDenied, gotDenied, "replay %s: the table denies: %v; the handler answers: %v", c.op.ID, want.err, err) {
			return
		}
		wantMessage, wantCauses := Denial(want.err)
		gotMessage, gotCauses := Denial(err)
		assert.Equal(r.t, wantMessage, gotMessage, "replay %s: the table and the handler deny differently", c.op.ID)
		assert.Equal(r.t, wantCauses, gotCauses, "replay %s: the table and the handler name different causes", c.op.ID)
	case want.err != nil:
		// A failure that is no denial, such as a failed fetch: the handler
		// must fail too. Handlers word such errors their own way.
		assert.Error(r.t, err, "replay %s: the table fails with %v; the handler does not", c.op.ID, want.err)
	}
	// Allowed by the table: the handler forwarded the call, and any error
	// is the next handler's.
}

// compareList fails the test if the handler's list is not the verdict's.
func (r *replayHandler) compareList(c *replayCall, want verdict, got any, err error) {
	r.t.Helper()
	r.compare(c, want, err)
	if want.mismatch != "" || want.err != nil || err != nil {
		return
	}
	items, itemsErr := itemsOf(got, c.op.List.Items)
	require.NoError(r.t, itemsErr)
	if want.hidden {
		assert.Empty(r.t, items, "replay %s: the table hides an unknown cluster; the handler lists items", c.op.ID)
		return
	}
	assert.Equal(r.t, rawStrings(want.kept), rawStrings(items), "replay %s: the table and the handler keep different items", c.op.ID)
}

func rawStrings(items []json.RawMessage) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, string(item))
	}
	return out
}

func params(kv ...string) map[string]string {
	m := make(map[string]string, len(kv)/2) //nolint:mnd // pairs
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}
