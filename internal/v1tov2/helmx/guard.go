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

package helmx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"helm.sh/helm/v3/pkg/postrender"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// ErrObjectsExist is the error of a fresh Install that would write over
// objects that exist already, e.g. a v1 leftover with a v2 object's name.
// Helm itself adopts an object whose release annotations match, as v1's
// do, since v1 and v2 share the release name and namespace.
var ErrObjectsExist = errors.New("objects the chart renders exist already")

// maxListed is how many objects an error lists.
const maxListed = 10

// protectedKinds are never deleted with a release: deleting a Namespace
// deletes all it holds, a CRD all its objects, a PVC its data.
func protectedKind(kind string) bool {
	switch kind {
	case "Namespace", "CustomResourceDefinition", "PersistentVolumeClaim":
		return true
	default:
		return false
	}
}

// live returns the live state of the objects of objs that exist, the
// namespaced ones without a namespace being in namespace. A kind the
// cluster doesn't serve has no objects.
func (c *Client) live(ctx context.Context, namespace string, objs []*unstructured.Unstructured) ([]*unstructured.Unstructured, error) {
	dc, err := c.discovery()
	if err != nil {
		return nil, err
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(dc)
	dyn, err := dynamic.NewForConfig(c.cfg)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}
	var out []*unstructured.Unstructured
	for _, u := range objs {
		gvk := u.GroupVersionKind()
		m, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if meta.IsNoMatchError(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("map %s: %w", gvk, err)
		}
		var r dynamic.ResourceInterface = dyn.Resource(m.Resource)
		if m.Scope.Name() == meta.RESTScopeNameNamespace {
			ns := u.GetNamespace()
			if ns == "" {
				ns = namespace
			}
			r = dyn.Resource(m.Resource).Namespace(ns)
		}
		got, err := r.Get(ctx, u.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s %s: %w", u.GetKind(), key(u), err)
		}
		out = append(out, got)
	}
	return out, nil
}

func key(u *unstructured.Unstructured) string {
	if u.GetNamespace() == "" {
		return u.GetName()
	}
	return u.GetNamespace() + "/" + u.GetName()
}

func describe(objs []*unstructured.Unstructured) string {
	names := make([]string, 0, min(len(objs), maxListed))
	for i, u := range objs {
		if i == maxListed {
			names = append(names, fmt.Sprintf("and %d more", len(objs)-maxListed))
			break
		}
		names = append(names, u.GetKind()+" "+key(u))
	}
	return strings.Join(names, ", ")
}

// freshInstall is the post-renderer of a fresh install without
// TakeOwnership: it runs next, if any, marks every object as installed by
// release, and fails, wrapping ErrObjectsExist, when any of them exists
// already. Helm runs it before it writes the release record, so a refusal
// leaves nothing to recover.
type freshInstall struct {
	ctx       context.Context //nolint:containedctx // Helm's post-renderers take no context.
	c         *Client
	namespace string
	release   string
	next      postrender.PostRenderer
}

func (f *freshInstall) Run(rendered *bytes.Buffer) (*bytes.Buffer, error) {
	if f.next != nil {
		var err error
		if rendered, err = f.next.Run(rendered); err != nil {
			return nil, err
		}
	}
	objs, err := decode(rendered)
	if err != nil {
		return nil, err
	}
	existing, err := f.c.live(f.ctx, f.namespace, objs)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		return nil, fmt.Errorf("%w: %s; delete them or find what left them, then run again", ErrObjectsExist, describe(existing))
	}
	for _, u := range objs {
		a := u.GetAnnotations()
		if a == nil {
			a = make(map[string]string)
		}
		a[state.InstalledByAnnotation] = f.release
		u.SetAnnotations(a)
	}
	return encode(objs)
}

// checkOurs returns an error, wrapping ErrNotOurs, unless every object of
// the manifest of the release name that exists was created by its install:
// marked with InstalledByAnnotation, and of no protected kind.
func (c *Client) checkOurs(ctx context.Context, namespace, name, manifest string) error {
	objs, err := DecodeManifest(manifest)
	if err != nil {
		return err
	}
	existing, err := c.live(ctx, namespace, objs)
	if err != nil {
		return err
	}
	var notOurs []*unstructured.Unstructured
	for _, u := range existing {
		if protectedKind(u.GetKind()) || u.GetAnnotations()[state.InstalledByAnnotation] != name {
			notOurs = append(notOurs, u)
		}
	}
	if len(notOurs) > 0 {
		return fmt.Errorf("%w: uninstalling %s/%s would delete objects its install didn't create, or that are never deleted: %s",
			ErrNotOurs, namespace, name, describe(notOurs),
		)
	}
	return nil
}
