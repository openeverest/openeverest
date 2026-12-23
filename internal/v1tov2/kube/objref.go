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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ObjRef names one object, down to its UID: the object the tool recorded,
// not another one created since under the same name.
type ObjRef struct {
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	Namespace  string    `json:"namespace,omitempty"`
	Name       string    `json:"name"`
	UID        types.UID `json:"uid,omitempty"`
}

// RefOf returns the reference of obj, whose kind must be set, as it is on
// unstructured objects and on objects read with a typed client's scheme.
func RefOf(obj client.Object) ObjRef {
	gvk := obj.GetObjectKind().GroupVersionKind()
	return ObjRef{
		APIVersion: gvk.GroupVersion().String(),
		Kind:       gvk.Kind,
		Namespace:  obj.GetNamespace(),
		Name:       obj.GetName(),
		UID:        obj.GetUID(),
	}
}

// GroupVersionKind returns the kind of the object r names.
func (r ObjRef) GroupVersionKind() schema.GroupVersionKind {
	return schema.FromAPIVersionAndKind(r.APIVersion, r.Kind)
}

// Key returns namespace/name, or name for a cluster-scoped object.
func (r ObjRef) Key() string {
	if r.Namespace == "" {
		return r.Name
	}
	return r.Namespace + "/" + r.Name
}

// String names r in messages, e.g. "Secret db-a/creds (uid 7d3…)".
func (r ObjRef) String() string {
	if r.UID == "" {
		return fmt.Sprintf("%s %s", r.Kind, r.Key())
	}
	return fmt.Sprintf("%s %s (uid %s)", r.Kind, r.Key(), r.UID)
}
