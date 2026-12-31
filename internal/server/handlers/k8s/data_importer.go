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
	"slices"

	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
)

// ListDataImporters returns a list of DataImporters that support the specified engines.
func (h *k8sHandler) ListDataImporters(ctx context.Context, supportedEngines ...string) (*everestv1alpha1.DataImporterList, error) {
	list, err := h.kubeConnector.ListDataImporters(ctx, &ctrlclient.ListOptions{})
	if err != nil {
		return nil, err
	}

	if len(supportedEngines) == 0 {
		return list, nil
	}

	// filter the list based on the engines.
	result := &everestv1alpha1.DataImporterList{}
	for _, importer := range list.Items {
		for _, wantEngine := range supportedEngines {
			if slices.Contains(importer.Spec.SupportedEngines, everestv1alpha1.EngineType(wantEngine)) {
				result.Items = append(result.Items, importer)
				break
			}
		}
	}
	return result, nil
}
