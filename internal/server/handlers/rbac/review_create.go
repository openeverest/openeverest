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

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// A createInstance scope that binds the namespace says, in create, how the
// caller may create there (spec 013 §4.10, openeverest#3819): the create
// flow a client offers.
//
//   - full: instances:create, so the caller builds the instance, as the
//     scope allows;
//   - presetOnly: only instances:create-from-preset, and a preset the
//     caller may read applies to the namespace, an instance preset in it
//     or a cluster instance preset. Its scope is none, since it may create
//     no instance of its own;
//   - none: neither.
//
// Telling presetOnly from none reads the cluster's presets, once per
// request. When that read fails, create is left out and the scope stands,
// since the scope does not depend on presets.

// clusterPresets are the presets of a cluster, read once per request.
type clusterPresets struct {
	// instance are the namespace and name of each instance preset.
	instance [][2]string
	cluster  []string
	err      error
}

// readPresets lists the presets of cluster once per request.
func (r *reviewer) readPresets(ctx context.Context, cluster string) *clusterPresets {
	if got, ok := r.clusterPresets[cluster]; ok {
		return got
	}
	got := r.listClusterPresets(ctx, cluster)
	if r.clusterPresets == nil {
		r.clusterPresets = make(map[string]*clusterPresets)
	}
	r.clusterPresets[cluster] = got
	return got
}

// listClusterPresets lists the instance and cluster instance presets of
// cluster. A cluster that does not exist has none.
func (r *reviewer) listClusterPresets(ctx context.Context, cluster string) *clusterPresets {
	got := &clusterPresets{}
	if r.presets == nil {
		got.err = errNoPresetLister
		return got
	}
	instance, err := r.presets.ListInstancePresets(ctx, cluster, "", "")
	if handlers.IsClusterNotFound(err) {
		return got
	}
	if err != nil {
		got.err = err
		return got
	}
	for _, p := range instance.Items {
		got.instance = append(got.instance, [2]string{p.GetNamespace(), p.GetName()})
	}
	clusterWide, err := r.presets.ListClusterInstancePresets(ctx, cluster, "")
	if err != nil && !handlers.IsClusterNotFound(err) {
		got.err = err
		return got
	}
	if clusterWide != nil {
		for _, p := range clusterWide.Items {
			got.cluster = append(got.cluster, p.GetName())
		}
	}
	return got
}

// asksCreateMode reports whether the item is a createInstance scope that
// binds its namespace and names no preset: the question a Create button
// asks before the instance has a name.
func (ir *itemReview) asksCreateMode() bool {
	alt := ir.op.Alternative
	return alt != nil && alt.Action == rbac.ActionCreateFromPreset && ir.op.Action == rbac.ActionCreate &&
		ir.params["cluster"] != "" && ir.params["namespace"] != "" && !ir.namesPreset()
}

// createMode returns how the caller may create in the item's namespace, or
// nil when that can't be told because the presets could not be read.
func (ir *itemReview) createMode(ctx context.Context) (*api.SelfAccessReviewCreate, *api.SelfAccessReviewError) {
	cluster, namespace := ir.params["cluster"], ir.params["namespace"]
	for _, mode := range []struct {
		mode   api.SelfAccessReviewCreateMode
		action string
	}{
		{api.SelfAccessReviewCreateModeFull, ir.op.Action},
		{api.SelfAccessReviewCreateModePresetOnly, ir.op.Alternative.Action},
	} {
		scope, err := ir.authorizer.Scope(ctx, ir.user, rbac.ScopeRequest{Resource: ir.resource, Action: mode.action, Object: []string{cluster, namespace}})
		if err != nil {
			return nil, policyError(err)
		}
		if scope == rbac.ScopeNone {
			continue
		}
		if mode.mode == api.SelfAccessReviewCreateModePresetOnly {
			readable, failure, err := ir.presetReadable(ctx, cluster, namespace)
			switch {
			case failure != nil:
				return nil, failure
			case err != nil:
				// The scope answer does not depend on the presets: it
				// stands, and the mode is left unknown.
				return nil, nil
			case !readable:
				return &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone}, nil
			}
		}
		create := &api.SelfAccessReviewCreate{Mode: mode.mode, Names: createNames(api.SelfAccessReviewCreateNamesAny)}
		if scope != rbac.ScopeAll {
			create.Names = createNames(api.SelfAccessReviewCreateNamesRestricted)
			patterns, failure := ir.namePatterns(ctx, mode.action, cluster, namespace)
			if failure != nil {
				return nil, failure
			}
			if len(patterns) > 0 {
				create.Patterns = &patterns
			}
		}
		return create, nil
	}
	return &api.SelfAccessReviewCreate{Mode: api.SelfAccessReviewCreateModeNone}, nil
}

// createNames returns a pointer to n, as a create mode holds it.
//
//nolint:modernize // go-consistent reads new(n) as a zero-value allocation
func createNames(n api.SelfAccessReviewCreateNames) *api.SelfAccessReviewCreateNames {
	return &n
}

// presetReadable reports whether the caller may read a preset that applies
// to namespace of cluster: an instance preset in it, or a cluster instance
// preset. failure is the policy's, and err the error of reading the
// presets.
func (ir *itemReview) presetReadable(ctx context.Context, cluster, namespace string) (bool, *api.SelfAccessReviewError, error) {
	got := ir.readPresets(ctx, cluster)
	if got.err != nil {
		return false, nil, got.err
	}
	type object struct{ resource, name string }
	var objects []object
	for _, p := range got.instance {
		if p[0] == namespace {
			objects = append(objects, object{rbac.ResourceInstancePresets, rbac.ClusterNamespacedObjectName(cluster, namespace, p[1])})
		}
	}
	for _, name := range got.cluster {
		objects = append(objects, object{rbac.ResourceClusterInstancePresets, rbac.ClusterObjectName(cluster, name)})
	}
	for _, o := range objects {
		d, err := ir.authorizer.Decide(ctx, ir.user, rbac.Request{Resource: o.resource, Action: rbac.ActionRead, Object: o.name})
		if err != nil {
			return false, policyError(err), nil
		}
		if d.Allowed {
			return true, nil, nil
		}
	}
	return false, nil, nil
}

// namePatterns returns the name patterns of the caller's grants of action
// on the item's resource in namespace of cluster, for display. An
// authorizer that can't list grants gives none.
func (ir *itemReview) namePatterns(ctx context.Context, action, cluster, namespace string) ([]string, *api.SelfAccessReviewError) {
	grants, err := ir.authorizer.Grants(ctx, ir.user)
	switch {
	case errors.Is(err, rbac.ErrGrantsUnavailable):
		return nil, nil
	case err != nil:
		return nil, policyError(err)
	}
	found := make(map[string]bool)
	for _, g := range grants {
		segments := strings.Split(g.Object, "/")
		if len(segments) == 3 && rbac.MatchesSegment(g.Resource, ir.resource) && rbac.MatchesSegment(g.Action, action) &&
			rbac.MatchesSegment(segments[0], cluster) && rbac.MatchesSegment(segments[1], namespace) {
			found[segments[2]] = true
		}
	}
	return slices.Sorted(maps.Keys(found)), nil
}
