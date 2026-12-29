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

// Package gitops recognises the GitOps controllers that apply an object, by
// the labels and annotations they set on it. The CLI's commands that write
// through kubeconfig check it, and so does the migration from v1.
package gitops

import (
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// The GitOps controllers whose marks Of recognises.
const (
	ArgoCD = "Argo CD"
	Flux   = "Flux"
	Fleet  = "Rancher Fleet"
)

const (
	// argoCDPrefix is the prefix of Argo CD's labels and annotations, such
	// as the tracking annotation argocd.argoproj.io/tracking-id.
	argoCDPrefix = "argocd.argoproj.io/"
	// argoCDTrackingLabel is the label Argo CD tracks what it applies with
	// by default before Argo CD 3.0.
	argoCDTrackingLabel = "app.kubernetes.io/instance"
	// argoCDTrackingAnnotation is the annotation Argo CD tracks what it
	// applies with when it tracks by annotation, the default since 3.0.
	argoCDTrackingAnnotation = argoCDPrefix + "tracking-id"
	// argoCDInstanceLabel is the label Argo CD's documentation suggests
	// tracking by when app.kubernetes.io/instance is taken.
	argoCDInstanceLabel = argoCDPrefix + "instance"
	// helmReleaseAnnotation is set by Helm on what it installs, which also
	// has argoCDTrackingLabel. Argo CD renders Helm charts without it.
	helmReleaseAnnotation = "meta.helm.sh/release-name"
)

// fieldManagers are the field managers GitOps controllers write as, in
// metadata.managedFields, by the controller that writes so, as their
// source sets them: Argo CD's ArgoCDSSAManager, for syncs with
// ServerSideApply=true; the controller name Flux's kustomize-controller
// applies as (ssa.Owner) and helm-controller sets as Helm's
// ManagedFieldsManager. Rancher Fleet sets none of its own: its agent
// writes as the name of its binary.
//
//nolint:gochecknoglobals // a table of constants
var fieldManagers = map[string]string{
	"argocd-controller":    ArgoCD,
	"kustomize-controller": Flux,
	"helm-controller":      Flux,
}

// fluxPrefixes are the prefixes of the labels Flux's controllers set on what
// they apply, such as kustomize.toolkit.fluxcd.io/name.
//
//nolint:gochecknoglobals // a table of constants
var fluxPrefixes = []string{"kustomize.toolkit.fluxcd.io/", "helm.toolkit.fluxcd.io/"}

// fleetPrefixes are the prefixes of the labels and annotations Rancher
// Fleet sets on what it deploys, such as objectset.rio.cattle.io/hash.
//
//nolint:gochecknoglobals // a table of constants
var fleetPrefixes = []string{"objectset.rio.cattle.io/", "fleet.cattle.io/"}

// Controller is a GitOps controller that applies an object, as the
// object's metadata shows.
type Controller struct {
	// Manager is ArgoCD, Flux or Fleet.
	Manager string `json:"manager"`
	// Mark is the label or annotation that shows it, e.g. "annotation
	// argocd.argoproj.io/tracking-id".
	Mark string `json:"mark"`
	// Object is, for a Helm release, the object of its manifest that
	// carries Mark, e.g. "Deployment everest-server".
	Object string `json:"object,omitempty"`
}

// Of returns the GitOps controller that applies the object of meta, or nil
// when its metadata shows none. Only Argo CD, Flux and Rancher Fleet
// are recognised: they keep reapplying what is in Git, while kubectl apply
// and Helm don't.
func Of(meta metav1.Object) *Controller {
	if meta == nil {
		return nil
	}
	if g := markOf(meta.GetLabels(), meta.GetAnnotations()); g != nil {
		return g
	}
	if label := TrackingLabel(meta); label != "" {
		return &Controller{
			Manager: ArgoCD,
			Mark:    "label " + label + ", which Argo CD tracks by default and other tools set too",
		}
	}
	return nil
}

// Marked returns the GitOps controller that applies the object of meta
// when the object carries a mark only that controller sets, or nil:
//
//   - Argo CD: its tracking annotation, argocd.argoproj.io/tracking-id, or
//     the label argocd.argoproj.io/instance. Its other annotations, such
//     as sync-options and hook, are set by charts too, the core chart
//     included, and its default tracking label is TrackingLabel's.
//   - Flux and Rancher Fleet: any label or annotation of theirs.
//   - Argo CD and Flux: an entry of metadata.managedFields written as the
//     field manager the controller sets (fieldManagers), such as Argo CD's
//     argocd-controller when it syncs with server-side apply.
//
// Of counts the labels and annotations, and TrackingLabel, but not the
// field managers.
func Marked(meta metav1.Object) *Controller {
	if meta == nil {
		return nil
	}
	for _, f := range meta.GetManagedFields() {
		if manager, ok := fieldManagers[f.Manager]; ok {
			return &Controller{Manager: manager, Mark: "field manager " + f.Manager}
		}
	}
	labels, annotations := meta.GetLabels(), meta.GetAnnotations()
	if _, ok := annotations[argoCDTrackingAnnotation]; ok {
		return &Controller{Manager: ArgoCD, Mark: "annotation " + argoCDTrackingAnnotation}
	}
	if _, ok := labels[argoCDInstanceLabel]; ok {
		return &Controller{Manager: ArgoCD, Mark: "label " + argoCDInstanceLabel}
	}
	for _, m := range []struct {
		manager  string
		prefixes []string
	}{
		{Flux, fluxPrefixes},
		{Fleet, fleetPrefixes},
	} {
		if k := keyWithPrefix(annotations, m.prefixes...); k != "" {
			return &Controller{Manager: m.manager, Mark: "annotation " + k}
		}
		if k := keyWithPrefix(labels, m.prefixes...); k != "" {
			return &Controller{Manager: m.manager, Mark: "label " + k}
		}
	}
	return nil
}

// TrackingLabel returns, as "app.kubernetes.io/instance=<value>", the label
// Argo CD tracks what it applies with by default before Argo CD 3.0, when
// the object of meta has it without the release annotation Helm sets on
// what it installs; or "". It is a hint, not a mark: kubectl apply of
// helm template's output, and other tools, set the label too.
func TrackingLabel(meta metav1.Object) string {
	if meta == nil {
		return ""
	}
	labels, annotations := meta.GetLabels(), meta.GetAnnotations()
	if labels[argoCDTrackingLabel] == "" || annotations[helmReleaseAnnotation] != "" {
		return ""
	}
	return argoCDTrackingLabel + "=" + labels[argoCDTrackingLabel]
}

// markOf returns the GitOps controller whose own labels or annotations are
// among labels and annotations, or nil.
func markOf(labels, annotations map[string]string) *Controller {
	for _, m := range []struct {
		manager  string
		prefixes []string
	}{
		{ArgoCD, []string{argoCDPrefix}},
		{Flux, fluxPrefixes},
		{Fleet, fleetPrefixes},
	} {
		if k := keyWithPrefix(annotations, m.prefixes...); k != "" {
			return &Controller{Manager: m.manager, Mark: "annotation " + k}
		}
		if k := keyWithPrefix(labels, m.prefixes...); k != "" {
			return &Controller{Manager: m.manager, Mark: "label " + k}
		}
	}
	return nil
}

// OfManifest returns the GitOps controller that applies the Helm release
// whose manifest is manifest, as the labels or annotations it sets
// on what it renders show: Flux's helm-controller and Fleet install charts
// with Helm, and add their marks with a post-renderer, which Helm stores in
// the manifest. Only their own marks count: the manifest has none of the
// annotations Helm adds as it installs, so the objects' instance labels tell
// nothing.
func OfManifest(manifest string) *Controller {
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			return nil // the end of the manifest, or what isn't an object
		}
		if obj == nil {
			continue
		}
		u := unstructured.Unstructured{Object: obj}
		if g := markOf(u.GetLabels(), u.GetAnnotations()); g != nil {
			g.Object = u.GetKind() + " " + u.GetName()
			return g
		}
	}
}

// String says which controller it is and how it shows, such as "Argo CD
// (annotation argocd.argoproj.io/tracking-id on Deployment
// openeverest-server)".
func (c Controller) String() string {
	s := c.Manager + " (" + c.Mark
	if c.Object != "" {
		s += " on " + c.Object
	}
	return s + ")"
}

// IsKey reports whether key, of a label when label is set and of an
// annotation otherwise, is a mark Of recognises: one of Argo CD's, Flux's
// or Rancher Fleet's, or the label Argo CD tracks by default before Argo
// CD 3.0. An object that keeps one stays part of what the GitOps
// controller applies, and goes when it prunes or deletes it.
func IsKey(key string, label bool) bool {
	if label && key == argoCDTrackingLabel {
		return true
	}
	for _, p := range slices.Concat([]string{argoCDPrefix}, fluxPrefixes, fleetPrefixes) {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// keyWithPrefix returns the first key of m, in order, with one of prefixes,
// or "".
func keyWithPrefix(m map[string]string, prefixes ...string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				return k
			}
		}
	}
	return ""
}
