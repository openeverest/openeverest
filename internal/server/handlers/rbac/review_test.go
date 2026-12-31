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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// reviewPolicy is the policy the review tests ask about: alice may work
// with the db1 instance of prod/dev, create any instance there, read the
// standard preset there, and create instances in prod/presets only from
// the small preset.
//
//nolint:gochecknoglobals // a constant policy
var reviewPolicy = newPolicy(
	"p, role:dev, instances, read, prod/dev/*",
	"p, role:dev, instances, create, prod/dev/*",
	"p, role:dev, instances, update, prod/dev/db1",
	"p, role:dev, instances, read-connection, prod/dev/db1",
	"p, role:dev, instances, read-events, prod/dev/db1",
	"p, role:dev, namespaces, read-events, prod/dev",
	"p, role:dev, backups, read, prod/dev/db1",
	"p, role:dev, backups, create, prod/dev/db1",
	"p, role:dev, backups, delete, prod/dev/db1",
	"p, role:dev, restores, create, prod/dev/db1",
	"p, role:dev, restores, create, prod/dev/db3",
	"p, role:dev, backup-storages, read, prod/dev/s3",
	"p, role:dev, backup-imports, read, prod/dev/*",
	"p, role:dev, secrets, use, prod/dev/creds",
	"p, role:dev, plugins, use, prod/audit",
	"p, role:dev, instance-presets, read, prod/dev/standard",
	"p, role:preset, instances, create-from-preset, prod/presets/*",
	"p, role:preset, instance-presets, read, prod/presets/small",
	"g, alice, role:dev",
	"g, alice, role:preset",
)

// wantAnswer is an answer, its causes as the handler writes them.
type wantAnswer struct {
	decision   api.SelfAccessReviewAnswerDecision
	scope      api.SelfAccessReviewAnswerScope
	reasons    []handlers.Cause
	conditions []handlers.Cause
	// conditionScopes are the scopes of conditions, in order, when one has
	// a scope.
	conditionScopes []api.SelfAccessReviewConditionScope
	// errReason and errField are the error's.
	errReason, errField string
}

func allowed() wantAnswer {
	return wantAnswer{decision: api.SelfAccessReviewAnswerDecisionAllowed}
}

func denied(reasons ...handlers.Cause) wantAnswer {
	return wantAnswer{decision: api.SelfAccessReviewAnswerDecisionDenied, reasons: reasons}
}

func conditional(conditions ...handlers.Cause) wantAnswer {
	return wantAnswer{decision: api.SelfAccessReviewAnswerDecisionConditional, conditions: conditions}
}

func scoped(scope api.SelfAccessReviewAnswerScope) wantAnswer {
	return wantAnswer{scope: scope}
}

func itemError(reason, field string) wantAnswer {
	return wantAnswer{decision: api.SelfAccessReviewAnswerDecisionError, errReason: reason, errField: field}
}

// missing is the cause of a grant lacking on resource:action:object, at
// field if it is set.
func missing(field, resource, action, object string) handlers.Cause {
	required := handlers.NewRequirement(resource, action, object)
	return handlers.Cause{Reason: handlers.ReasonMissingPermission, Message: "missing " + required.String(), Field: field, Required: []handlers.Requirement{required}}
}

// refDenied is the cause of a reference at field to an object the caller
// may not use.
func refDenied(field, resource, action, object string) handlers.Cause {
	c := missing(field, resource, action, object)
	c.Reason = handlers.ReasonReferenceNotPermitted
	return c
}

// gotAnswer returns answer as a wantAnswer.
func gotAnswer(t *testing.T, answer api.SelfAccessReviewAnswer) wantAnswer {
	t.Helper()
	if answer.Scope != nil {
		require.Nil(t, answer.Decision, "an answer has exactly one verdict")
		assert.Nil(t, answer.Reasons)
		if *answer.Scope == api.SelfAccessReviewAnswerScopeNone {
			assert.Nil(t, answer.Conditions, "a none scope lists no conditions")
		}
		return wantAnswer{
			scope:           *answer.Scope,
			conditions:      handlerCauses(causesOfConditions(answer.Conditions)),
			conditionScopes: conditionScopesOf(answer.Conditions),
		}
	}
	require.NotNil(t, answer.Decision, "an answer has a scope or a decision")
	got := wantAnswer{decision: *answer.Decision, reasons: handlerCauses(answer.Reasons), conditions: handlerCauses(causesOfConditions(answer.Conditions))}
	got.conditionScopes = conditionScopesOf(answer.Conditions)
	if answer.Error != nil {
		got.errReason = answer.Error.Reason
		if answer.Error.Field != nil {
			got.errField = *answer.Error.Field
		}
	}
	return got
}

