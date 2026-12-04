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

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// A preset card asks whether the caller may create an exact copy of a
// preset, with everything it pins: createInstance with instancePreset or
// clusterInstancePreset (spec 013 §4.10). A caller who may create the
// instance anyway is answered from the table like any other create. For
// one who may only create from the preset, the answer depends on what the
// preset pins, so the review reads it: the one read a review makes.
//
// Every item is first decided up to that read: instances:create-from-preset
// on the new instance, then read on the preset. The presets left to read
// are then listed once per preset kind and scope (a cluster, and a
// namespace for instance presets), whatever the number of items, and each
// copy is checked with the RBAC handler's own checks of the preset path:
//
//   - every monitoring destination the copy sends to needs read. The
//     handler checks it against the caller on both paths, unlike the other
//     references a preset pins, which the preset vouches for;
//   - the user secret it seeds from needs read: whose credentials to seed
//     is the requester's choice, not the preset's;
//   - a cluster preset's data source must be readable, as nothing checked
//     it when the preset was written.
//
// The handler checks the monitoring destinations after deciding between
// instances:create and instances:create-from-preset, and collects their
// denials with the others, so a caller without create-from-preset is told
// only that, and a caller who can't read the preset is told that without
// the destinations, which the review does not know.
//
// A preset the caller may not read is denied without being looked at, and
// one that does not exist is denied as not found or not permitted, so an
// answer never tells whether a preset the caller can't read exists. A
// read that fails is an error the client may ask again about.
//
// An exact copy that is allowed is answered conditional: editing it needs
// instances:create, which the caller lacks, and the condition names that
// grant on spec. A form that lets the user edit the preset anyway
// dry-runs the edited instance (dryRun=Authorization, openeverest#3818).

// errNoPresetLister is the read error of a reviewer given no lister.
var errNoPresetLister = errors.New("this reviewer reads no presets")

// presetLister lists presets. The handler the RBAC handler forwards to is
// one.
type presetLister interface {
	ListInstancePresets(ctx context.Context, cluster, namespace, provider string) (*corev1alpha1.InstancePresetList, error)
	ListClusterInstancePresets(ctx context.Context, cluster, provider string) (*corev1alpha1.ClusterInstancePresetList, error)
}

// The kinds of preset an item may ask to copy.
const (
	instancePresetKind        = "InstancePreset"
	clusterInstancePresetKind = "ClusterInstancePreset"
)

// presetScope is what one list of presets covers.
type presetScope struct {
	kind    string
	cluster string
	// namespace is empty for cluster instance presets.
	namespace string
}

// presetCopy is the preset an item asks to create an exact copy of.
type presetCopy struct {
	scope presetScope
	name  string
	// annotation is the key of the annotation that names the preset.
	annotation string
}

// field is the path of the annotation naming the preset, as a denial
// names it.
func (p *presetCopy) field() string {
	return fmt.Sprintf("metadata.annotations[%s]", p.annotation)
}

// presetCopy returns the preset the item names: instancePreset or, without
// one, clusterInstancePreset, the one the handler checks.
func (ir *itemReview) presetCopy() *presetCopy {
	cluster := ir.params["cluster"]
	if name := ir.params["instancePreset"]; name != "" {
		return &presetCopy{
			scope:      presetScope{kind: instancePresetKind, cluster: cluster, namespace: ir.params["namespace"]},
			name:       name,
			annotation: common.InstancePresetAnnotation,
		}
	}
	return &presetCopy{
		scope:      presetScope{kind: clusterInstancePresetKind, cluster: cluster},
		name:       ir.params["clusterInstancePreset"],
		annotation: common.ClusterInstancePresetAnnotation,
	}
}

// decideCopies reads the presets that items left to decide ask to copy,
// with one list per scope, and decides those items. failures holds each
// item's error; the error of an item that can't be decided is set.
func (r *reviewer) decideCopies(ctx context.Context, reviews []*itemReview, failures []*api.SelfAccessReviewError) {
	var scopes []presetScope
	waiting := make(map[presetScope][]int)
	for i, ir := range reviews {
		if failures[i] != nil || ir == nil || ir.preset == nil {
			continue
		}
		scope := ir.preset.scope
		if _, listed := waiting[scope]; !listed {
			scopes = append(scopes, scope)
		}
		waiting[scope] = append(waiting[scope], i)
	}
	for _, scope := range scopes {
		specs, err := r.listPresets(ctx, scope)
		for _, i := range waiting[scope] {
			failures[i] = reviews[i].decideCopy(ctx, specs, err)
		}
	}
}

