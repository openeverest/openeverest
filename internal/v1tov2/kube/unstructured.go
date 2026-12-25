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

package kube

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// IsNoKind reports whether err means that the cluster doesn't serve the kind,
// e.g. because its CRD isn't installed.
func IsNoKind(err error) bool {
	return meta.IsNoMatchError(err)
}

// List returns the objects of gvk in namespace, or in every namespace when
// namespace is "" or the kind is cluster-scoped. A kind the cluster doesn't
// serve has no objects.
func List(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, namespace string, opts ...client.ListOption) ([]unstructured.Unstructured, error) {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	opts = append([]client.ListOption{client.InNamespace(namespace)}, opts...)
	if err := c.List(ctx, l, opts...); err != nil {
		// A list is not found only when its resource isn't served, e.g.
		// because the CRD was deleted after the client discovered it.
		if IsNoKind(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}
		if namespace == "" {
			return nil, fmt.Errorf("list %s: %w", gvk.Kind, err)
		}
		return nil, fmt.Errorf("list %s in %s: %w", gvk.Kind, namespace, err)
	}
	return l.Items, nil
}

// Get returns the object of gvk named name in namespace. It returns the
// client's error unwrapped, so that apierrors.IsNotFound and IsNoKind apply.
func Get(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, namespace, name string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, u); err != nil {
		return nil, err
	}
	return u, nil
}
