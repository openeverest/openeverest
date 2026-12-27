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
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// scopePolicy is the policy the scope tests ask about: alice may create
// and read any instance in prod/dev, delete only db1's backups there and
// every backup in prod/ops, restore into team-a-* namespaces and read the
// backups of team-b-* ones, and create instances in prod/presets only from
// the small preset.
//
//nolint:gochecknoglobals // a constant policy
var scopePolicy = newPolicy(
	"p, role:dev, instances, create, prod/dev/*",
	"p, role:dev, instances, read, prod/dev/*",
	"p, role:dev, instances, read-connection, prod/dev/db1",
	"p, role:dev, backups, read, prod/dev/*",
	"p, role:dev, backups, delete, prod/dev/db1",
	"p, role:dev, backups, delete, prod/ops/*",
	"p, role:dev, backup-storages, read, prod/dev/s3",
	"p, role:dev, backup-imports, create, prod/dev/*",
	"p, role:dev, restores, create, prod/dev/db1",
	"p, role:dev, restores, create, prod/team-a-*/*",
	"p, role:dev, backups, read, prod/team-b-*/*",
	"p, role:preset, instances, create-from-preset, prod/presets/*",
	"p, role:preset, instance-presets, read, prod/presets/small",
	"g, alice, role:dev",
	"g, alice, role:preset",
)

// scopedCondition is a condition a scope answer lists, with its scope.
type scopedCondition struct {
	cause handlers.Cause
	scope api.SelfAccessReviewConditionScope
}

// with returns w listing conds.
func (w wantAnswer) with(conds ...scopedCondition) wantAnswer {
	scopes := make([]api.SelfAccessReviewConditionScope, 0, len(conds))
	for _, c := range conds {
		w.conditions = append(w.conditions, c.cause)
		scopes = append(scopes, c.scope)
	}
	return w.withScopes(scopes...)
}

