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

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// A preset card asks whether the caller may create an exact copy of a
// preset, with everything it pins: createInstance with instancePreset or
// clusterInstancePreset (spec 013 §4.10). The answer depends on what the
// preset pins, so the review reads it: the one read a review makes. That
// holds on every path (openeverest#3890). A caller whose instances:create
// allows the instance has the copy checked as the create checks check a
// body, and a copy they deny falls back to the preset path, which
// instances:create opens too (openeverest#3563): a copy it allows is
// conditional, with what the create checks found as the conditions of an
// edit, and a copy it denies is answered as the create checks answered it,
// as the handler tells only their denial. A caller who may only create
// from the preset has the copy checked on the preset path alone.
//
// Every item is first decided up to that read: instances:create-from-preset
// on the new instance, then read on the preset. The presets left to read
// are then listed once per preset kind and cluster, whatever the number of
// items: instance presets in their namespace when the items name one, and
// in every namespace when they name more. Each copy is then checked with
// the RBAC handler's own checks of the preset path:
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
// An exact copy that is allowed is answered conditional: editing it, any
// part of it, needs instances:create, which the caller lacks, so the
// condition names that grant and no field. A form that lets the user edit
// the preset anyway dry-runs the edited instance (dryRun=Authorization,
// openeverest#3818).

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
}

// presetKey names a preset within its scope.
type presetKey struct {
	// namespace is empty for cluster instance presets.
	namespace string
	name      string
}

// presetCopy is the preset an item asks to create an exact copy of.
type presetCopy struct {
	presetKey

	scope presetScope
	// annotation is the key of the annotation that names the preset.
	annotation string
}

// field is the path of the annotation naming the preset, as a denial
// names it.
func (p *presetCopy) field() string {
	return fmt.Sprintf("metadata.annotations[%s]", p.annotation)
}

// namesPreset reports whether the item asks about an exact copy of a
// preset.
func (ir *itemReview) namesPreset() bool {
	return ir.params["instancePreset"] != "" || ir.params["clusterInstancePreset"] != ""
}

// presetCopy returns the preset the item names: instancePreset or, without
// one, clusterInstancePreset, the one the handler checks.
func (ir *itemReview) presetCopy() *presetCopy {
	cluster := ir.params["cluster"]
	if name := ir.params["instancePreset"]; name != "" {
		return &presetCopy{
			scope:      presetScope{kind: instancePresetKind, cluster: cluster},
			presetKey:  presetKey{namespace: ir.params["namespace"], name: name},
			annotation: common.InstancePresetAnnotation,
		}
	}
	return &presetCopy{
		scope:      presetScope{kind: clusterInstancePresetKind, cluster: cluster},
		presetKey:  presetKey{name: ir.params["clusterInstancePreset"]},
		annotation: common.ClusterInstancePresetAnnotation,
	}
}

// presetList is the items waiting on one list of presets.
type presetList struct {
	items []int
	// namespaces are those the instance presets of items are in.
	namespaces map[string]struct{}
}

// decideCopies reads the presets that items left to decide ask to copy,
// with one list per scope, and decides those items. failures holds each
// item's error; the error of an item that can't be decided is set.
func (r *reviewer) decideCopies(ctx context.Context, reviews []*itemReview, failures []*api.SelfAccessReviewError) {
	var scopes []presetScope
	waiting := make(map[presetScope]*presetList)
	for i, ir := range reviews {
		if failures[i] != nil || ir == nil || ir.preset == nil {
			continue
		}
		scope := ir.preset.scope
		list, listed := waiting[scope]
		if !listed {
			scopes = append(scopes, scope)
			list = &presetList{namespaces: make(map[string]struct{})}
			waiting[scope] = list
		}
		list.items = append(list.items, i)
		list.namespaces[ir.preset.namespace] = struct{}{}
	}
	for _, scope := range scopes {
		list := waiting[scope]
		if err := ctx.Err(); err != nil {
			for _, i := range list.items {
				failures[i] = cancelledItem(err)
			}
			continue
		}
		specs, err := r.listPresets(ctx, scope, list.namespaces)
		for _, i := range list.items {
			failures[i] = reviews[i].decideCopy(ctx, specs, err)
		}
	}
}