// withScopes returns w with its conditions' scopes, "" for one with none.
func (w wantAnswer) withScopes(scopes ...api.SelfAccessReviewConditionScope) wantAnswer {
	w.conditionScopes = scopes
	return w
}

// conditionScopesOf returns the scopes of conditions, or nil when none has
// one.
func conditionScopesOf(conditions *[]api.SelfAccessReviewCondition) []api.SelfAccessReviewConditionScope {
	if conditions == nil || !slices.ContainsFunc(*conditions, func(c api.SelfAccessReviewCondition) bool { return c.Scope != nil }) {
		return nil
	}
	out := make([]api.SelfAccessReviewConditionScope, 0, len(*conditions))
	for _, c := range *conditions {
		out = append(out, deref(c.Scope))
	}
	return out
}

// causesOfConditions returns the causes of conditions.
func causesOfConditions(conditions *[]api.SelfAccessReviewCondition) *[]api.APIErrorCause {
	if conditions == nil {
		return nil
	}
	out := make([]api.APIErrorCause, 0, len(*conditions))
	for _, c := range *conditions {
		out = append(out, api.APIErrorCause{Reason: c.Reason, Message: c.Message, Field: c.Field, Required: c.Required})
	}
	return &out
}

// handlerCauses returns causes as the handler builds them.
func handlerCauses(causes *[]api.APIErrorCause) []handlers.Cause {
	if causes == nil {
		return nil
	}
	out := make([]handlers.Cause, 0, len(*causes))
	for _, c := range *causes {
		cause := handlers.Cause{Reason: deref(c.Reason), Message: deref(c.Message), Field: deref(c.Field)}
		if c.Required != nil {
			for _, r := range *c.Required {
				cause.Required = append(cause.Required, handlers.Requirement{
					Resource:  r.Resource,
					Action:    r.Action,
					Cluster:   r.Cluster,
					Namespace: deref(r.Namespace),
					Name:      deref(r.Name),
				})
			}
		}
		out = append(out, cause)
	}
	return out
}