// TestReview_Scope checks the answers to items that leave a keyed param
// unbound.
func TestReview_Scope(t *testing.T) {
	t.Parallel()

	var (
		all  = scoped(api.SelfAccessReviewAnswerScopeAll)
		some = scoped(api.SelfAccessReviewAnswerScopeSome)
		none = scoped(api.SelfAccessReviewAnswerScopeNone)
	)
	const (
		schedules       = "spec.backup.storages"
		volumeSnapshots = "spec.backup.volumeSnapshot"
		dataSource      = "spec.dataSource"
	)
	// unmet is a condition of a scope answer, with its scope.
	unmet := func(scope api.SelfAccessReviewConditionScope, field, resource, action, object string) scopedCondition {
		return scopedCondition{cause: missing(field, resource, action, object), scope: scope}
	}
	const noObject, someObjects = api.SelfAccessReviewConditionScopeNone, api.SelfAccessReviewConditionScopeSome
	tests := []struct {
		name      string
		operation string
		params    map[string]string
		want      wantAnswer
	}{
		// A create's name.
		{
			name:      "the Create button: an instance of any name",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev"),
			want: all.with(
				unmet(noObject, schedules, "backups", "create", "prod/dev/*"),
				unmet(noObject, volumeSnapshots, "backups", "create", "prod/dev/*"),
				unmet(someObjects, dataSource, "restores", "create", "prod/dev/*"),
			),
		},
		{
			name:      "the Create button where nothing may be created",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "staging"),
			want:      none,
		},
		{
			name:      "a namespace left out too",
			operation: "createInstance",
			params:    params("cluster", "prod"),
			want: some.with(
				unmet(noObject, schedules, "backups", "create", "prod/*/*"),
				unmet(noObject, volumeSnapshots, "backups", "create", "prod/*/*"),
				unmet(someObjects, dataSource, "restores", "create", "prod/*/*"),
			),
		},
		{
			name:      "every param left out",
			operation: "getInstance",
			want:      some,
		},
		{
			name:      "a clone's Create button: the restore its source implies is granted for some names",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "sourceInstance", "db1"),
			want: some.with(
				unmet(noObject, schedules, "backups", "create", "prod/dev/*"),
				unmet(noObject, volumeSnapshots, "backups", "create", "prod/dev/*"),
			),
		},
		{
			name:      "a clone where nothing may be restored",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "staging", "sourceInstance", "db1"),
			want:      none,
		},

		// A namespace, and requirements that share it.
		{
			name:      "a requirement the item names rules out every namespace",
			operation: "createBackupImport",
			params:    params("cluster", "prod", "storage", "gcs"),
			want:      none,
		},
		{
			name:      "a namespace-wide grant on the object `*`",
			operation: "createBackupImport",
			params:    params("cluster", "prod", "storage", "s3"),
			want:      some,
		},
		{
			name:      "two requirements each granted somewhere, never in one namespace",
			operation: "createRestore",
			params:    params("cluster", "prod", "instance", "x", "sourceInstance", "x"),
			want:      none,
		},
		{
			name:      "two requirements granted in one namespace",
			operation: "createRestore",
			params:    params("cluster", "prod", "instance", "db1", "sourceInstance", "db1"),
			want:      some,
		},

		// A missing owner.
		{
			name:      "an owner left out asks about every backup",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly"),
			want:      some,
		},
		{
			name:      "the same backup with its owner",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "instance", "db1"),
			want:      allowed(),
		},
		{
			name:      "an owner left out where every backup may be deleted",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "ops", "backup", "nightly"),
			want:      all,
		},
		{
			name:      "an owner left out where no backup may be deleted",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "staging", "backup", "nightly"),
			want:      none,
		},
		{
			name:      "a create's owner left out",
			operation: "createBackup",
			params:    params("cluster", "prod", "namespace", "dev", "name", "b1"),
			want:      none,
		},

		// External backups: no owner, a storage.
		{
			name:      "an External backup on a readable storage, every backup readable",
			operation: "getBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "imported", "storage", "s3"),
			want:      all,
		},
		{
			name:      "an External backup on a storage the caller may not read",
			operation: "getBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "imported", "storage", "gcs"),
			want:      some,
		},
		{
			name:      "a backup with an owner needs no storage",
			operation: "getBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "nightly", "instance", "db1", "storage", "gcs"),
			want:      allowed(),
		},
		{
			name:      "an External backup on any storage",
			operation: "getBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "imported"),
			want:      some,
		},
		{
			name:      "a delete is offered on an External backup only on all",
			operation: "deleteBackup",
			params:    params("cluster", "prod", "namespace", "dev", "backup", "imported", "storage", "s3"),
			want:      some,
		},

		// Presets.
		{
			name:      "no preset: create-from-preset does not apply",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets"),
			want:      none,
		},
		{
			name:      "a readable preset may allow some copies, and the bound item lists what a copy needs",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "instancePreset", "small"),
			want:      some,
		},
		{
			name:      "a preset copy is never all: the preset's spec may need more than the scope checks",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "instancePreset", "small"),
			want:      some,
		},
		{
			name:      "a cluster preset copy is never all either",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "dev", "clusterInstancePreset", "standard"),
			want:      some,
		},
		{
			name:      "a preset the caller may not read",
			operation: "createInstance",
			params:    params("cluster", "prod", "namespace", "presets", "instancePreset", "large"),
			want:      none,
		},

		// Items that can't be answered.
		{
			name:      "a bound param naming no object",
			operation: "getInstance",
			params:    params("cluster", "prod", "namespace", "dev/x"),
			want:      itemError(reviewInvalidRequest, "params.namespace"),
		},
	}
	r := newReviewer(t, scopePolicy, rbac.User{Subject: "alice"})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: tt.operation, Params: &tt.params})
			assert.Equal(t, tt.want, gotAnswer(t, got.answer))
		})
	}
}

