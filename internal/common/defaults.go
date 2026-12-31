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

package common

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DefaultRBACData is the data of the openeverest-rbac ConfigMap that the
// controller and the server create when it is missing: RBAC off, and the
// admin user given the admin role for when it is turned on.
func DefaultRBACData() map[string]string {
	return map[string]string{
		"enabled":    "false",
		"policy.csv": fmt.Sprintf("g, %s, %s\n", EverestAdminUser, EverestAdminRole),
	}
}

// Helm's ownership metadata, which it checks before it adopts an object
// that exists already into a release.
const (
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
	managedByLabel                 = "app.kubernetes.io/managed-by"
	managedByHelm                  = "Helm"
)

// SetHelmRelease gives obj, which the server or the controller creates
// because it is missing, the ownership metadata of the Helm release named
// release in obj's namespace, so that the release adopts it the day its
// values start to render it: Helm refuses to create an object that exists
// without that metadata. Until then the release doesn't list it, so Helm
// leaves it alone. An empty release, as outside the chart, sets nothing.
func SetHelmRelease(obj metav1.Object, release string) {
	if release == "" {
		return
	}
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[managedByLabel] = managedByHelm
	obj.SetLabels(labels)
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[helmReleaseNameAnnotation] = release
	annotations[helmReleaseNamespaceAnnotation] = obj.GetNamespace()
	obj.SetAnnotations(annotations)
}