// paramsRef returns the params kv, as an item holds them.
func paramsRef(kv ...string) *map[string]string {
	m := params(kv...)
	return &m
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func newReviewer(t *testing.T, policy string, user rbac.User) *reviewer {
	t.Helper()
	authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	return &reviewer{authorizer: authorizer, user: user}
}

// TestReview checks the answers to bound items, to items that are
// answered in place with an error, and that items leaving a keyed param
// out get a scope (review_scope_test.go checks scopes).
func TestReview(t *testing.T) {
	t.Parallel()

	const (
		presetField         = "metadata.annotations[openeverest.io/instance-preset]"
		clusterPresetField  = "metadata.annotations[openeverest.io/cluster-instance-preset]"
		storagesField       = "spec.backup.storages"
		volumeSnapshotField = "spec.backup.volumeSnapshot"
		dataSourceField     = "spec.dataSource"
	)
	tests := []struct {
		name      string
		operation string
		params    map[string]string
		expand    string
		want      wantAnswer
	}{
		// Items that can't be answered.
		{
			name:      "an unknown operation",
			operation: "deleteBackups",
			params:    params("cluster", "prod"),
			want:      itemError(reviewNotImplemented, "operation"),
		},
		{
			name:      "a route is no operation",
			operation: "pluginProxy",
			params:    params("cluster", "prod", "name", "audit"),
			want:      itemError(reviewNotImplemented, "operation"),
		},
		{
			name:      "a param the operation does not take",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1", "provider", "psmdb"),
			want:      itemError(reviewNotImplemented, "params.provider"),
		},
		{
			name:      "expand",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1"),
			expand:    "namespace",
			want:      itemError(reviewNotImplemented, "expand"),
		},
		{
			name:      "an unbound param asks about a scope",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev"),
			want:      scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:      "an empty param is unbound",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", ""),
			want:      scoped(api.SelfAccessReviewAnswerScopeAll),
		},

		// Operations open to every authenticated caller.
		{
			name:      "an operation that needs no grant",
			operation: "getSettings",
			want:      allowed(),
		},

		// The operation's own grant.
		{
			name:      "a path gate allowed",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "a path gate denied",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "staging", "instance", "db1"),
			want:      denied(missing("", "instances", "read", "prod/staging/db1")),
		},
		{
			name:      "a list row is the list response's to show",
			operation: "listInstances",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db2"),
			want:      itemError(reviewInvalidRequest, "params.name"),
		},
		{
			name:      "a list without an item asks about a scope",
			operation: "listInstances",
			params:    params("cluster", "prod", "namespace", "dev"),
			want:      scoped(api.SelfAccessReviewAnswerScopeAll),
		},

		// Owners, taken as given.
		{
			name:      "an owner allowed",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "an owner denied names the grant on it",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "instance", "db2"),
			want:      denied(missing("", "backups", "delete", "prod/dev/db2")),
		},
		{
			name:      "an External backup has no owner, so it asks about a scope",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "storage", "s3"),
			want:      scoped(api.SelfAccessReviewAnswerScopeSome),
		},
		{
			name:      "an owner a requirement is keyed on",
			operation: "getBackupImport",
			params:    params("cluster", "prod", "namespace", "dev", "name", "import-1", "storage", "s3"),
			want:      allowed(),
		},
		{
			name:      "an owner a requirement is keyed on, denied",
			operation: "getBackupImport",
			params:    params("cluster", "prod", "namespace", "dev", "name", "import-1", "storage", "gcs"),
			want:      denied(missing("", "backup-storages", "read", "prod/dev/gcs")),
		},
		{
			name:      "an unbound owner a requirement is keyed on asks about a scope",
			operation: "getBackupImport",
			params:    params("cluster", "prod", "namespace", "dev", "name", "import-1"),
			want:      scoped(api.SelfAccessReviewAnswerScopeSome),
		},
		{
			name:      "a body reference left out is offered by a picker",
			operation: "createBackup",
			params:    params("cluster", "prod", "namespace", "dev", "name", "b1", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "a body reference named is checked",
			operation: "createBackup",
			params:    params("cluster", "prod", "namespace", "dev", "name", "b1", "instance", "db1", "storage", "gcs"),
			want:      denied(refDenied("spec.storageRef.name", "backup-storages", "read", "prod/dev/gcs")),
		},

		// Sources.
		{
			name:      "a restore from the target's own backups",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "name", "r1", "instance", "db1", "sourceInstance", "db1", "sourceBackup", "nightly"),
			want:      allowed(),
		},
		{
			name:      "a restore from a source whose connection the caller may read",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db3", "sourceInstance", "db1"),
			want:      allowed(),
		},
		{
			name:      "a restore from a source the caller may not read",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1", "sourceInstance", "db2", "sourceBackup", "nightly"),
			want: denied(
				refDenied(dataSourceField, "backups", "read", "prod/dev/db2"),
				refDenied(dataSourceField, "instances", "read-connection", "prod/dev/db2"),
			),
		},
		{
			name:      "a restore of a target the caller may not restore stops there",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db2", "sourceInstance", "db2"),
			want:      denied(missing("", "restores", "create", "prod/dev/db2")),
		},
		{
			name:      "a restore without a target asks about a scope",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "sourceInstance", "db1"),
			want:      scoped(api.SelfAccessReviewAnswerScopeSome),
		},
		{
			name:      "a restore from a backup that names no source instance is not answered",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1", "sourceBackup", "nightly"),
			want:      itemError(reviewNotImplemented, "params.sourceInstance"),
		},
		{
			name:      "a scope seeding from a backup that names no source instance is not answered",
			operation: "createRestore",
			params:    params("cluster", "prod", "namespace", "dev", "sourceBackup", "nightly"),
			want:      itemError(reviewNotImplemented, "params.sourceInstance"),
		},
		{
			name:      "a clone from a backup that names no source instance is not answered",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db5", "sourceBackup", "nightly"),
			want:      itemError(reviewNotImplemented, "params.sourceInstance"),
		},
		{
			name:      "a clone needs the data source it implies",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db5", "sourceInstance", "db1"),
			want: denied(
				missing(dataSourceField, "restores", "create", "prod/dev/db5"),
			),
		},
		{
			name:      "a clone from a source the caller may not read",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db3", "sourceInstance", "db2"),
			want: denied(
				refDenied(dataSourceField, "backups", "read", "prod/dev/db2"),
				refDenied(dataSourceField, "instances", "read-connection", "prod/dev/db2"),
			),
		},

		// Conditions.
		{
			name:      "a create with every condition met",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db1"),
			want:      allowed(),
		},
		{
			name:      "a create with unmet conditions",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db5"),
			want: conditional(
				missing(storagesField, "backups", "create", "prod/dev/db5"),
				missing(volumeSnapshotField, "backups", "create", "prod/dev/db5"),
				missing(dataSourceField, "restores", "create", "prod/dev/db5"),
			),
		},
		{
			name:      "a clone lists only the condition its source does not imply",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db3", "sourceInstance", "db1", "sourceBackup", "nightly"),
			want: conditional(
				missing(storagesField, "backups", "create", "prod/dev/db3"),
				missing(volumeSnapshotField, "backups", "create", "prod/dev/db3"),
			),
		},
		{
			name:      "an update with every condition met",
			operation: "updateInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "an update denied lists no condition",
			operation: "patchInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db2"),
			want:      denied(missing("", "instances", "update", "prod/dev/db2")),
		},

		// Presets.
		{
			name:      "a create of a copy of a preset the caller may not read is denied",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db1", "instancePreset", "large"),
			want:      denied(refDenied(presetField, "instance-presets", "read", "prod/dev/large")),
		},
		{
			name:      "a create the own checks deny falls back to a readable preset",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db2", "instancePreset", "standard", "sourceInstance", "db1"),
			want: conditional(
				missing(dataSourceField, "restores", "create", "prod/dev/db2"),
				missing(storagesField, "backups", "create", "prod/dev/db2"),
				missing(volumeSnapshotField, "backups", "create", "prod/dev/db2"),
			),
		},
		{
			name:      "a create the own checks deny names their denial and the unreadable preset",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db2", "instancePreset", "large", "sourceInstance", "db1"),
			want: denied(
				missing(dataSourceField, "restores", "create", "prod/dev/db2"),
				refDenied(presetField, "instance-presets", "read", "prod/dev/large"),
			),
		},
		{
			name:      "a create without create-from-preset",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "staging", "name", "x", "instancePreset", "small"),
			want:      denied(missing("", "instances", "create-from-preset", "prod/staging/x")),
		},
		{
			name:      "a create without a preset needs create",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x"),
			want:      denied(missing("", "instances", "create", "prod/presets/x")),
		},
		{
			name:      "a preset the caller may not read",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "large"),
			want:      denied(refDenied(presetField, "instance-presets", "read", "prod/presets/large")),
		},
		{
			name:      "a cluster preset the caller may not read",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "big"),
			want:      denied(refDenied(clusterPresetField, "cluster-instance-presets", "read", "prod/big")),
		},
		{
			name:      "a copy of a readable preset",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "small"),
			want:      conditional(missing("", "instances", "create", "prod/presets/x")),
		},

		// Pseudo-operations.
		{
			name:      "useSecret allowed",
			operation: "useSecret",
			params:    params("cluster", "prod", "namespace", "dev", "name", "creds"),
			want:      allowed(),
		},
		{
			name:      "useSecret denied",
			operation: "useSecret",
			params:    params("cluster", "prod", "namespace", "dev", "name", "admin"),
			want:      denied(missing("", "secrets", "use", "prod/dev/admin")),
		},
		{
			name:      "usePlugin",
			operation: "usePlugin",
			params:    params("cluster", "prod", "name", "audit"),
			want:      allowed(),
		},
		{
			name:      "readEvents of a namespaced object",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "instances", "namespace", "dev", "name", "db1"),
			want:      allowed(),
		},
		{
			name:      "readEvents of a backup is keyed on its instance",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "backups", "namespace", "dev", "name", "db1"),
			want:      denied(missing("", "backups", "read-events", "prod/dev/db1")),
		},
		{
			name:      "readEvents of a cluster-scoped object",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "namespaces", "name", "dev"),
			want:      allowed(),
		},
		{
			name:      "readEvents of a cluster-scoped object in a namespace",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "namespaces", "namespace", "dev", "name", "dev"),
			want:      itemError(reviewInvalidRequest, "params.namespace"),
		},
		{
			name:      "readEvents of a resource without events",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "secrets", "namespace", "dev", "name", "creds"),
			want:      itemError(reviewNotImplemented, "params.resource"),
		},
		{
			name:      "readEvents without a resource",
			operation: "readEvents",
			params:    params("cluster", "prod", "namespace", "dev", "name", "db1"),
			want:      itemError(reviewInvalidRequest, "params.resource"),
		},
		{
			name:      "readEvents without a name asks about a scope",
			operation: "readEvents",
			params:    params("cluster", "prod", "resource", "instances", "namespace", "dev"),
			want:      scoped(api.SelfAccessReviewAnswerScopeSome),
		},
	}
	r := newReviewer(t, reviewPolicy, rbac.User{Subject: "alice"})
	r.presets = newFakePresets()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			item := api.SelfAccessReviewItem{Id: "item", Operation: tt.operation}
			if tt.params != nil {
				item.Params = &tt.params
			}
			if tt.expand != "" {
				item.Expand = new(tt.expand)
			}
			got := r.review(t.Context(), item)
			assert.Equal(t, "item", got.answer.Id)
			assert.Equal(t, tt.want, gotAnswer(t, got.answer))
		})
	}
}