// TestReview_ScopeDelegatedToken checks that a plugin is answered none for
// an operation it did not declare, whatever the user may do.
func TestReview_ScopeDelegatedToken(t *testing.T) {
	t.Parallel()

	r := newReviewer(t, scopePolicy, rbac.User{
		Subject:          "alice",
		Kind:             rbac.PrincipalDelegated,
		Actor:            "plugin:main/audit",
		ActorPermissions: []plugintoken.Permission{{Resource: rbac.ResourceInstances, Verb: rbac.ActionRead}},
	})
	tests := []struct {
		operation string
		want      api.SelfAccessReviewAnswerScope
	}{
		{operation: "getInstance", want: api.SelfAccessReviewAnswerScopeAll},
		{operation: "createInstance", want: api.SelfAccessReviewAnswerScopeNone},
	}
	for _, tt := range tests {
		t.Run(tt.operation, func(t *testing.T) {
			t.Parallel()

			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: tt.operation, Params: paramsRef("cluster", "prod", "namespace", "dev")})
			assert.Equal(t, scoped(tt.want), gotAnswer(t, got.answer))
		})
	}
}

// failingScopeAuthorizer fails every scope question.
type failingScopeAuthorizer struct {
	rbac.Authorizer
}

func (failingScopeAuthorizer) ScopeOperation(context.Context, rbac.User, rbac.OperationRequest) (rbac.ScopeResult, error) {
	return "", errors.New("the policy engine is down")
}

// TestReview_ScopePolicyFailure checks that a scope the policy can't be
// evaluated for is answered with an error a client may retry.
func TestReview_ScopePolicyFailure(t *testing.T) {
	t.Parallel()

	r := newReviewer(t, scopePolicy, rbac.User{Subject: "alice"})
	r.authorizer = failingScopeAuthorizer{Authorizer: r.authorizer}
	got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "dev")})
	assert.Equal(t, itemError(reviewInternalError, ""), gotAnswer(t, got.answer))
	assert.Contains(t, got.answer.Error.Message, "the policy engine is down")
}

// TestReview_ScopeWhenRange checks when a requirement's When may hold, and
// must hold, for the objects of a scope.
func TestReview_ScopeWhenRange(t *testing.T) {
	t.Parallel()

	getBackup, ok := rbac.LookupOperation("getBackup")
	require.True(t, ok)
	createRestore, ok := rbac.LookupOperation("createRestore")
	require.True(t, ok)
	tests := []struct {
		name      string
		op        *rbac.Operation
		when      rbac.When
		params    map[string]string
		unbound   []string
		may, must bool
	}{
		{
			name: "bound: holds",
			op:   createRestore,
			when: rbac.When{Set: []string{"sourceInstance"}}, params: params("sourceInstance", "db1"),
			may: true, must: true,
		},
		{
			name: "bound: does not hold",
			op:   createRestore,
			when: rbac.When{Set: []string{"sourceInstance"}}, params: params(),
			may: false, must: false,
		},
		{
			name: "an unbound param is set",
			op:   createRestore,
			when: rbac.When{Set: []string{"instance"}}, unbound: []string{"instance"},
			may: true, must: true,
		},
		{
			name: "an unbound param is never unset",
			op:   createRestore,
			when: rbac.When{Unset: []string{"instance"}}, unbound: []string{"instance"},
			may: false, must: false,
		},
		{
			name: "an unbound owner may be absent",
			op:   getBackup,
			when: rbac.When{Unset: []string{"instance"}}, unbound: []string{"instance"},
			may: true, must: false,
		},
		{
			name: "an unbound owner may be set",
			op:   getBackup,
			when: rbac.When{Set: []string{"instance"}}, unbound: []string{"instance"},
			may: true, must: false,
		},
		{
			name: "an unbound param differs from a bound one for some values",
			op:   createRestore,
			when: rbac.When{Differ: []string{"sourceInstance", "instance"}}, params: params("sourceInstance", "db1"), unbound: []string{"instance"},
			may: true, must: false,
		},
		{
			name: "two unbound params differ for some values",
			op:   createRestore,
			when: rbac.When{Differ: []string{"sourceInstance", "instance"}}, unbound: []string{"sourceInstance", "instance"},
			may: true, must: false,
		},
		{
			name: "an unset param never differs",
			op:   createRestore,
			when: rbac.When{Differ: []string{"sourceInstance", "instance"}}, unbound: []string{"instance"},
			may: false, must: false,
		},
		{
			name: "any of an unbound param and an unset one",
			op:   createRestore,
			when: rbac.When{AnySet: []string{"sourceInstance", "instance"}}, unbound: []string{"instance"},
			may: true, must: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ir := &itemReview{op: tt.op, params: tt.params}
			may, must := ir.whenRange(tt.when, tt.unbound)
			assert.Equal(t, tt.may, may, "may")
			assert.Equal(t, tt.must, must, "must")
		})
	}
}