// listPresets returns the spec of every preset in scope that may be in one
// of namespaces. It lists instance presets in the namespace when there is
// one, and in every namespace otherwise: read on each preset was checked
// before, so one list serves a review however many namespaces it names. A
// cluster that does not exist has none.
func (r *reviewer) listPresets(ctx context.Context, scope presetScope, namespaces map[string]struct{}) (map[presetKey]corev1alpha1.InstanceSpec, error) {
	if r.presets == nil {
		return nil, errNoPresetLister
	}
	specs := make(map[presetKey]corev1alpha1.InstanceSpec)
	var err error
	switch scope.kind {
	case instancePresetKind:
		var list *corev1alpha1.InstancePresetList
		if list, err = r.presets.ListInstancePresets(ctx, scope.cluster, onlyNamespace(namespaces), ""); err == nil {
			for _, p := range list.Items {
				specs[presetKey{namespace: p.GetNamespace(), name: p.GetName()}] = p.Spec.InstanceSpec
			}
		}
	case clusterInstancePresetKind:
		var list *corev1alpha1.ClusterInstancePresetList
		if list, err = r.presets.ListClusterInstancePresets(ctx, scope.cluster, ""); err == nil {
			for _, p := range list.Items {
				specs[presetKey{name: p.GetName()}] = p.Spec.InstanceSpec
			}
		}
	}
	if handlers.IsClusterNotFound(err) {
		return specs, nil
	}
	return specs, err
}

// onlyNamespace returns the one namespace of namespaces, or, when there are
// more, the empty namespace a list of every namespace takes.
func onlyNamespace(namespaces map[string]struct{}) string {
	if len(namespaces) != 1 {
		return ""
	}
	for namespace := range namespaces {
		return namespace
	}
	return ""
}

