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

package k8s

import (
	"context"

	"k8s.io/apimachinery/pkg/types"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

// ListMonitoringClasses returns the monitoring classes, only those Compatible with provider when it is set.
// An entry of status.providers computed for another generation of the class counts as Pending.
func (h *k8sHandler) ListMonitoringClasses(ctx context.Context, cluster, provider string) (*monitoringv1alpha1.MonitoringClassList, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	list, err := kc.ListMonitoringClasses(ctx)
	if err != nil {
		return nil, err
	}
	if provider == "" {
		return list, nil
	}
	filtered := make([]monitoringv1alpha1.MonitoringClass, 0, len(list.Items))
	for _, class := range list.Items {
		if pc := class.CurrentProviderCompatibility(provider); pc != nil && pc.Compatibility == common.CompatibilityCompatible {
			filtered = append(filtered, class)
		}
	}
	list.Items = filtered
	return list, nil
}

// GetMonitoringClass returns monitoring class that matches the criteria.
func (h *k8sHandler) GetMonitoringClass(ctx context.Context, cluster, name string) (*monitoringv1alpha1.MonitoringClass, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	return kc.GetMonitoringClass(ctx, types.NamespacedName{Name: name})
}