// TestReviewScopeProperties checks the properties of scope answers
// (openeverest#3807) through the endpoint: for random policies and items
// over every operation of the requirements table, it asks the RBAC
// handler's CreateSelfAccessReview about an item that leaves keyed params
// unbound and, in the same request, about examples of objects in its
// scope, each binding every keyed param. Then:
//
//   - none: every example is denied;
//   - all: every example is allowed or conditional;
//   - some: no property; it means "ask per object".
//
// Examples are built from the pieces of the policy's patterns and the
// item's values, so every pattern that can match one gets a witness, plus
// `*`, which only a grant on every value matches. An owner's absent value
// can't be bound in an item: the differential test compares those with
// the handler (replay_review_test.go).
func TestReviewScopeProperties(t *testing.T) {
	t.Parallel()

	ops := make([]*rbac.Operation, 0, len(rbac.Operations)+len(rbac.PseudoOperations))
	for _, list := range [][]rbac.Operation{rbac.Operations, rbac.PseudoOperations} {
		for i := range list {
			if list[i].Access == rbac.AccessGranted {
				ops = append(ops, &list[i])
			}
		}
	}
	// Half the cases ask about an operation that checks more than its own
	// grant, as most do not.
	var involved []*rbac.Operation
	for _, op := range ops {
		if len(op.Requires) > 0 || len(op.Conditional) > 0 || op.Alternative != nil {
			involved = append(involved, op)
		}
	}
	const seeds, workers = 1500, 8
	var mu sync.Mutex
	counts := make(map[string]int)
	// The workers are parallel subtests, which run after this function
	// returns: their answers are counted once they are all done.
	t.Cleanup(func() {
		t.Logf("answers: %v", counts)
		for _, k := range []string{"all", "some", "none", "none, own grant alone not none"} {
			assert.Positive(t, counts[k], "the generator must produce %s answers", k)
		}
	})
	for worker := range uint64(workers) {
		t.Run(fmt.Sprint(worker), func(t *testing.T) {
			t.Parallel()
			for seed := worker; seed < seeds; seed += workers {
				rnd := rand.New(rand.NewPCG(seed, 3814)) //nolint:gosec // reproducible test data
				op := ops[rnd.IntN(len(ops))]
				if rnd.IntN(2) == 0 {
					op = involved[rnd.IntN(len(involved))]
				}
				sc := genReviewScopeCase(rnd, op)
				scope, ownNone, ok := checkReviewScopeCase(t, sc, rnd)
				if !ok {
					continue
				}
				mu.Lock()
				counts[string(scope)]++
				if scope == api.SelfAccessReviewAnswerScopeNone && !ownNone {
					counts["none, own grant alone not none"]++
				}
				mu.Unlock()
			}
		})
	}
}

// reviewScopeCase is a policy, a user and an item that leaves keyed params
// unbound.
type reviewScopeCase struct {
	op     *rbac.Operation
	policy string
	user   rbac.User
	params map[string]string
	// pieces are the values examples are built from.
	pieces []string
	// presets are the presets the reviewer reads.
	presets *fakePresets
}

func (sc reviewScopeCase) String() string {
	return fmt.Sprintf("%s %v as %s %v\n%s", sc.op.ID, sc.params, sc.user.Subject, sc.user.ActorPermissions, sc.policy)
}

// scopeValues are the values items and patterns are made of.
//
//nolint:gochecknoglobals // test vocabulary
var scopeValues = []string{"prod", "dev", "db1", "db-2", "x"}

