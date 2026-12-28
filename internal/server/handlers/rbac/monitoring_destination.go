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
	"reflect"
	"slices"

	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// UpdateMonitoringDestination updates a monitoring destination, gated by RBAC.
// It also requires read on the class it references and, when the update
// changes spec, use on every Secret the updated destination references,
// including those it already referenced: pointing a destination at another
// endpoint while keeping its Secret sends the Secret's contents there. An
// update of labels or annotations only needs no use.
func (h *rbacHandler) UpdateMonitoringDestination(ctx context.Context, cluster, namespace, name string, destination *monitoringv1alpha1.MonitoringDestination) (*monitoringv1alpha1.MonitoringDestination, error) {
	object := rbac.ClusterNamespacedObjectName(cluster, namespace, name)
	if err := h.require(ctx, rbac.ResourceMonitoringDestinations, rbac.ActionUpdate, object); err != nil {
		return nil, err
	}
	var denied denials
	if err := denied.add(h.monitoringClassReadable(ctx, cluster, namespace, destination)); err != nil {
		return nil, err
	}
	stored, err := h.next.GetMonitoringDestination(ctx, cluster, namespace, name)
	if err != nil {
		return nil, err
	}
	if !sameSpec(stored.Spec, destination.Spec) {
		refs := secretRefs(destination.Spec.Authentication, destination.Spec.TLS)
		if err := denied.add(h.enforceUseSecrets(ctx, cluster, namespace, refs, refs)); err != nil {
			return nil, err
		}
	} else if destination.GetResourceVersion() == "" {
		// The use check was skipped because spec matches this version: pin
		// the write to it, so a spec change landing in between can't be
		// reverted unchecked. A caller-supplied version is left alone: the
		// API server rejects it if it is not the current one.
		destination.SetResourceVersion(stored.GetResourceVersion())
	}
	if err := denied.err(); err != nil {
		return nil, err
	}
	return h.next.UpdateMonitoringDestination(ctx, cluster, namespace, name, destination)
}

// monitoringClassReadable is a hook of createMonitoringDestination and
// updateMonitoringDestination: the caller must read the class the
// destination references.
func (h *rbacHandler) monitoringClassReadable(ctx context.Context, cluster, _ string, destination *monitoringv1alpha1.MonitoringDestination) error {
	class := rbac.ClusterObjectName(cluster, destination.Spec.ClassRef.Name)
	return h.requireRef(ctx, "spec.classRef.name", rbac.ResourceMonitoringClasses, rbac.ActionRead, class)
}

// secretRef is a Secret a spec names, and the path of the field naming it.
type secretRef struct {
	field, name string
}

// secretRefs returns the Secrets a spec with auth and tls names, each once.
func secretRefs(auth apicommon.Authentication, tls *apicommon.TLSConfig) []secretRef {
	var refs []secretRef
	if ref := auth.CredentialsSecretRef; ref != nil {
		refs = append(refs, secretRef{field: "spec.authentication.credentialsSecretRef.name", name: ref.Name})
	}
	if tls != nil && tls.CA != nil && tls.CA.SecretKeyRef != nil {
		name := tls.CA.SecretKeyRef.Name
		if !slices.ContainsFunc(refs, func(ref secretRef) bool { return ref.name == name }) {
			refs = append(refs, secretRef{field: "spec.tls.ca.secretKeyRef.name", name: name})
		}
	}
	return refs
}

// enforceUseSecrets requires use on each Secret refs names in namespace. A
// denial names only the Secrets in named, those the request named.
func (h *rbacHandler) enforceUseSecrets(ctx context.Context, cluster, namespace string, refs, named []secretRef) error {
	var denied denials
	for _, ref := range refs {
		secret := rbac.ClusterNamespacedObjectName(cluster, namespace, ref.name)
		use := grant{reason: handlers.ReasonReferenceNotPermitted, field: ref.field, unnamed: !slices.Contains(named, ref)}
		if err := denied.add(h.check(ctx, use, rbac.ResourceSecrets, rbac.ActionUse, secret)); err != nil {
			return err
		}
	}
	return denied.err()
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
