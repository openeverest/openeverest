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

package gitops

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestOf(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		want        *Controller
	}{
		{name: "nothing"},
		{
			name:        "Argo CD's tracking annotation",
			annotations: map[string]string{"argocd.argoproj.io/tracking-id": "app:/Namespace:everest"},
			want:        &Controller{Manager: ArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"},
		},
		{
			name:   "Argo CD's custom tracking label",
			labels: map[string]string{"argocd.argoproj.io/instance": "app"},
			want:   &Controller{Manager: ArgoCD, Mark: "label argocd.argoproj.io/instance"},
		},
		{
			name:   "Argo CD's default tracking label",
			labels: map[string]string{"app.kubernetes.io/instance": "dbs"},
			want:   &Controller{Manager: ArgoCD, Mark: "label app.kubernetes.io/instance=dbs, which Argo CD tracks by default and other tools set too"},
		},
		{
			name:        "Helm's instance label",
			labels:      map[string]string{"app.kubernetes.io/instance": "everest", "app.kubernetes.io/managed-by": "Helm"},
			annotations: map[string]string{"meta.helm.sh/release-name": "everest"},
		},
		{
			name:   "Flux's Kustomization",
			labels: map[string]string{"kustomize.toolkit.fluxcd.io/name": "dbs", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"},
			want:   &Controller{Manager: Flux, Mark: "label kustomize.toolkit.fluxcd.io/name"},
		},
		{
			name:   "Flux's HelmRelease",
			labels: map[string]string{"helm.toolkit.fluxcd.io/name": "dbs"},
			want:   &Controller{Manager: Flux, Mark: "label helm.toolkit.fluxcd.io/name"},
		},
		{
			name:        "Flux, by annotation",
			annotations: map[string]string{"kustomize.toolkit.fluxcd.io/checksum": "x"},
			want:        &Controller{Manager: Flux, Mark: "annotation kustomize.toolkit.fluxcd.io/checksum"},
		},
		{
			name:        "Rancher Fleet",
			annotations: map[string]string{"objectset.rio.cattle.io/id": "default-dbs"},
			labels:      map[string]string{"objectset.rio.cattle.io/hash": "0123"},
			want:        &Controller{Manager: Fleet, Mark: "annotation objectset.rio.cattle.io/id"},
		},
		{
			name:   "Rancher Fleet, by its own label",
			labels: map[string]string{"fleet.cattle.io/bundle-name": "dbs"},
			want:   &Controller{Manager: Fleet, Mark: "label fleet.cattle.io/bundle-name"},
		},
		{
			name:        "kubectl apply",
			annotations: map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}"},
		},
		{
			name:   "v1's own label",
			labels: map[string]string{"app.kubernetes.io/managed-by": "everest"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			meta := &metav1.ObjectMeta{Labels: tc.labels, Annotations: tc.annotations}
			assert.Equal(t, tc.want, Of(meta))
		})
	}
	assert.Nil(t, Of(nil))
}

func TestOfManifest(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		manifest string
		want     *Controller
	}{
		"Helm alone": {manifest: `---
# Source: everest/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-server
  labels:
    app.kubernetes.io/instance: everest
`},
		"Flux's helm-controller": {
			manifest: `---
# Source: everest/templates/sa.yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: everest
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-server
  labels:
    helm.toolkit.fluxcd.io/name: everest
    helm.toolkit.fluxcd.io/namespace: flux-system
`,
			want: &Controller{Manager: Flux, Mark: "label helm.toolkit.fluxcd.io/name", Object: "Deployment everest-server"},
		},
		"Rancher Fleet": {
			manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  annotations:\n    objectset.rio.cattle.io/id: default-everest\n",
			want:     &Controller{Manager: Fleet, Mark: "annotation objectset.rio.cattle.io/id", Object: "ConfigMap c"},
		},
		"empty":               {},
		"not YAML":            {manifest: "\t: ["},
		"comments, no object": {manifest: "# Source: x\n---\n"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, OfManifest(tc.manifest))
		})
	}
}

func TestControllerString(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "Flux (label helm.toolkit.fluxcd.io/name)", Controller{Manager: Flux, Mark: "label helm.toolkit.fluxcd.io/name"}.String())
	assert.Equal(t, "Rancher Fleet (annotation objectset.rio.cattle.io/id on ConfigMap c)",
		Controller{Manager: Fleet, Mark: "annotation objectset.rio.cattle.io/id", Object: "ConfigMap c"}.String())
}