// TestReview_DelegatedToken checks that a plugin acting for the user is
// told what it did not declare, whatever the user may do.
func TestReview_DelegatedToken(t *testing.T) {
	t.Parallel()

	r := newReviewer(t, reviewPolicy, rbac.User{
		Subject:          "alice",
		Kind:             rbac.PrincipalDelegated,
		Actor:            "plugin:main/audit",
		ActorPermissions: []plugintoken.Permission{{Resource: rbac.ResourceInstances, Verb: rbac.ActionRead}},
	})
	tests := []struct {
		name      string
		operation string
		params    map[string]string
		want      wantAnswer
	}{
		{
			name:      "declared and granted",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "granted but not declared",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "instance", "db1"),
			want: denied(handlers.Cause{
				Reason:   handlers.ReasonPluginTokenDenied,
				Message:  "plugin:main/audit does not declare backups:delete for the tokens it calls with",
				Required: []handlers.Requirement{handlers.NewRequirement("backups", "delete", "prod/dev/db1")},
			}),
		},
		{
			// No grant lifts it, so the answer names none.
			name:      "refused to delegated tokens whatever the user holds",
			operation: "getWhoAmI",
			want: denied(handlers.Cause{
				Reason:  handlers.ReasonPluginTokenDenied,
				Message: "a plugin acting for the user may not call getWhoAmI",
			}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: tt.operation, Params: &tt.params})
			assert.Equal(t, tt.want, gotAnswer(t, got.answer))
		})
	}
}

