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
)

// The GitOps controllers whose marks GitOpsOf recognises.
const (
	GitOpsArgoCD = "Argo CD"
	GitOpsFlux   = "Flux"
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

// GitOps is a GitOps controller that applies an object, as the object's
// metadata shows.
type GitOps struct {
	// Manager is GitOpsArgoCD or GitOpsFlux.
	Manager string `json:"manager"`
	// Mark is the label or annotation that shows it, e.g. "annotation
	// argocd.argoproj.io/tracking-id".
	Mark string `json:"mark"`
}

// GitOpsOf returns the GitOps controller that applies the object of meta, or
// nil when its metadata shows none. Only Argo CD and Flux are recognised:
// they keep reapplying what is in Git, while kubectl apply and Helm don't.
func GitOpsOf(meta metav1.Object) *GitOps {
	if meta == nil {
		return nil
	}
	annotations, labels := meta.GetAnnotations(), meta.GetLabels()
	if k := keyWithPrefix(annotations, argoCDPrefix); k != "" {
		return &GitOps{Manager: GitOpsArgoCD, Mark: "annotation " + k}
	}
	if k := keyWithPrefix(labels, argoCDPrefix); k != "" {
		return &GitOps{Manager: GitOpsArgoCD, Mark: "label " + k}
	}
	if k := keyWithPrefix(labels, fluxPrefixes...); k != "" {
		return &GitOps{Manager: GitOpsFlux, Mark: "label " + k}
	}
	if k := keyWithPrefix(annotations, fluxPrefixes...); k != "" {
		return &GitOps{Manager: GitOpsFlux, Mark: "annotation " + k}
	}
	if labels[argoCDTrackingLabel] != "" && annotations[helmReleaseAnnotation] == "" {
		return &GitOps{Manager: GitOpsArgoCD, Mark: "label " + argoCDTrackingLabel + "=" + labels[argoCDTrackingLabel]}
	}
	return nil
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
