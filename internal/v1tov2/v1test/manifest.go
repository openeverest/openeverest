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

package v1test

import (
	"fmt"
	"testing"

	"helm.sh/helm/v3/pkg/release"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// MonitoringNamespace is a namespace the v1 release of Rendered renders
// besides the system namespace.
const MonitoringNamespace = "everest-monitoring"

// renderedManifest is the manifest of the v1 release of Rendered: a few
// objects of each sort the migration treats apart.
const renderedManifest = `---
# Source: everest/templates/namespace.yaml
apiVersion: v1
kind: Namespace
metadata:
  name: everest-system
---
apiVersion: v1
kind: Namespace
metadata:
  name: everest-monitoring
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: databaseclusters.everest.percona.com
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-operator
  namespace: everest-system
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-server
---
apiVersion: v1
kind: Service
metadata:
  name: everest-operator-webhook-service
  namespace: everest-system
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: everest-operator-validating-webhook-configuration
---
apiVersion: v1
kind: Secret
metadata:
  name: everest-jwt
  namespace: everest-system
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: everest-settings
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: everest-gone
`

// uid returns a fixed UID for the object kind name.
func uid(kind, name string) types.UID {
	return types.UID(fmt.Sprintf("00000000-0000-4000-8000-%012x", hash(kind+"/"+name)))
}

func hash(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := range len(s) {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h & 0xffffffffffff
}

func objectMeta(kind, namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name, UID: uid(kind, namespace+"/"+name)}
}

// Rendered returns the installation of Installation whose v1 release
// renders its objects, live: the system namespace and another, v1's CRD
// of DatabaseClusters, its operator and server Deployments, the webhook
// configuration that calls the operator's Service, and platform Secrets
// and ConfigMaps. Every object has a UID.
func Rendered(t *testing.T) []client.Object {
	t.Helper()
	deployed := NewHelmRelease(ReleaseName, 2, release.StatusDeployed, Version)
	deployed.Manifest = renderedManifest
	objs := ReleaseSecrets(t, NewHelmRelease(ReleaseName, 1, release.StatusSuperseded, "1.17.0"), deployed)
	for _, o := range objs {
		o.SetUID(uid("Secret", o.GetName()))
	}
	for _, o := range Installation(t) {
		switch o := o.(type) {
		case *corev1.Secret, *corev1.ConfigMap:
			continue // the release records, written above, and the platform objects, below
		case *corev1.Namespace:
			if o.UID == "" {
				o.UID = uid("Namespace", "/"+o.Name)
			}
			objs = append(objs, o)
		default:
			objs = append(objs, o)
		}
	}
	replicas := int32(1)
	sideEffects := admissionregistrationv1.SideEffectClassNone
	crd := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": "databaseclusters.everest.percona.com"},
		"spec": map[string]any{
			"group": "everest.percona.com", "names": map[string]any{"kind": "DatabaseCluster"},
			"versions": []any{map[string]any{"name": "v1alpha1", "storage": true, "served": true}},
		},
	}}
	crd.SetUID(uid("CustomResourceDefinition", "/databaseclusters.everest.percona.com"))
	objs = append(objs,
		&corev1.Namespace{ObjectMeta: objectMeta("Namespace", "", MonitoringNamespace)},
		crd,
		&appsv1.Deployment{ObjectMeta: objectMeta("Deployment", SystemNamespace, "everest-operator"), Spec: appsv1.DeploymentSpec{Replicas: &replicas}},
		&appsv1.Deployment{ObjectMeta: objectMeta("Deployment", SystemNamespace, "everest-server"), Spec: appsv1.DeploymentSpec{Replicas: &replicas}},
		&corev1.Service{ObjectMeta: objectMeta("Service", SystemNamespace, "everest-operator-webhook-service")},
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: objectMeta("ValidatingWebhookConfiguration", "", "everest-operator-validating-webhook-configuration"),
			Webhooks: []admissionregistrationv1.ValidatingWebhook{{
				Name: "vdatabasecluster-v1alpha1.everest.percona.com", SideEffects: &sideEffects, AdmissionReviewVersions: []string{"v1"},
				ClientConfig: admissionregistrationv1.WebhookClientConfig{Service: &admissionregistrationv1.ServiceReference{
					Namespace: SystemNamespace, Name: "everest-operator-webhook-service",
				}},
			}},
		},
		&corev1.Secret{ObjectMeta: objectMeta("Secret", SystemNamespace, "everest-jwt"), Data: map[string][]byte{"id_rsa": []byte("key")}},
		&corev1.Secret{ObjectMeta: objectMeta("Secret", SystemNamespace, "everest-accounts"), Data: map[string][]byte{
			"users.yaml": []byte("admin:\n  passwordHash: not-a-real-hash\n  enabled: true\n  capabilities:\n  - login\n"),
		}},
		&corev1.ConfigMap{ObjectMeta: objectMeta("ConfigMap", SystemNamespace, "everest-settings"), Data: make(map[string]string)},
		&corev1.ConfigMap{ObjectMeta: objectMeta("ConfigMap", SystemNamespace, "everest-rbac"), Data: map[string]string{
			"enabled": "false", "policy.csv": "p, role:admin, *, *, *\ng, admin, role:admin\n",
		}},
	)
	for _, o := range objs {
		if o.GetUID() == "" {
			o.SetUID(uid(fmt.Sprintf("%T", o), o.GetNamespace()+"/"+o.GetName()))
		}
	}
	return objs
}
