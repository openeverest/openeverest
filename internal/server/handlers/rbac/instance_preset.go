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

// Package rbac provides the RBAC handler.
package rbac

import (
	"context"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// presetReferencesAuthorized is the hook of createInstancePreset: the
// caller must read every resource the new preset pins.
func (h *rbacHandler) presetReferencesAuthorized(ctx context.Context, cluster, _ string, preset *corev1alpha1.InstancePreset) error {
	return h.ensureInstancePresetReferencesAuthorized(ctx, cluster, nil, preset)
}

// ensureInstancePresetReferencesAuthorized checks the caller may read resource
// the preset pins, since users deploying from the preset are not checked against them.
// On update, current is the stored preset and only added or changed references are checked.
//
// backups:create and restores:create are not checked: they are keyed on an
// instance that does not exist until someone creates one from the preset, and
// instances:create-from-preset implies them.
func (h *rbacHandler) ensureInstancePresetReferencesAuthorized(ctx context.Context, cluster string, current, preset *corev1alpha1.InstancePreset) error {
	var currentSpec *corev1alpha1.InstanceSpec
	var currentMonitoring *corev1alpha1.InstanceMonitoringSpec
	if current != nil {
		currentSpec = &current.Spec.InstanceSpec
		currentMonitoring = current.Spec.Monitoring
	}
	var denied denials
	if err := denied.add(h.enforceReadMonitoringDestinations(ctx, cluster, preset.GetNamespace(), preset.Spec.Monitoring, currentMonitoring)); err != nil {
		return err
	}
	if err := denied.add(h.ensureInstanceReferencesAuthorized(ctx, cluster, preset.GetNamespace(), "", currentSpec, preset.Spec.InstanceSpec, false)); err != nil {
		return err
	}
	return denied.err()
}

// UpdateInstancePreset updates a namespace-scoped instance preset, gated by RBAC.
func (h *rbacHandler) UpdateInstancePreset(ctx context.Context, cluster string, preset *corev1alpha1.InstancePreset) (*corev1alpha1.InstancePreset, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, preset.GetNamespace(), preset.GetName())
	if err := h.require(ctx, rbac.ResourceInstancePresets, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	current, err := h.next.GetInstancePreset(ctx, cluster, preset.GetNamespace(), preset.GetName())
	if err != nil {
		return nil, err
	}
	if err := h.ensureInstancePresetReferencesAuthorized(ctx, cluster, current, preset); err != nil {
		return nil, err
	}
	// Pin the write to the version the checks ran against.
	if preset.GetResourceVersion() == "" {
		preset.SetResourceVersion(current.GetResourceVersion())
	}
	return h.next.UpdateInstancePreset(ctx, cluster, preset)
}