func TestMarked(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		// managers write the object, in metadata.managedFields.
		managers []string
		want     *Controller
	}{
		{name: "nothing"},
		{
			name:     "Argo CD's server-side apply",
			labels:   map[string]string{"app.kubernetes.io/instance": "oe"},
			managers: []string{"kube-controller-manager", "argocd-controller"},
			want:     &Controller{Manager: ArgoCD, Mark: "field manager argocd-controller"},
		},
		{name: "Flux's kustomize-controller as field manager", managers: []string{"kustomize-controller"}, want: &Controller{Manager: Flux, Mark: "field manager kustomize-controller"}},
		{name: "Flux's helm-controller as field manager", managers: []string{"helm-controller"}, want: &Controller{Manager: Flux, Mark: "field manager helm-controller"}},
		{
			name:     "kubectl apply --server-side, kubectl apply and Helm are no marks",
			labels:   map[string]string{"app.kubernetes.io/instance": "oe"},
			managers: []string{"kubectl", "kubectl-client-side-apply", "helm", "kubectl-edit"},
		},
		{name: "Fleet's agent writes as its binary's name, no mark", managers: []string{"fleetagent"}},
		{
			name:        "Argo CD's tracking annotation",
			annotations: map[string]string{"argocd.argoproj.io/tracking-id": "app:apps/Deployment:oe/openeverest-server"},
			want:        &Controller{Manager: ArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"},
		},
		{
			name:   "Argo CD's custom tracking label",
			labels: map[string]string{"argocd.argoproj.io/instance": "app"},
			want:   &Controller{Manager: ArgoCD, Mark: "label argocd.argoproj.io/instance"},
		},
		{
			name:        "Argo CD's annotations that charts set",
			annotations: map[string]string{"argocd.argoproj.io/sync-options": "Prune=false", "argocd.argoproj.io/hook": "PreDelete"},
		},
		{name: "Argo CD's default tracking label", labels: map[string]string{"app.kubernetes.io/instance": "oe"}},
		{
			name:   "Flux's kustomize-controller",
			labels: map[string]string{"kustomize.toolkit.fluxcd.io/name": "oe", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"},
			want:   &Controller{Manager: Flux, Mark: "label kustomize.toolkit.fluxcd.io/name"},
		},
		{
			name:   "Flux's helm-controller",
			labels: map[string]string{"app.kubernetes.io/instance": "oe", "helm.toolkit.fluxcd.io/name": "oe"},
			want:   &Controller{Manager: Flux, Mark: "label helm.toolkit.fluxcd.io/name"},
		},
		{
			name:   "Fleet's label",
			labels: map[string]string{"objectset.rio.cattle.io/hash": "abc"},
			want:   &Controller{Manager: Fleet, Mark: "label objectset.rio.cattle.io/hash"},
		},
		{
			name:        "Fleet's annotation",
			annotations: map[string]string{"objectset.rio.cattle.io/id": "default-oe"},
			want:        &Controller{Manager: Fleet, Mark: "annotation objectset.rio.cattle.io/id"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			meta := &metav1.ObjectMeta{Labels: tc.labels, Annotations: tc.annotations}
			for _, m := range tc.managers {
				meta.ManagedFields = append(meta.ManagedFields, metav1.ManagedFieldsEntry{Manager: m, Operation: metav1.ManagedFieldsOperationApply})
			}
			assert.Equal(t, tc.want, Marked(meta))
		})
	}
	assert.Nil(t, Marked(nil))
}

func TestTrackingLabel(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		want        string
	}{
		{name: "nothing"},
		{name: "the label", labels: map[string]string{"app.kubernetes.io/instance": "oe"}, want: "app.kubernetes.io/instance=oe"},
		{
			name:   "applied from helm template's output",
			labels: map[string]string{"app.kubernetes.io/instance": "oe", "app.kubernetes.io/managed-by": "Helm", "helm.sh/chart": "openeverest-2.0.0"},
			want:   "app.kubernetes.io/instance=oe",
		},
		{
			name:        "installed by Helm",
			labels:      map[string]string{"app.kubernetes.io/instance": "oe", "app.kubernetes.io/managed-by": "Helm"},
			annotations: map[string]string{"meta.helm.sh/release-name": "oe"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, TrackingLabel(&metav1.ObjectMeta{Labels: tc.labels, Annotations: tc.annotations}))
		})
	}
	assert.Empty(t, TrackingLabel(nil))
}

func TestIsKey(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		key   string
		label bool
		want  bool
	}{
		{key: "argocd.argoproj.io/tracking-id", want: true},
		{key: "argocd.argoproj.io/instance", label: true, want: true},
		{key: "app.kubernetes.io/instance", label: true, want: true},
		{key: "app.kubernetes.io/instance"},
		{key: "kustomize.toolkit.fluxcd.io/name", label: true, want: true},
		{key: "helm.toolkit.fluxcd.io/namespace", want: true},
		{key: "objectset.rio.cattle.io/id", want: true},
		{key: "fleet.cattle.io/bundle-id", label: true, want: true},
		{key: "meta.helm.sh/release-name"},
		{key: "app.kubernetes.io/name", label: true},
	}
	for _, tc := range testCases {
		assert.Equal(t, tc.want, IsKey(tc.key, tc.label), "%s, label %t", tc.key, tc.label)
	}
}