// scopeCheck is a grant an operation may check: its resource, action and
// number of segments.
type scopeCheck struct {
	resource, action string
	segments         int
}

// checksOf returns every grant op may check.
func checksOf(op *rbac.Operation) []scopeCheck {
	var out []scopeCheck
	add := func(resource, action string, object rbac.ObjectTemplate) {
		out = append(out, scopeCheck{resource: resource, action: action, segments: len(object)})
	}
	if op.ObjectResolver == "" {
		add(op.Resource, op.Action, op.Object)
	} else {
		out = append(out,
			scopeCheck{resource: rbac.ResourceInstances, action: op.Action, segments: 3},
			scopeCheck{resource: rbac.ResourceNamespaces, action: op.Action, segments: 2},
		)
	}
	requires := slices.Clone(op.Requires)
	if op.List != nil {
		requires = append(requires, op.List.Requires...)
	}
	if alt := op.Alternative; alt != nil {
		add(op.Resource, alt.Action, op.Object)
		requires = append(requires, alt.Requires...)
	}
	for _, r := range requires {
		add(r.Resource, r.Action, r.Object)
	}
	for _, c := range op.Conditional {
		add(c.Resource, c.Action, c.Object)
	}
	return out
}

// genReviewScopeCase generates a case for op.
func genReviewScopeCase(rnd *rand.Rand, op *rbac.Operation) reviewScopeCase {
	pick := func(values []string) string { return values[rnd.IntN(len(values))] }
	patterns := append([]string{"*", "*", "db-*", "*-2", "d*"}, scopeValues...)
	checks := checksOf(op)

	// A rule for most checks, so that every check of an operation is often
	// granted somewhere, and a few more.
	holders := []string{"alice", "role:a", "team"}
	ruled := slices.Clone(checks)
	ruled = slices.DeleteFunc(ruled, func(scopeCheck) bool { return rnd.IntN(3) == 0 })
	for range rnd.IntN(4) {
		ruled = append(ruled, checks[rnd.IntN(len(checks))])
	}
	lines := make([]string, 0, len(ruled)+2)
	for _, c := range ruled {
		resource, action := c.resource, c.action
		if rnd.IntN(8) == 0 {
			action = "*"
		}
		if rnd.IntN(12) == 0 {
			resource = "*"
		}
		segments := make([]string, c.segments)
		for i := range segments {
			segments[i] = pick(patterns)
		}
		lines = append(lines, fmt.Sprintf("p, %s, %s, %s, %s", pick(holders), resource, action, strings.Join(segments, "/")))
	}
	lines = append(lines, "g, alice, role:a", "g, team, role:a")

	user := rbac.User{Subject: "alice"}
	if rnd.IntN(2) == 0 {
		user.Groups = []string{"team"}
	}
	if rnd.IntN(10) == 0 {
		c := checks[rnd.IntN(len(checks))]
		user.Kind = rbac.PrincipalDelegated
		user.Actor = "plugin:main/audit"
		user.ActorPermissions = []plugintoken.Permission{{Resource: c.resource, Verb: c.action}}
	}

	bound := make(map[string]string)
	all := slices.Clone(op.Params)
	if op.List != nil {
		all = append(all, op.List.Params...)
	}
	for _, p := range all {
		chance := 3 // of 5
		switch p.Name {
		case "resource":
			continue
		case "instancePreset", "clusterInstancePreset":
			chance = 1
		case "sourceInstance", "sourceBackup":
			chance = 2
		}
		if rnd.IntN(5) < chance {
			bound[p.Name] = pick(scopeValues)
		}
	}
	// A client names the instance a backup was taken from with the backup,
	// as a review is answered only then (backupSourceUnnamed).
	if bound["sourceBackup"] != "" && bound["sourceInstance"] == "" {
		bound["sourceInstance"] = pick(scopeValues)
	}
	if op.ObjectResolver != "" {
		bound["resource"] = rbac.ResourceInstances
		if rnd.IntN(2) == 0 {
			bound["resource"] = rbac.ResourceNamespaces
			delete(bound, "namespace")
		}
	}

	pieces := slices.Clone(scopeValues)
	pieces = append(pieces, "*", "db-x", "x-2", "db-2-2", "d", "dx")
	for _, v := range bound {
		pieces = append(pieces, v)
	}
	slices.Sort(pieces)
	pieces = slices.Compact(pieces)
	return reviewScopeCase{op: op, policy: newPolicy(lines...), user: user, params: bound, pieces: pieces, presets: genPresets(rnd, pieces)}
}

