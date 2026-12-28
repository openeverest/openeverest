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

package generate

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// assembleLifecycle returns the lifecycle declaration from provider.yaml. The
// key is optional; `lifecycle.stop: {}` declares that the provider stops
// Instances on request. Core's ProviderLifecycle decides which keys are valid.
func assembleLifecycle(provider map[string]any) (map[string]any, error) {
	raw, ok := provider["lifecycle"]
	if !ok {
		return nil, nil
	}
	declared, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("invalid provider.yaml: lifecycle must be an object")
	}
	// A key with no value decodes to a nil pointer and would publish nothing.
	for _, key := range slices.Sorted(maps.Keys(declared)) {
		if declared[key] == nil {
			return nil, fmt.Errorf("invalid provider.yaml: lifecycle.%s must be an object, e.g. %s: {}", key, key)
		}
	}
	data, err := yaml.Marshal(declared)
	if err != nil {
		return nil, fmt.Errorf("reading provider.yaml lifecycle: %w", err)
	}
	var lifecycle corev1alpha1.ProviderLifecycle
	if err := yaml.UnmarshalStrict(data, &lifecycle); err != nil {
		return nil, fmt.Errorf("invalid provider.yaml: lifecycle: %w", err)
	}
	return runtime.DefaultUnstructuredConverter.ToUnstructured(&lifecycle)
}