// listPresets returns the spec of every preset in scope, by name. A cluster
// that does not exist has none.
func (r *reviewer) listPresets(ctx context.Context, scope presetScope) (map[string]corev1alpha1.InstanceSpec, error) {
	if r.presets == nil {
		return nil, errNoPresetLister
	}
	specs := make(map[string]corev1alpha1.InstanceSpec)
	var err error
	switch scope.kind {
	case instancePresetKind:
		var list *corev1alpha1.InstancePresetList
		if list, err = r.presets.ListInstancePresets(ctx, scope.cluster, scope.namespace, ""); err == nil {
			for _, p := range list.Items {
				specs[p.GetName()] = p.Spec.InstanceSpec
			}
		}
	case clusterInstancePresetKind:
		var list *corev1alpha1.ClusterInstancePresetList
		if list, err = r.presets.ListClusterInstancePresets(ctx, scope.cluster, ""); err == nil {
			for _, p := range list.Items {
				specs[p.GetName()] = p.Spec.InstanceSpec
			}
		}
	}
	if handlers.IsClusterNotFound(err) {
		return specs, nil
	}
	return specs, err
}

// decideCopy decides the item once its preset has been read: specs are the
// presets of its scope, or readErr why they could not be read.
func (ir *itemReview) decideCopy(ctx context.Context, specs map[string]corev1alpha1.InstanceSpec, readErr error) *api.SelfAccessReviewError {
	p := ir.preset
	switch {
	case errors.Is(readErr, errNoPresetLister):
		return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: readErr.Error()}
	case readErr != nil:
		return &api.SelfAccessReviewError{
			Reason:  reviewUnavailable,
			Message: fmt.Sprintf("%s %q could not be read: %v", p.scope.kind, p.name, readErr),
		}
	}
	spec, found := specs[p.name]
	if !found {
		ir.reasons = append(ir.reasons, causesOf(withField(notFoundOrDenied(), p.field()))...)
		return nil
	}
	if failure := ir.copyNeedsSource(p, spec); failure != nil {
		return failure
	}

	copied := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:        ir.params["name"],
			Namespace:   ir.params["namespace"],
			Annotations: map[string]string{p.annotation: p.name},
		},
		Spec: spec,
	}
	h := ir.checker()
	var denied denials
	for _, name := range ir.op.Alternative.Hooks {
		check, ok := copyChecks[name]
		if !ok {
			return &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("operation %s names hook %s, which reviews of a preset copy do not run", ir.op.ID, name)}
		}
		if err := denied.add(check(ctx, h, ir, copied)); err != nil {
			return policyError(err)
		}
	}
	if err := denied.err(); err != nil {
		ir.reasons = append(ir.reasons, causesOf(err)...)
		return nil
	}

	// Allowed as an exact copy only: an edit needs the own grant.
	object, _ := ir.object.Render(ir.params, nil)
	edit := grant{reason: handlers.ReasonMissingPermission, field: "spec"}
	ir.conditions = append(ir.conditions, causesOf(denialOf(ir.user, ir.own, edit, handlers.NewRequirement(ir.resource, ir.op.Action, object)))...)
	return nil
}

// copyNeedsSource returns the error of an item whose copy of a cluster
// preset seeds from a backup without naming, as sourceInstance, the
// instance the backup was taken from. The handler reads it from the
// backup; a review reads nothing but presets, so it takes the source as
// the item gives it, like the source of any clone.
func (ir *itemReview) copyNeedsSource(p *presetCopy, spec corev1alpha1.InstanceSpec) *api.SelfAccessReviewError {
	ds := spec.DataSource
	if p.scope.kind != clusterInstancePresetKind || ds == nil || ds.Backup == nil || ir.params["sourceInstance"] != "" {
		return nil
	}
	return invalidItem("params.sourceInstance", fmt.Sprintf(
		"%s %q seeds from backup %q: name the instance it was taken from as sourceInstance",
		p.scope.kind, p.name, ds.Backup.BackupRef.Name,
	))
}