// TestReview_CreatePlugin checks createPlugin, which Plugin Hub asks with
// only the cluster bound and installs only on an all scope: a grant on
// every plugin of the cluster.
func TestReview_CreatePlugin(t *testing.T) {
	t.Parallel()

	policy := newPolicy(
		"p, role:admin, *, *, *",
		"p, role:installer, plugins, create, prod/*",
		"p, role:narrow, plugins, create, prod/foo",
		"p, role:plugin-user, plugins, use, prod/*",
		"p, role:staging, plugins, create, staging/*",
		"g, admin, role:admin",
		"g, installer, role:installer",
		"g, narrow, role:narrow",
		"g, plugin-user, role:plugin-user",
		"g, staging, role:staging",
	)
	hub := func(subject string, declared ...plugintoken.Permission) rbac.User {
		return rbac.User{Subject: subject, Kind: rbac.PrincipalDelegated, Actor: "plugin:main/plugin-hub", ActorPermissions: declared}
	}
	declaresCreate := plugintoken.Permission{Resource: rbac.ResourcePlugins, Verb: rbac.ActionCreate}
	declaresUse := plugintoken.Permission{Resource: rbac.ResourcePlugins, Verb: rbac.ActionUse}
	notDeclared := denied(handlers.Cause{
		Reason:   handlers.ReasonPluginTokenDenied,
		Message:  "plugin:main/plugin-hub does not declare plugins:create for the tokens it calls with",
		Required: []handlers.Requirement{handlers.NewRequirement("plugins", "create", "prod/foo")},
	})
	tests := []struct {
		name     string
		user     rbac.User
		disabled bool
		params   map[string]string
		want     wantAnswer
	}{
		{
			name:   "admin, the cluster",
			user:   rbac.User{Subject: "admin"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:   "a grant on every plugin of the cluster",
			user:   rbac.User{Subject: "installer"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:   "a grant on one plugin, the cluster",
			user:   rbac.User{Subject: "narrow"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeSome),
		},
		{
			name:   "a grant on one plugin, that plugin",
			user:   rbac.User{Subject: "narrow"},
			params: params("cluster", "prod", "name", "foo"),
			want:   allowed(),
		},
		{
			name:   "a grant on one plugin, another plugin",
			user:   rbac.User{Subject: "narrow"},
			params: params("cluster", "prod", "name", "bar"),
			want:   denied(missing("", "plugins", "create", "prod/bar")),
		},
		{
			name:   "a grant in another cluster",
			user:   rbac.User{Subject: "staging"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:   "use is not create",
			user:   rbac.User{Subject: "plugin-user"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:   "no grant, the cluster",
			user:   rbac.User{Subject: "nobody"},
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:   "no grant, a plugin",
			user:   rbac.User{Subject: "nobody"},
			params: params("cluster", "prod", "name", "foo"),
			want:   denied(missing("", "plugins", "create", "prod/foo")),
		},
		{
			name:   "a token declaring create, for an admin",
			user:   hub("admin", declaresCreate),
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:   "a token declaring create, for a user with no grant",
			user:   hub("nobody", declaresCreate),
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:   "a token not declaring create, for an admin",
			user:   hub("admin", declaresUse),
			params: params("cluster", "prod"),
			want:   scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:   "a token not declaring create, for an admin, a plugin",
			user:   hub("admin", declaresUse),
			params: params("cluster", "prod", "name", "foo"),
			want:   notDeclared,
		},

		// With RBAC disabled every user may do everything, but a token
		// may still do only what its plugin declared.
		{
			name:     "RBAC disabled, no grant, the cluster",
			user:     rbac.User{Subject: "nobody"},
			disabled: true,
			params:   params("cluster", "prod"),
			want:     scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:     "RBAC disabled, no grant, a plugin",
			user:     rbac.User{Subject: "nobody"},
			disabled: true,
			params:   params("cluster", "prod", "name", "foo"),
			want:     allowed(),
		},
		{
			name:     "RBAC disabled, a token declaring create",
			user:     hub("nobody", declaresCreate),
			disabled: true,
			params:   params("cluster", "prod"),
			want:     scoped(api.SelfAccessReviewAnswerScopeAll),
		},
		{
			name:     "RBAC disabled, a token not declaring create",
			user:     hub("nobody", declaresUse),
			disabled: true,
			params:   params("cluster", "prod"),
			want:     scoped(api.SelfAccessReviewAnswerScopeNone),
		},
		{
			name:     "RBAC disabled, a token not declaring create, a plugin",
			user:     hub("nobody", declaresUse),
			disabled: true,
			params:   params("cluster", "prod", "name", "foo"),
			want:     notDeclared,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cm := newConfigMapPolicy(policy)
			if tt.disabled {
				cm.Data["enabled"] = "false"
			}
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(
				fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(cm).Build(),
			)
			authorizer, err := rbac.NewAuthorizer(t.Context(), k, zap.NewNop().Sugar())
			require.NoError(t, err)
			r := &reviewer{authorizer: authorizer, user: tt.user}

			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: "createPlugin", Params: &tt.params})
			assert.Equal(t, tt.want, gotAnswer(t, got.answer))
		})
	}
}

// failingAuthorizer fails every decision.
type failingAuthorizer struct {
	rbac.Authorizer
}

func (failingAuthorizer) Decide(context.Context, rbac.User, rbac.Request) (rbac.Decision, error) {
	return rbac.Decision{}, errors.New("the policy engine is down")
}

// TestReview_PolicyFailure checks that an item the policy can't be
// evaluated for is answered with an error a client may retry.
func TestReview_PolicyFailure(t *testing.T) {
	t.Parallel()

	r := newReviewer(t, reviewPolicy, rbac.User{Subject: "alice"})
	r.authorizer = failingAuthorizer{Authorizer: r.authorizer}
	got := r.review(t.Context(), api.SelfAccessReviewItem{
		Id:        "item",
		Operation: "getInstance",
		Params:    paramsRef("cluster", "prod", "namespace", "dev", "instance", "db1"),
	})
	assert.Equal(t, itemError(reviewInternalError, ""), gotAnswer(t, got.answer))
	assert.Contains(t, got.answer.Error.Message, "the policy engine is down")
}

// cancellingAuthorizer cancels the request after its first decision, as a
// client going away mid-review does.
type cancellingAuthorizer struct {
	rbac.Authorizer

	cancel    context.CancelFunc
	decisions int
}

func (a *cancellingAuthorizer) Decide(ctx context.Context, user rbac.User, req rbac.Request) (rbac.Decision, error) {
	a.decisions++
	defer a.cancel()
	return a.Authorizer.Decide(ctx, user, req)
}

// TestReview_Cancelled checks that a review whose request is cancelled
// stops at the next item, so its in-flight slot is given back without
// waiting for the rest of the items.
func TestReview_Cancelled(t *testing.T) {
	t.Parallel()

	cancelling := func(t *testing.T, policy string) (context.Context, *reviewer, *cancellingAuthorizer, *fakePresets) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		r := newReviewer(t, policy, rbac.User{Subject: "alice"})
		authorizer := &cancellingAuthorizer{Authorizer: r.authorizer, cancel: cancel}
		r.authorizer = authorizer
		presets := newFakePresets()
		r.presets = presets
		return ctx, r, authorizer, presets
	}

	t.Run("items", func(t *testing.T) {
		t.Parallel()

		ctx, r, authorizer, _ := cancelling(t, reviewPolicy)
		item := func(id string) api.SelfAccessReviewItem {
			return api.SelfAccessReviewItem{Id: id, Operation: "getInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "instance", id)}
		}
		results := r.reviewAll(ctx, []api.SelfAccessReviewItem{item("db1"), item("db2"), item("db3")})

		require.Len(t, results, 3)
		assert.Equal(t, allowed(), gotAnswer(t, results[0].answer), "the item decided before the cancellation")
		assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[1].answer))
		assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[2].answer))
		assert.Equal(t, 1, authorizer.decisions, "no item is decided once the request is cancelled")
	})

	t.Run("preset copies", func(t *testing.T) {
		t.Parallel()

		ctx, r, _, presets := cancelling(t, presetReviewPolicy)
		copyOf := func(id, name, presetParam, preset string) api.SelfAccessReviewItem {
			return api.SelfAccessReviewItem{
				Id:        id,
				Operation: "createInstance",
				Params:    paramsRef("cluster", "prod", "namespace", "presets", "name", name, presetParam, preset),
			}
		}
		results := r.reviewAll(ctx, []api.SelfAccessReviewItem{
			copyOf("copy", "db1", "instancePreset", "small"),
			copyOf("cluster-copy", "db2", "clusterInstancePreset", "standard"),
		})

		require.Len(t, results, 2)
		assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[0].answer))
		assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[1].answer))
		assert.Empty(t, presets.listed, "no preset is read once the request is cancelled")
		assert.Zero(t, presets.clusterLists.Load(), "no cluster preset is read once the request is cancelled")
	})
}