// genPresets returns presets of every name in every namespace pieces make,
// each pinning what one of a few specs pins, so that the copies of the
// presets an item names are checked, rather than failing to be read. The
// generated policies grant neither providers nor secrets, so only a copy
// that pins neither may pass the create checks.
func genPresets(rnd *rand.Rand, pieces []string) *fakePresets {
	plain := corev1alpha1.InstanceSpec{Version: "8.0"}
	specs := []corev1alpha1.InstanceSpec{
		plain,
		{ProviderRef: apicommon.ObjectRef{Name: "mysql"}, Version: "8.0"},
		{Version: "8.0", UserSecretRef: &apicommon.SecretRef{Name: "admin"}},
		{Version: "8.0", Monitoring: &corev1alpha1.InstanceMonitoringSpec{Destinations: []corev1alpha1.InstanceMonitoringDestination{
			{Name: "pmm", DestinationRef: apicommon.MonitoringDestinationRef{Name: "pmm"}},
		}}},
	}
	f := &fakePresets{anyCluster: true}
	for _, name := range pieces {
		spec := specs[rnd.IntN(len(specs))]
		f.clusterPresets = append(f.clusterPresets, corev1alpha1.ClusterInstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       corev1alpha1.ClusterInstancePresetSpec{InstanceSpec: *spec.DeepCopy()},
		})
		for _, namespace := range pieces {
			spec := specs[rnd.IntN(len(specs))]
			f.instancePresets = append(f.instancePresets, corev1alpha1.InstancePreset{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec:       corev1alpha1.InstancePresetSpec{InstanceSpec: *spec.DeepCopy()},
			})
		}
	}
	return f
}

// propertyScheme is the scheme of the property test's clients, built once:
// building it is most of a case's cost.
//
//nolint:gochecknoglobals // built once
var propertyScheme = sync.OnceValue(kubernetes.CreateScheme)

// maxScopeExamples is how many examples of a scope are asked about with
// it, in one request of at most 256 items.
const maxScopeExamples = 60

