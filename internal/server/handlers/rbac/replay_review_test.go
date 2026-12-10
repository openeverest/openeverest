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

	"github.com/stretchr/testify/assert"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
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
// preset copy the review answers conditional. Calls that fail other than
// by a denial, lists, and items a review does not answer yet (scope
// questions) are not compared.
//
// The reviewer has no handler to fetch through, only the presets the
// test's next answers, so every comparison also shows the review read
// nothing else. A copy of a preset is asked about with the preset the
// request names, and, for a data source from a backup, with the instance
// the backup was taken from as sourceInstance, as a client names it from
// the backup it renders.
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
	if bound["clusterInstancePreset"] != "" && bound["sourceBackup"] != "" && bound["sourceInstance"] == "" {
		if backup, err := next.GetBackup(c.ctx, c.cluster, bound["namespace"], bound["sourceBackup"]); err == nil && backup.Spec.Origin.InstanceRef != nil {
			bound["sourceInstance"] = backup.Spec.Origin.InstanceRef.Name
		}
	}
	rev := &reviewer{authorizer: r.h.authorizer, user: user, presets: presetsByName{next: next, params: bound}}
	got := rev.review(c.ctx, api.SelfAccessReviewItem{Id: c.op.ID, Operation: c.op.ID, Params: &bound})
	answer := got.answer
	if *answer.Decision == api.SelfAccessReviewAnswerDecisionError {
		if answer.Error.Reason != reviewNotImplemented {
			r.t.Errorf("review %s %v: %s: %s", c.op.ID, bound, answer.Error.Reason, answer.Error.Message)
		}
		return
	}

	reviewDenied := *answer.Decision == api.SelfAccessReviewAnswerDecisionDenied
	_, handlerCausesOf := Denial(err)
	hidden := slices.ContainsFunc(handlerCausesOf, func(c handlers.Cause) bool {
		return c.Reason == handlers.ReasonNotFoundOrDenied && c.Field == ""
	})
	// A denied answer lists no conditions, but the 403 names those the
	// body triggers too.
	reported := append(handlerCauses(answer.Reasons), got.unmet...)

	if reviewDenied {
		assert.True(r.t, handlerDenied, "review %s %v: the review denies %v; the handler allows", c.op.ID, bound, handlerCauses(answer.Reasons))
	}
	if hidden {
		assert.True(r.t, reviewDenied, "review %s %v: the handler hides the object; the review answers %s", c.op.ID, bound, *answer.Decision)
	}
	if reviewDenied && handlerDenied && !hidden {
		for _, reason := range handlerCauses(answer.Reasons) {
			assert.True(
				r.t, slices.ContainsFunc(handlerCausesOf, sameGrant(reason)),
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

// presetsByName lists the preset a review item names, as the test's next
// answers when it is got by name.
type presetsByName struct {
	next   handlers.Handler
	params map[string]string
}

func (p presetsByName) ListInstancePresets(ctx context.Context, cluster, namespace, _ string) (*corev1alpha1.InstancePresetList, error) {
	name := p.params["instancePreset"]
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
	preset, err := p.next.GetClusterInstancePreset(ctx, cluster, name)
	if err != nil {
		return nil, err
	}
	item := *preset.DeepCopy()
	item.SetName(name)
	return &corev1alpha1.ClusterInstancePresetList{Items: []corev1alpha1.ClusterInstancePreset{item}}, nil
}
