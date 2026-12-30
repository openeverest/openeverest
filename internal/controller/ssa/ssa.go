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

// Package ssa writes the status of the objects core shares with other
// writers by server-side apply, each writer under its own field manager, so
// that no writer erases the fields of another. The field managers that
// providers and extensions must know are declared in the contract packages.
package ssa

import (
	"context"
	"fmt"
	"maps"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// ApplyCondition server-side-applies exactly one condition on obj's status
// subresource under fieldOwner, leaving every other condition to its own
// writer. LastTransitionTime is preserved from existing when the status did
// not change. extra holds further status fields the same owner writes; they
// MUST be sent in the same apply, since a later apply under the same owner
// prunes whatever it omits.
func ApplyCondition(ctx context.Context, c client.Client, obj client.Object, existing []metav1.Condition, fieldOwner string, cond metav1.Condition, extra ...map[string]any) error {
	return ApplyConditions(ctx, c, obj, existing, fieldOwner, []metav1.Condition{cond}, extra...)
}

// ApplyConditions server-side-applies conds on obj's status subresource
// under fieldOwner, leaving every other condition to its own writer. conds
// MUST hold every condition the owner writes on obj, and extra every other
// status field it writes, since a later apply under the same owner prunes
// whatever it omits. The LastTransitionTime of each condition is preserved
// from existing when its status did not change.
func ApplyConditions(ctx context.Context, c client.Client, obj client.Object, existing []metav1.Condition, fieldOwner string, conds []metav1.Condition, extra ...map[string]any) error {
	conditions := make([]any, 0, len(conds))
	for _, cond := range conds {
		if cond.LastTransitionTime.IsZero() {
			cond.LastTransitionTime = metav1.Now()
		}
		if prev := meta.FindStatusCondition(existing, cond.Type); prev != nil && prev.Status == cond.Status {
			cond.LastTransitionTime = prev.LastTransitionTime
		}
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&cond)
		if err != nil {
			return fmt.Errorf("convert condition: %w", err)
		}
		conditions = append(conditions, raw)
	}
	status := map[string]any{"conditions": conditions}
	for _, e := range extra {
		maps.Copy(status, e)
	}
	return ApplyStatus(ctx, c, obj, fieldOwner, status)
}

// ApplyStatus server-side-applies the given status fragment on obj's status
// subresource under fieldOwner. The fragment must carry every status field
// the owner writes on obj.
func ApplyStatus(ctx context.Context, c client.Client, obj client.Object, fieldOwner string, status map[string]any) error {
	gvk, err := apiutil.GVKForObject(obj, c.Scheme())
	if err != nil {
		return fmt.Errorf("resolve GVK: %w", err)
	}
	metadata := map[string]any{"name": obj.GetName()}
	if ns := obj.GetNamespace(); ns != "" {
		metadata["namespace"] = ns
	}
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gvk.GroupVersion().String(),
		"kind":       gvk.Kind,
		"metadata":   metadata,
		"status":     status,
	}}
	if err := c.Status().Apply(ctx,
		client.ApplyConfigurationFromUnstructured(u),
		client.FieldOwner(fieldOwner),
		client.ForceOwnership,
	); err != nil {
		return fmt.Errorf("apply status of %s %s/%s: %w", gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
	}
	return nil
}

// ConditionsCurrent reports whether existing already holds every condition
// in conds with the same status, reason, message and observedGeneration, so
// that applying conds would change nothing. LastTransitionTime is not
// compared: an apply keeps it when the status is unchanged. A writer that
// skips its apply on true must also compare every other status field it
// writes, and the conditions it would prune.
func ConditionsCurrent(existing, conds []metav1.Condition) bool {
	for _, cond := range conds {
		prev := meta.FindStatusCondition(existing, cond.Type)
		if prev == nil ||
			prev.Status != cond.Status ||
			prev.Reason != cond.Reason ||
			prev.Message != cond.Message ||
			prev.ObservedGeneration != cond.ObservedGeneration {
			return false
		}
	}
	return true
}

// NewCondition builds a condition stamped with the object's generation.
func NewCondition(obj client.Object, condType string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: obj.GetGeneration(),
		Reason:             reason,
		Message:            message,
		LastTransitionTime: metav1.Now(),
	}
}
