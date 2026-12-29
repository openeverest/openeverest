// everest
// Copyright (C) 2023 Percona LLC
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

// Package kubernetes ...
package kubernetes

import (
	"context"

	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// ListClusterInstancePresets returns list of cluster instance presets that match the criteria.
func (k *Kubernetes) ListClusterInstancePresets(ctx context.Context, opts ...ctrlclient.ListOption) (*oecorev1.ClusterInstancePresetList, error) {
	result := &oecorev1.ClusterInstancePresetList{}
	if err := k.k8sClient.List(ctx, result, opts...); err != nil {
		return nil, err
	}
	return result, nil
}

// GetClusterInstancePreset returns a cluster instance preset that matches the criteria.
func (k *Kubernetes) GetClusterInstancePreset(ctx context.Context, key ctrlclient.ObjectKey) (*oecorev1.ClusterInstancePreset, error) {
	result := &oecorev1.ClusterInstancePreset{}
	if err := k.k8sClient.Get(ctx, key, result); err != nil {
		return nil, err
	}
	return result, nil
}