// decideCopy decides the item once its preset has been read: specs are the
// presets of its scope, or readErr why they could not be read.
func (ir *itemReview) decideCopy(ctx context.Context, specs map[presetKey]corev1alpha1.InstanceSpec, readErr error) *api.SelfAccessReviewError {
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
	spec, found := specs[p.presetKey]
	if !found {
		ir.denyCopy(causesOf(withField(notFoundOrDenied(), p.field())))
		return nil
	}
	if failure := ir.copyNeedsSource(p, spec, p.scope.kind == clusterInstancePresetKind); failure != nil {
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
	presetDenied, presetCauses, failure := ir.checkCopy(ctx, ir.op.Alternative.Hooks, copied)
	switch {
	case failure != nil:
		return failure
	case !presetDenied && ir.fallback != nil:
		ir.allowFallback()
		return nil
	case presetDenied && ir.fallback == nil:
		ir.reasons = append(ir.reasons, presetCauses...)
		return nil
	case presetDenied:
		// Denied as the copy, rather than the item's params, fails the
		// create checks, which is what the handler tells. They check the
		// source of a data source of either kind of preset.
		if failure := ir.copyNeedsSource(p, spec, true); failure != nil {
			return failure
		}
		ownDenied, ownCauses, failure := ir.checkCopy(ctx, ir.op.Hooks, copied)
		switch {
		case failure != nil:
			return failure
		case !ownDenied:
			ir.allowFallback()
		default:
			ir.reasons = append(ir.reasons, ownCauses...)
		}
		return nil
	}

	// Allowed as an exact copy only: an edit, to any part of it, needs the
	// own grant, so the condition names no field.
	object, _ := ir.object.Render(ir.params, nil)
	edit := grant{reason: handlers.ReasonMissingPermission}
	ir.conditions = append(ir.conditions, boundConditions(causesOf(denialOf(ir.user, ir.own, edit, handlers.NewRequirement(ir.resource, ir.op.Action, object))))...)
	return nil
}

// checkCopy runs, on copied, the RBAC handler's own check of each hook,
// and returns whether they deny it, with the causes of the denial.
func (ir *itemReview) checkCopy(ctx context.Context, hooks []string, copied *corev1alpha1.Instance) (bool, []handlers.Cause, *api.SelfAccessReviewError) {
	h := ir.checker()
	var denied denials
	for _, name := range hooks {
		check, ok := copyChecks[name]
		if !ok {
			return false, nil, &api.SelfAccessReviewError{Reason: reviewInternalError, Message: fmt.Sprintf("operation %s names hook %s, which reviews of a preset copy do not run", ir.op.ID, name)}
		}
		if err := denied.add(check(ctx, h, ir, copied)); err != nil {
			return false, nil, policyError(err)
		}
	}
	err := denied.err()
	return err != nil, causesOf(err), nil
}

// denyCopy denies the item's copy for causes, about the preset itself: one
// the caller may not read, or that does not exist, is one it can't copy.
// An item that fell back to the preset also names what its own checks
// found, as the request's 403 does.
func (ir *itemReview) denyCopy(causes []handlers.Cause) {
	if ir.fallback != nil {
		ir.denyFallback()
		ir.conditions = nil
	}
	ir.reasons = append(ir.reasons, causes...)
}

// copyNeedsSource returns the error of an item whose copy seeds from a
// backup without naming, as sourceInstance, the instance the backup was
// taken from, when checksSource says the checks to run read it: those of a
// cluster preset, or the create checks. The handler reads it from the
// backup; a review reads nothing but presets, so it takes the source as
// the item gives it, like the source of any clone. Without one, as for a
// backup of an External storage, which has no instance, the review can't
// answer yet, and the client dry-runs the instance instead.
func (ir *itemReview) copyNeedsSource(p *presetCopy, spec corev1alpha1.InstanceSpec, checksSource bool) *api.SelfAccessReviewError {
	ds := spec.DataSource
	if !checksSource || ds == nil || ds.Backup == nil || ir.params["sourceInstance"] != "" {
		return nil
	}
	return &api.SelfAccessReviewError{
		Reason: reviewNotImplemented,
		Message: fmt.Sprintf(
			"%s %q seeds from backup %q, which this version answers only given the instance the backup was taken from, as sourceInstance: dry-run the instance instead (dryRun=Authorization)",
			p.scope.kind, p.name, ds.Backup.BackupRef.Name,
		),
		Field: new("params.sourceInstance"),
	}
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
	// The create checks, which a copy falls back from.
	"instanceReferencesAuthorized": func(ctx context.Context, h *rbacHandler, ir *itemReview, copied *corev1alpha1.Instance) error {
		return h.ensureCopiedReferencesAuthorized(ctx, ir.params["cluster"], copied, ir.params["sourceInstance"])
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

// ensureCopiedReferencesAuthorized checks copied as
// ensureInstanceReferencesAuthorized does on the create path, without
// reading the backup its data source names: origin is the instance the
// backup was taken from.
func (h *rbacHandler) ensureCopiedReferencesAuthorized(ctx context.Context, cluster string, copied *corev1alpha1.Instance, origin string) error {
	namespace, name := copied.GetNamespace(), copied.GetName()
	withoutSource := *copied.Spec.DeepCopy()
	withoutSource.DataSource = nil
	var denied denials
	if err := denied.add(h.ensureInstanceReferencesAuthorized(ctx, cluster, namespace, name, nil, withoutSource, true)); err != nil {
		return err
	}
	if copied.Spec.DataSource != nil {
		object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
		if err := denied.add(h.requireAt(ctx, dataSourceField, rbac.ResourceRestores, rbac.ActionCreate, object)); err != nil {
			return err
		}
		if err := denied.add(h.ensureCopiedDataSourceReadable(ctx, cluster, copied, origin)); err != nil {
			return err
		}
	}
	return denied.err()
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