// copyCheck runs, for a hook on the preset path, the RBAC handler's own
// check on copied, the exact copy of the preset an item names.
type copyCheck func(ctx context.Context, h *rbacHandler, ir *itemReview, copied *corev1alpha1.Instance) error

// copyChecks are the checks of every hook on the preset path.
//
//nolint:gochecknoglobals // the checks, by hook name
var copyChecks = map[string]copyCheck{
	"monitoringDestinationsReadable": func(ctx context.Context, h *rbacHandler, ir *itemReview, copied *corev1alpha1.Instance) error {
		return h.enforceReadMonitoringDestinations(ctx, ir.params["cluster"], copied.GetNamespace(), copied.Spec.Monitoring, nil)
	},
	"userSecretReadable": func(ctx context.Context, h *rbacHandler, ir *itemReview, copied *corev1alpha1.Instance) error {
		return h.ensureUserSecretReadable(ctx, ir.params["cluster"], copied.GetNamespace(), nil, copied.Spec)
	},
	// The preset's read was decided before it was read, and a copy
	// matches it, so only a cluster preset's data source is left.
	"copiesPreset": func(ctx context.Context, h *rbacHandler, ir *itemReview, copied *corev1alpha1.Instance) error {
		if ir.preset.scope.kind != clusterInstancePresetKind || copied.Spec.DataSource == nil {
			return nil
		}
		return h.ensureCopiedDataSourceReadable(ctx, ir.params["cluster"], copied, ir.params["sourceInstance"])
	},
}

// ensureCopiedDataSourceReadable checks the data source of copied as
// ensureDataSourceReadable does, without reading the backup it names:
// origin is the instance the backup was taken from.
func (h *rbacHandler) ensureCopiedDataSourceReadable(ctx context.Context, cluster string, copied *corev1alpha1.Instance, origin string) error {
	namespace, target, dataSource := copied.GetNamespace(), copied.GetName(), copied.Spec.DataSource
	var denied denials
	if dataSource.Backup != nil {
		// What GetBackup checks: the plugin's declaration, then read on the
		// backup's instance, a denial of which is not found.
		const field = dataSourceField + ".backup.backupRef.name"
		err := h.requireDeclared(ctx, cluster, namespace, rbac.ResourceBackups, rbac.ActionRead)
		if err == nil {
			err = h.enforce(ctx, rbac.ResourceBackups, rbac.ActionRead, rbac.ClusterNamespacedObjectName(cluster, namespace, origin))
			if errors.Is(err, ErrInsufficientPermissions) {
				err = notFoundOrDenied()
			}
		}
		switch {
		case errors.Is(err, ErrInsufficientPermissions):
			denied.errs = append(denied.errs, withField(err, field))
		case err != nil:
			return err
		default:
			if err := denied.add(h.ensureBackupSourceReadable(ctx, cluster, namespace, target, origin, field)); err != nil {
				return err
			}
		}
	}
	if pitr := dataSource.PointInTime; pitr != nil {
		if err := denied.add(h.ensurePointInTimeReadable(ctx, cluster, namespace, target, *pitr)); err != nil {
			return err
		}
	}
	return denied.err()
}

// checker returns a handler that decides as the review does, recording each
// decision as one the review checked. It has no next handler: the checks it
// runs read nothing.
func (ir *itemReview) checker() *rbacHandler {
	return &rbacHandler{
		authorizer: recordingAuthorizer{Authorizer: ir.authorizer, ir: ir},
		log:        zap.NewNop().Sugar(),
		userGetter: func(context.Context) (rbac.User, error) { return ir.user, nil },
	}
}

// recordingAuthorizer records every decision it makes in the checked grants
// of a review.
type recordingAuthorizer struct {
	rbac.Authorizer

	ir *itemReview
}

func (a recordingAuthorizer) Decide(ctx context.Context, user rbac.User, req rbac.Request) (rbac.Decision, error) {
	a.ir.checked = append(a.ir.checked, handlers.NewRequirement(req.Resource, req.Action, req.Object))
	return a.Authorizer.Decide(ctx, user, req)
}
