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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// ListMonitoringDestinations returns monitoring destinations filtered by RBAC permissions.
func (h *rbacHandler) ListMonitoringDestinations(ctx context.Context, cluster, namespace string, params *api.ListMonitoringDestinationsParams) (*monitoringv1alpha1.MonitoringDestinationList, error) {
	list, err := h.next.ListMonitoringDestinations(ctx, cluster, namespace, params)
	if err != nil {
		return hideUnknownCluster(ctx, h, fmt.Errorf("ListMonitoringDestinations failed: %w", err), &monitoringv1alpha1.MonitoringDestinationList{}, cluster, rbac.ActionRead, rbac.ResourceMonitoringDestinations)
	}
	filtered := make([]monitoringv1alpha1.MonitoringDestination, 0, len(list.Items))
	for _, destination := range list.Items {
		object := rbac.ClusterNamespacedObjectName(cluster, destination.GetNamespace(), destination.GetName())
		if err := h.enforce(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionRead, object); errors.Is(err, ErrInsufficientPermissions) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("enforce failed: %w", err)
		}
		filtered = append(filtered, destination)
	}
	list.Items = filtered
	return list, nil
}

// GetMonitoringDestination returns a monitoring destination, gated by RBAC.
func (h *rbacHandler) GetMonitoringDestination(ctx context.Context, cluster, namespace, name string) (*monitoringv1alpha1.MonitoringDestination, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.enforce(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionRead, object); err != nil {
		return nil, err
	}
	return h.next.GetMonitoringDestination(ctx, cluster, namespace, name)
}

// CreateMonitoringDestination creates a monitoring destination, gated by RBAC.
// It also requires read on the class it references and use on every Secret it
// references, whose contents are sent to or trusted for the destination.
func (h *rbacHandler) CreateMonitoringDestination(ctx context.Context, cluster, namespace string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, destination.GetName())
	if err := h.enforce(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionCreate, object); err != nil {
		return nil, err
	}
	class := rbac.ClusterObjectName(cluster, destination.Spec.ClassRef.Name)
	if err := h.enforce(ctx, rbac.ResourceMonitoringClasses, rbac.ActionRead, class); err != nil {
		return nil, err
	}
	if err := h.enforceUseSecrets(ctx, cluster, namespace, destination.Spec.SecretNames()); err != nil {
		return nil, err
	}
	return h.next.CreateMonitoringDestination(ctx, cluster, namespace, destination)
}

// UpdateMonitoringDestination updates a monitoring destination, gated by RBAC.
// It also requires read on the class it references and, when the update
// changes spec, use on every Secret the updated destination references,
// including those it already referenced: pointing a destination at another
// endpoint while keeping its Secret sends the Secret's contents there. An
// update of labels or annotations only needs no use.
func (h *rbacHandler) UpdateMonitoringDestination(ctx context.Context, cluster, namespace, name string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.enforce(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	class := rbac.ClusterObjectName(cluster, destination.Spec.ClassRef.Name)
	if err := h.enforce(ctx, rbac.ResourceMonitoringClasses, rbac.ActionRead, class); err != nil {
		return nil, err
	}
	stored, err := h.next.GetMonitoringDestination(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	if !sameSpec(stored.Spec, destination.Spec) {
		if err := h.enforceUseSecrets(ctx, cluster, namespace, destination.Spec.SecretNames()); err != nil {
			return nil, err
		}
	} else if destination.GetResourceVersion() == "" {
		// The use check was skipped because spec matches this version: pin
		// the write to it, so a spec change landing in between can't be
		// reverted unchecked. A caller-supplied version is left alone: the
		// API server rejects it if it is not the current one.
		destination.SetResourceVersion(stored.GetResourceVersion())
	}
	return h.next.UpdateMonitoringDestination(ctx, cluster, namespace, name, destination)
}

// enforceUseSecrets requires use on each of the named Secrets in namespace.
func (h *rbacHandler) enforceUseSecrets(ctx context.Context, cluster, namespace string, names []string) error {
	for _, name := range names {
		secret := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
		if err := h.enforce(ctx, rbac.ResourceSecrets, rbac.ActionUse, secret); err != nil {
			return err
		}
	}
	return nil
}

// sameSpec reports whether two specs encode to the same JSON document.
// Comparing documents rather than Go values ignores how the request and the
// stored object happen to encode raw fields such as parameters (key order,
// whitespace). Numbers are compared as written, and a spec that fails to
// encode counts as changed, so any doubt requires the check.
func sameSpec(stored, updated any) bool {
	a, err := jsonDocument(stored)
	if err != nil {
		return false
	}
	b, err := jsonDocument(updated)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

func jsonDocument(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	return document, nil
}

// DeleteMonitoringDestination deletes a monitoring destination, gated by RBAC.
func (h *rbacHandler) DeleteMonitoringDestination(ctx context.Context, cluster, namespace, name string) error {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.enforce(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionDelete, object); err != nil {
		return err
	}
	return h.next.DeleteMonitoringDestination(ctx, cluster, namespace, name)
}
