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

package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	jsonpatch "github.com/evanphx/json-patch/v5"
	echo "github.com/labstack/echo/v4"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

// ListInstances returns list of instances in a namespace.
func (h *k8sHandler) ListInstances(ctx context.Context, cluster, namespace string) (*corev1alpha1.InstanceList, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	return kc.ListInstances(ctx, ctrlclient.InNamespace(namespace))
}

// GetInstance returns instance that matches the criteria.
func (h *k8sHandler) GetInstance(ctx context.Context, cluster, namespace, name string) (*corev1alpha1.Instance, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	return kc.GetInstance(ctx, types.NamespacedName{Namespace: namespace, Name: name})
}

// CreateInstance creates an instance.
func (h *k8sHandler) CreateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	stampActor(ctx, instance)
	return kc.CreateInstance(ctx, instance)
}

// UpdateInstance updates an instance.
func (h *k8sHandler) UpdateInstance(ctx context.Context, cluster string, instance *corev1alpha1.Instance) (*corev1alpha1.Instance, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	stampActor(ctx, instance)
	return kc.UpdateInstance(ctx, instance)
}

// PatchInstance applies a merge patch to an instance, leaving the read-modify-write to the API server.
// Strict validation is not optional: without it a misspelt path is pruned and returns 200 having changed nothing.
// The actor is stamped into the patch document, since the patch bytes are the request body and annotations set on the object below are never sent.
func (h *k8sHandler) PatchInstance(ctx context.Context, cluster, namespace, name string, patch []byte) (*corev1alpha1.Instance, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	var stamp metav1.ObjectMeta
	if stampActor(ctx, &stamp) {
		stampDoc, err := json.Marshal(map[string]any{
			"metadata": map[string]any{"annotations": stamp.Annotations},
		})
		if err != nil {
			return nil, err
		}
		if patch, err = jsonpatch.MergePatch(patch, stampDoc); err != nil {
			return nil, fmt.Errorf("failed to stamp actor: %w", err)
		}
	}

	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
	}
	return kc.PatchInstance(ctx, instance,
		ctrlclient.RawPatch(types.MergePatchType, patch),
		ctrlclient.FieldValidation(metav1.FieldValidationStrict),
	)
}

// DeleteInstance deletes an instance. If the deletionPolicy query parameter is
// provided, the instance's spec.deletionPolicy is patched before deletion so
// the controller sees the caller's intent (Cascade vs Orphan child resources).
func (h *k8sHandler) DeleteInstance(ctx context.Context, cluster, namespace, name string, params *api.DeleteInstanceParams) error {
	kc, err := h.connector(cluster)
	if err != nil {
		return err
	}
	instance, err := kc.GetInstance(ctx, types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil {
		return err
	}

	// Stamp the deleter on the object so the watch tombstone delivered to
	// the event normalizer carries their identity. If the deletion policy
	// also needs updating we fold both writes into a single Update.
	actorChanged := stampActor(ctx, instance)
	policyChanged := false
	if params != nil && params.DeletionPolicy != nil {
		policy := corev1alpha1.InstanceDeletionPolicy(*params.DeletionPolicy)
		if instance.Spec.DeletionPolicy != policy {
			if !instance.GetDeletionTimestamp().IsZero() {
				return echo.NewHTTPError(
					http.StatusConflict,
					fmt.Sprintf("cannot change deletion policy to %q: instance %q is already terminating with policy %q (changing policy after deletion starts is not supported)",
						policy, name, instance.Spec.DeletionPolicy),
				)
			}
			instance.Spec.DeletionPolicy = policy
			policyChanged = true
		}
	}
	if actorChanged || policyChanged {
		updated, err := kc.UpdateInstance(ctx, instance)
		if err != nil {
			return err
		}
		instance = updated
	}

	return kc.DeleteInstance(ctx, instance)
}

// GetInstanceConnection returns connection details for an instance by reading
// the connection Secret referenced in the Instance status.
func (h *k8sHandler) GetInstanceConnection(ctx context.Context, cluster, namespace, name string) (*api.InstanceConnectionDetails, error) {
	kc, err := h.connector(cluster)
	if err != nil {
		return nil, err
	}
	instance, err := kc.GetInstance(ctx, types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil {
		return nil, err
	}

	var secretName string
	if instance.Status.ConnectionSecretRef != nil {
		secretName = instance.Status.ConnectionSecretRef.Name
	}
	if secretName == "" {
		return nil, echo.NewHTTPError(
			http.StatusNotFound,
			fmt.Sprintf("connection details are not yet available for instance %q", name),
		)
	}

	secret, err := kc.GetSecret(ctx, types.NamespacedName{Namespace: namespace, Name: secretName})
	if err != nil {
		return nil, err
	}

	result := &api.InstanceConnectionDetails{}

	// Map well-known keys to struct fields
	if v, ok := secret.Data["type"]; ok {
		s := string(v)
		result.Type = &s
	}
	if v, ok := secret.Data["provider"]; ok {
		s := string(v)
		result.Provider = &s
	}
	if v, ok := secret.Data["host"]; ok {
		s := string(v)
		result.Host = &s
	}
	if v, ok := secret.Data["port"]; ok {
		s := string(v)
		result.Port = &s
	}
	if v, ok := secret.Data["username"]; ok {
		s := string(v)
		result.Username = &s
	}
	if v, ok := secret.Data["password"]; ok {
		s := string(v)
		result.Password = &s
	}
	if v, ok := secret.Data["uri"]; ok {
		s := string(v)
		result.Uri = &s
	}

	// Store any additional provider-specific keys
	wellKnownKeys := map[string]bool{
		"type": true, "provider": true, "host": true, "port": true,
		"username": true, "password": true, "uri": true,
	}
	for k, v := range secret.Data {
		if !wellKnownKeys[k] {
			result.Set(k, string(v))
		}
	}

	return result, nil
}
