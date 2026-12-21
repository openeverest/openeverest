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

package inventory

import (
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// The GitOps controllers whose marks GitOpsOf recognises.
const (
	GitOpsArgoCD = "Argo CD"
	GitOpsFlux   = "Flux"
	GitOpsFleet  = "Rancher Fleet"
)

const (
	// argoCDPrefix is the prefix of Argo CD's labels and annotations, such
	// as the tracking annotation argocd.argoproj.io/tracking-id.
	argoCDPrefix = "argocd.argoproj.io/"
	// argoCDTrackingLabel is the label Argo CD tracks what it applies with
	// by default before Argo CD 3.0.
	argoCDTrackingLabel = "app.kubernetes.io/instance"
	// helmReleaseAnnotation is set by Helm on what it installs, which also
	// has argoCDTrackingLabel. Argo CD renders Helm charts without it.
	helmReleaseAnnotation = "meta.helm.sh/release-name"
)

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

// GitOps is a GitOps controller that applies an object, as the object's
// metadata shows.
type GitOps struct {
	// Manager is GitOpsArgoCD, GitOpsFlux or GitOpsFleet.
	Manager string `json:"manager"`
	// Mark is the label or annotation that shows it, e.g. "annotation
	// argocd.argoproj.io/tracking-id".
	Mark string `json:"mark"`
	// Object is, for a Helm release, the object of its manifest that
	// carries Mark, e.g. "Deployment everest-server".
	Object string `json:"object,omitempty"`
}

// GitOpsOf returns the GitOps controller that applies the object of meta, or
// nil when its metadata shows none. Only Argo CD, Flux and Rancher Fleet
// are recognised: they keep reapplying what is in Git, while kubectl apply
// and Helm don't.
func GitOpsOf(meta metav1.Object) *GitOps {
	if meta == nil {
		return nil
	}
	if g := gitOpsMarkOf(meta.GetLabels(), meta.GetAnnotations()); g != nil {
		return g
	}
	labels, annotations := meta.GetLabels(), meta.GetAnnotations()
	if labels[argoCDTrackingLabel] != "" && annotations[helmReleaseAnnotation] == "" {
		return &GitOps{
			Manager: GitOpsArgoCD,
			Mark: "label " + argoCDTrackingLabel + "=" + labels[argoCDTrackingLabel] + ", which Argo CD tracks by default " +
				"and other tools set too",
		}
	}
	return nil
}

// gitOpsMarkOf returns the GitOps controller whose own labels or
// annotations are among labels and annotations, or nil.
func gitOpsMarkOf(labels, annotations map[string]string) *GitOps {
	for _, m := range []struct {
		manager  string
		prefixes []string
	}{
		{GitOpsArgoCD, []string{argoCDPrefix}},
		{GitOpsFlux, fluxPrefixes},
		{GitOpsFleet, fleetPrefixes},
	} {
		if k := keyWithPrefix(annotations, m.prefixes...); k != "" {
			return &GitOps{Manager: m.manager, Mark: "annotation " + k}
		}
		if k := keyWithPrefix(labels, m.prefixes...); k != "" {
			return &GitOps{Manager: m.manager, Mark: "label " + k}
		}
	}
	return nil
}

// gitOpsOfManifest returns the GitOps controller that applies the Helm
// release whose manifest is manifest, as the labels or annotations it sets
// on what it renders show: Flux's helm-controller and Fleet install charts
// with Helm, and add their marks with a post-renderer, which Helm stores in
// the manifest. Only their own marks count: the manifest has none of the
// annotations Helm adds as it installs, so the objects' instance labels tell
// nothing.
func gitOpsOfManifest(manifest string) *GitOps {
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
		if g := gitOpsMarkOf(u.GetLabels(), u.GetAnnotations()); g != nil {
			g.Object = u.GetKind() + " " + u.GetName()
			return g
		}
	}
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