// checkReviewScopeCase asks the endpoint about sc's item and examples of
// its scope, and checks the properties. It reports the answer, whether
// the own grant alone is answered none, and whether the item asked about
// a scope.
func checkReviewScopeCase(t *testing.T, sc reviewScopeCase, rnd *rand.Rand) (api.SelfAccessReviewAnswerScope, bool, bool) {
	t.Helper()
	ctx := testUserContext(sc.user)
	client := fakeclient.NewClientBuilder().WithScheme(propertyScheme()).WithObjects(newConfigMapPolicy(sc.policy)).Build()
	authorizer, err := rbac.NewAuthorizer(ctx, kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client), zap.NewNop().Sugar())
	require.NoError(t, err, sc.String())
	r := &reviewer{authorizer: authorizer, user: sc.user, presets: sc.presets}
	ir, failure := r.prepare(api.SelfAccessReviewItem{Id: "scope", Operation: sc.op.ID, Params: &sc.params})
	require.Nil(t, failure, sc.String())
	unbound := ir.unbound()
	if len(unbound) == 0 {
		return "", false, false
	}
	segments, _ := ir.object.Segments(sc.params, nil)
	ownScope, err := authorizer.Scope(ctx, sc.user, rbac.ScopeRequest{Resource: ir.resource, Action: sc.op.Action, Object: segments})
	require.NoError(t, err)

	// Every combination of the pieces for the unbound params, or a sample.
	combinations := 1
	for range unbound {
		combinations *= len(sc.pieces)
	}
	items := []api.SelfAccessReviewItem{{Id: "scope", Operation: sc.op.ID, Params: &sc.params}}
	for i := range min(combinations, maxScopeExamples) {
		example := maps.Clone(sc.params)
		n := i
		if combinations > maxScopeExamples {
			n = rnd.IntN(combinations)
		}
		for _, name := range unbound {
			example[name] = sc.pieces[n%len(sc.pieces)]
			n /= len(sc.pieces)
		}
		items = append(items, api.SelfAccessReviewItem{Id: fmt.Sprintf("example-%d", i), Operation: sc.op.ID, Params: &example})
	}

	// The examples of a list are its rows, which only the list response
	// shows a client: r answers them, to check the scope.
	r.rows = true
	res := &api.SelfAccessReview{Items: make([]api.SelfAccessReviewAnswer, 0, len(items))}
	for _, item := range items {
		res.Items = append(res.Items, oneVerdict(r.review(ctx, item).answer))
	}

	answer := res.Items[0]
	require.NotNil(t, answer.Scope, "%s: %+v", sc, answer.Error)
	scope := *answer.Scope
	// A scope reads no preset, so an item that names one is never all and
	// leaves the copy's conditions to the bound item.
	presetItem := ir.namesPreset()
	if presetItem {
		assert.NotEqual(t, api.SelfAccessReviewAnswerScopeAll, scope, "%s\nan item that names a preset is all", sc)
		assert.Nil(t, answer.Conditions, "%s\nan item that names a preset lists conditions", sc)
	}
	for i, got := range res.Items[1:] {
		example := *items[i+1].Params
		if !assert.NotNil(t, got.Decision, "%s\nexample %v binds every keyed param", sc, example) {
			continue
		}
		decision := *got.Decision
		switch scope {
		case api.SelfAccessReviewAnswerScopeNone:
			assert.Equal(t, api.SelfAccessReviewAnswerDecisionDenied, decision, "%s\nnone, but example %v is %s: %+v", sc, example, decision, got.Error)
		case api.SelfAccessReviewAnswerScopeAll:
			assert.Contains(
				t, []api.SelfAccessReviewAnswerDecision{api.SelfAccessReviewAnswerDecisionAllowed, api.SelfAccessReviewAnswerDecisionConditional}, decision,
				"%s\nall, but example %v is %s: %+v %+v", sc, example, decision, got.Reasons, got.Error,
			)
		case api.SelfAccessReviewAnswerScopeSome:
		}
		if !presetItem && (decision == api.SelfAccessReviewAnswerDecisionAllowed || decision == api.SelfAccessReviewAnswerDecisionConditional) {
			checkConditionScopes(t, sc, example, answer.Conditions, got.Conditions)
		}
	}
	return scope, ownScope == rbac.ScopeNone, true
}

// checkConditionScopes checks the conditions of a scope answer against
// those of an object of the scope the caller may act on: a condition no
// object meets is one it lists, and a condition the scope does not list is
// one it meets.
func checkConditionScopes(t *testing.T, sc reviewScopeCase, example map[string]string, scoped, bound *[]api.SelfAccessReviewCondition) {
	t.Helper()
	key := func(c api.SelfAccessReviewCondition) string {
		var resource, action string
		if c.Required != nil && len(*c.Required) == 1 {
			resource, action = (*c.Required)[0].Resource, (*c.Required)[0].Action
		}
		return deref(c.Field) + " " + resource + ":" + action
	}
	listed := make(map[string]api.SelfAccessReviewConditionScope)
	if scoped != nil {
		for _, c := range *scoped {
			listed[key(c)] = deref(c.Scope)
		}
	}
	unmet := make(map[string]bool)
	if bound != nil {
		for _, c := range *bound {
			unmet[key(c)] = true
			_, ok := listed[key(c)]
			assert.True(t, ok, "%s\nexample %v does not meet %s, which the scope does not list", sc, example, key(c))
		}
	}
	for k, scope := range listed {
		if scope == api.SelfAccessReviewConditionScopeNone {
			assert.True(t, unmet[k], "%s\nno object meets %s, but example %v does", sc, k, example)
		}
	}
}