// TestReviewKnowsEveryHook checks that reviews classify every hook the
// requirements table names, so a hook the table gains is a decision for
// reviews too.
func TestReviewKnowsEveryHook(t *testing.T) {
	t.Parallel()

	for _, name := range rbac.AuthzHooks {
		assert.Contains(t, reviewHooks, name, "the table names hook %s, which reviews do not classify", name)
	}
	for name, kind := range reviewHooks {
		assert.Contains(t, rbac.AuthzHooks, name, "reviews classify hook %s, which the table does not name", name)
		if kind == hookObjectResolver {
			assert.Contains(t, objectResolvers, name, "reviews have no object resolver %s", name)
		}
	}
	for _, op := range append(append([]rbac.Operation{}, rbac.Operations...), rbac.PseudoOperations...) {
		for _, cond := range op.Conditional {
			assert.Equal(t, hookConditionPredicate, reviewHooks[cond.When], "operation %s's condition %s is no predicate", op.ID, cond.When)
		}
	}
}

// TestReviewAnswersEveryOperation checks that every operation and
// pseudo-operation of the table, asked with every param it takes bound,
// gets a decision, never an error of the table itself. A list asked about
// one row is refused: the list response decides which rows are visible.
func TestReviewAnswersEveryOperation(t *testing.T) {
	t.Parallel()

	r := newReviewer(t, newPolicy("p, role:admin, *, *, *", "g, alice, role:admin"), rbac.User{Subject: "alice"})
	for _, op := range append(append([]rbac.Operation{}, rbac.Operations...), rbac.PseudoOperations...) {
		t.Run(op.ID, func(t *testing.T) {
			t.Parallel()

			bound := make(map[string]string)
			for _, p := range op.Params {
				bound[p.Name] = "x"
			}
			if op.List != nil {
				for _, p := range op.List.Params {
					bound[p.Name] = "x"
				}
			}
			delete(bound, "instancePreset")
			delete(bound, "clusterInstancePreset")
			if op.ObjectResolver == "eventObject" {
				bound["resource"] = rbac.ResourceInstances
			}
			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: op.ID, Operation: op.ID, Params: &bound})
			require.NotNil(t, got.answer.Decision)
			if op.List != nil && slices.ContainsFunc(op.List.Params, func(p rbac.Param) bool { _, own := op.Param(p.Name); return !own }) {
				assert.Equal(t, api.SelfAccessReviewAnswerDecisionError, *got.answer.Decision)
				require.NotNil(t, got.answer.Error)
				assert.Equal(t, reviewInvalidRequest, got.answer.Error.Reason, got.answer.Error.Message)
				return
			}
			assert.Equal(t, api.SelfAccessReviewAnswerDecisionAllowed, *got.answer.Decision, "%+v", got.answer.Error)
		})
	}
}

