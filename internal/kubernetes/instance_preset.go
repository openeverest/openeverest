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

//nolint:dupl // per-resource client wrappers are intentionally similar
package kubernetes

import (
	"context"

	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// ListInstancePresets returns list of namespace-scoped instance presets that match the criteria.
func (k *Kubernetes) ListInstancePresets(ctx context.Context, opts ...ctrlclient.ListOption) (*oecorev1.InstancePresetList, error) {
	result := &oecorev1.InstancePresetList{}
	if err := k.k8sClient.List(ctx, result, opts...); err != nil {
		return nil, err
	}
	return result, nil
}

// GetInstancePreset returns a namespace-scoped instance preset that matches the criteria.
func (k *Kubernetes) GetInstancePreset(ctx context.Context, key ctrlclient.ObjectKey) (*oecorev1.InstancePreset, error) {
	result := &oecorev1.InstancePreset{}
	if err := k.k8sClient.Get(ctx, key, result); err != nil {
		return nil, err
	}
	return result, nil
}

// CreateInstancePreset creates a namespace-scoped instance preset.
func (k *Kubernetes) CreateInstancePreset(ctx context.Context, preset *oecorev1.InstancePreset) (*oecorev1.InstancePreset, error) {
	if err := k.k8sClient.Create(ctx, preset); err != nil {
		return nil, err
	}
	return preset, nil
}

// UpdateInstancePreset updates a namespace-scoped instance preset.
func (k *Kubernetes) UpdateInstancePreset(ctx context.Context, preset *oecorev1.InstancePreset) (*oecorev1.InstancePreset, error) {
	if err := k.k8sClient.Update(ctx, preset); err != nil {
		return nil, err
	}
	return preset, nil
}

// DeleteInstancePreset deletes a namespace-scoped instance preset.
func (k *Kubernetes) DeleteInstancePreset(ctx context.Context, preset *oecorev1.InstancePreset) error {
	return k.k8sClient.Delete(ctx, preset)
}
