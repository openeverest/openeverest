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

package validation

import (
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

const (
	lifecycleField = "lifecycle"
	// teardownField only governs what deleting the Instance does, so it may
	// change while the Instance is stopped, e.g. in the update that
	// precedes a delete.
	teardownField = "deletionPolicy"
)

// checkLifecycle rejects a stop request the Provider does not declare support
// for and, on an update, any spec change other than spec.lifecycle and the
// teardown field while the Instance is stopped or in the update that stops or
// starts it. A provider renders the stopped Instance as it was, so a change
// made then could only take effect, unverified, on start.
func checkLifecycle(in, old *v1alpha1.Instance, spec *v1alpha1.ProviderSpec) field.ErrorList {
	specPath := field.NewPath("spec")
	if in.StopRequested() && (spec.Lifecycle == nil || spec.Lifecycle.Stop == nil) {
		detail := fmt.Sprintf("provider %s does not support stopping instances", in.Spec.ProviderRef.Name)
		return field.ErrorList{field.Forbidden(specPath.Child(lifecycleField, "runPolicy"), detail)}
	}
	if old == nil || (!old.StopRequested() && !in.StopRequested()) {
		return nil
	}

	detail := "cannot change while the instance is stopped; start it first"
	switch {
	case !old.StopRequested():
		detail = "cannot change in the update that stops the instance"
	case !in.StopRequested():
		detail = "cannot change in the update that starts the instance"
	}

	changed, err := changedSpecFields(&old.Spec, &in.Spec)
	if err != nil {
		if equality.Semantic.DeepEqual(withoutLifecycle(&old.Spec), withoutLifecycle(&in.Spec)) {
			return nil
		}
		return field.ErrorList{field.Forbidden(specPath, detail)}
	}
	var errs field.ErrorList
	for _, name := range changed {
		errs = append(errs, field.Forbidden(specPath.Child(name), detail))
	}
	return errs
}

// changedSpecFields returns the sorted top-level spec fields, other than
// spec.lifecycle and the teardown field, whose values differ between old and
// updated.
func changedSpecFields(old, updated *v1alpha1.InstanceSpec) ([]string, error) {
	before, err := runtime.DefaultUnstructuredConverter.ToUnstructured(old)
	if err != nil {
		return nil, err
	}
	after, err := runtime.DefaultUnstructuredConverter.ToUnstructured(updated)
	if err != nil {
		return nil, err
	}

	names := make(map[string]struct{}, len(before)+len(after))
	for name := range maps.Keys(before) {
		names[name] = struct{}{}
	}
	for name := range maps.Keys(after) {
		names[name] = struct{}{}
	}
	delete(names, lifecycleField)
	delete(names, teardownField)

	var changed []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if !equality.Semantic.DeepEqual(before[name], after[name]) {
			changed = append(changed, name)
		}
	}
	return changed, nil
}

func withoutLifecycle(spec *v1alpha1.InstanceSpec) *v1alpha1.InstanceSpec {
	out := spec.DeepCopy()
	out.Lifecycle = nil
	out.DeletionPolicy = ""
	return out
}