// TestRBAC_CreateSelfAccessReview checks the handler answers every item in
// order once the rest of the chain accepts the request, and nothing when
// it refuses it.
func TestRBAC_CreateSelfAccessReview(t *testing.T) {
	t.Parallel()

	review := &api.SelfAccessReviewRequest{Items: []api.SelfAccessReviewItem{
		{Id: "b", Operation: "getInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "instance", "db1")},
		{Id: "a", Operation: "getInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "instance", "db1", "nope", "x")},
		{Id: "c", Operation: "deleteInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "instance", "db1")},
	}}

	t.Run("answers every item", func(t *testing.T) {
		t.Parallel()

		next := &handlers.MockHandler{}
		next.On("CreateSelfAccessReview", mock.Anything, review).Return(&api.SelfAccessReview{Items: []api.SelfAccessReviewAnswer{}}, nil).Once()
		h, ctx := newDenialHandler(t, reviewPolicy, next, rbac.User{Subject: "alice"})

		got, err := h.CreateSelfAccessReview(ctx, review)
		require.NoError(t, err)
		require.Len(t, got.Items, 3)
		ids := make([]string, 0, len(got.Items))
		for _, answer := range got.Items {
			ids = append(ids, answer.Id)
		}
		assert.Equal(t, []string{"b", "a", "c"}, ids)
		assert.Equal(t, allowed(), gotAnswer(t, got.Items[0]))
		assert.Equal(t, itemError(reviewNotImplemented, "params.nope"), gotAnswer(t, got.Items[1]))
		assert.Equal(t, denied(missing("", "instances", "delete", "prod/dev/db1")), gotAnswer(t, got.Items[2]))
		assert.Nil(t, got.Revision, "no revision is computed yet")
		next.AssertExpectations(t)
	})

	t.Run("a cancelled request is not answered", func(t *testing.T) {
		t.Parallel()

		next := &handlers.MockHandler{}
		next.On("CreateSelfAccessReview", mock.Anything, review).Return(&api.SelfAccessReview{Items: []api.SelfAccessReviewAnswer{}}, nil).Once()
		h, ctx := newDenialHandler(t, reviewPolicy, next, rbac.User{Subject: "alice"})
		ctx, cancel := context.WithCancel(ctx)
		cancel()

		got, err := h.CreateSelfAccessReview(ctx, review)
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, got)
	})

	t.Run("a refused request is not answered", func(t *testing.T) {
		t.Parallel()

		refused := fmt.Errorf("refused: %w", errors.New("too many items"))
		next := &handlers.MockHandler{}
		next.On("CreateSelfAccessReview", mock.Anything, review).Return(nil, refused).Once()
		h, ctx := newDenialHandler(t, reviewPolicy, next, rbac.User{Subject: "alice"})

		got, err := h.CreateSelfAccessReview(ctx, review)
		require.ErrorIs(t, err, refused)
		assert.Nil(t, got)
	})
}

// TestOneVerdict checks that an answer leaves the handler with exactly one
// of a decision and a scope.
func TestOneVerdict(t *testing.T) {
	t.Parallel()

	allowedDecision := decision(api.SelfAccessReviewAnswerDecisionAllowed)
	scopeAll := api.SelfAccessReviewAnswerScopeAll
	all := &scopeAll
	tests := []struct {
		name   string
		answer api.SelfAccessReviewAnswer
		want   api.SelfAccessReviewAnswer
	}{
		{
			name:   "a decision",
			answer: api.SelfAccessReviewAnswer{Id: "a", Decision: allowedDecision},
			want:   api.SelfAccessReviewAnswer{Id: "a", Decision: allowedDecision},
		},
		{
			name:   "a scope",
			answer: api.SelfAccessReviewAnswer{Id: "a", Scope: all},
			want:   api.SelfAccessReviewAnswer{Id: "a", Scope: all},
		},
		{
			name:   "both",
			answer: api.SelfAccessReviewAnswer{Id: "a", Decision: allowedDecision, Scope: all},
			want: api.SelfAccessReviewAnswer{
				Id: "a", Decision: decision(api.SelfAccessReviewAnswerDecisionError),
				Error: &api.SelfAccessReviewError{Reason: reviewInternalError, Message: "the answer has no single verdict"},
			},
		},
		{
			name:   "neither",
			answer: api.SelfAccessReviewAnswer{Id: "a"},
			want: api.SelfAccessReviewAnswer{
				Id: "a", Decision: decision(api.SelfAccessReviewAnswerDecisionError),
				Error: &api.SelfAccessReviewError{Reason: reviewInternalError, Message: "the answer has no single verdict"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, oneVerdict(tt.answer))
		})
	}
}
