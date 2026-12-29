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

package chart

import (
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
)

// The naming rule of OpenEverest 2 (#4189) for the objects core creates:
// fixed names, openeverest-<component>[-<purpose>], whatever the release is
// called.
var openeverestName = regexp.MustCompile(`^openeverest(-|$)`)

// exemptName reports whether obj is named by another rule of #4189: an
// admission policy, or its binding, is <name>.<group>, and a class keeps the
// name of its technology.
func exemptName(obj *unstructured.Unstructured) bool {
	switch obj.GetKind() {
	case "ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding":
		return regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*\.openeverest\.io$`).MatchString(obj.GetName())
	case "BackupStorageClass":
		return obj.GetName() == "s3"
	}
	return false
}

// kindNames lists the objects of m as kind/name, sorted.
func kindNames(m manifests) []string {
	out := make([]string, 0, len(m))
	for _, obj := range m {
		out = append(out, obj.GetKind()+"/"+obj.GetName())
	}
	slices.Sort(out)
	return out
}

// optionsOn turns on every option that renders objects the defaults don't
// (from Shreyash Neeraj's review of #4358), and optionObjects lists them, so
// a chart change can't drop one from TestObjectNamesSayOpenEverest unseen.
func optionsOn() map[string]any {
	return map[string]any{
		"networkPolicy": map[string]any{"enabled": true},
		"ingress":       map[string]any{"enabled": true},
		// The chart refuses the Plugin Hub with the server's TLS on.
		"plugins": map[string]any{"hub": map[string]any{"enabled": false}},
		"server": map[string]any{
			"replicas": 2, "jwtKey": "k", "initialAdminPassword": "Passw0rd12345",
			"rbac":    map[string]any{"enabled": true},
			"oidc":    map[string]any{"issuerUrl": "https://idp.example.com", "clientId": "x"},
			"metrics": map[string]any{"enabled": true},
			"tls": map[string]any{"enabled": true, "certificate": map[string]any{
				"create": true, "issuer": map[string]any{"name": "ca"},
			}},
		},
	}
}

func optionObjects() []string {
	return []string{
		"Certificate/openeverest-server-tls",
		"ClusterRole/openeverest-server-metrics-auth",
		"ClusterRoleBinding/openeverest-server-metrics-auth",
		"ConfigMap/openeverest-rbac",
		"ConfigMap/openeverest-settings",
		"Ingress/openeverest-server",
		"NetworkPolicy/openeverest-controller",
		"NetworkPolicy/openeverest-server",
		"PodDisruptionBudget/openeverest-server",
		"Secret/openeverest-initial-admin-password",
		"Secret/openeverest-jwt",
		"Service/openeverest-server-metrics",
	}
}

func TestObjectNamesSayOpenEverest(t *testing.T) {
	t.Parallel()

	for name, values := range map[string]func() map[string]any{
		"defaults":   func() map[string]any { return map[string]any{} },
		"options on": optionsOn,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m, _ := renderRelease(t, randomName("rel-"), randomName("oe-"), values())
			require.NotEmpty(t, m)
			for _, obj := range m {
				if exemptName(obj) {
					continue
				}
				assert.Regexp(t, openeverestName, obj.GetName(), "%s %s, from %s", obj.GetKind(), obj.GetName(), obj.GetAnnotations()[sourceAnnotation])
			}
			if name == "options on" {
				assert.Subset(t, kindNames(m), optionObjects())
			}

			// The names are fixed: the release's name changes none of them.
			other, _ := renderRelease(t, randomName("rel-"), randomName("oe-"), values())
			assert.Equal(t, kindNames(m), kindNames(other))
		})
	}
}

// A migrated install keeps v1's names on exactly what the closed list of
// #4189 names: the everest Service and v1's TLS Secret, in everest-system.
// Everything else the chart renders is named as on a fresh install.
func TestMigratedInstallKeepsOnlyClosedListNames(t *testing.T) {
	t.Parallel()

	fresh, _ := renderRelease(t, "openeverest", platform.SystemNamespace, map[string]any{})
	for _, v1 := range []map[string]any{
		{},
		{"server": map[string]any{"tls": map[string]any{"enabled": true}}},
	} {
		values, _ := platform.CoreValues(v1)
		m, _ := renderRelease(t, "openeverest", platform.SystemNamespace, values)

		var kept []string
		for _, obj := range m {
			if !exemptName(obj) && !openeverestName.MatchString(obj.GetName()) {
				kept = append(kept, obj.GetKind()+"/"+obj.GetName())
			}
		}
		assert.Equal(t, []string{"Service/everest"}, kept, "v1 values %v", v1)

		// Only the server's Service is renamed.
		want := slices.DeleteFunc(kindNames(fresh), func(s string) bool { return s == "Service/openeverest-server" })
		got := slices.DeleteFunc(kindNames(m), func(s string) bool { return s == "Service/everest" })
		assert.Equal(t, want, got, "v1 values %v", v1)

		if !tlsEnabled(values) {
			continue
		}
		server := one[appsv1.Deployment](t, m, "Deployment", "openeverest-server")
		assert.Equal(t, []string{"everest-server-tls"}, secretVolumes(server.Spec.Template.Spec), "v1 values %v", v1)
	}
}

func tlsEnabled(values map[string]any) bool {
	server, _ := values["server"].(map[string]any)
	tls, _ := server["tls"].(map[string]any)
	on, _ := tls["enabled"].(bool)
	return on
}

func secretVolumes(pod corev1.PodSpec) []string {
	var out []string
	for _, v := range pod.Volumes {
		if v.Secret != nil {
			out = append(out, v.Secret.SecretName)
		}
	}
	return out
}

// The Deployments select their pods by labels that name no release or
// version, and no object says the v1 tooling manages it.
func TestSelectorLabels(t *testing.T) {
	t.Parallel()

	m, _ := renderRelease(t, randomName("rel-"), randomName("oe-"), map[string]any{})
	for name, component := range map[string]string{"openeverest-server": "server", "openeverest-controller": "controller"} {
		d := one[appsv1.Deployment](t, m, "Deployment", name)
		want := map[string]string{"app.kubernetes.io/name": "openeverest", "app.kubernetes.io/component": component}
		assert.Equal(t, want, d.Spec.Selector.MatchLabels, name)
		assert.Equal(t, "openeverest", d.Spec.Template.Labels["app.kubernetes.io/part-of"], name)
	}
	for _, obj := range m {
		assert.NotEqual(t, "everest", obj.GetLabels()["app.kubernetes.io/managed-by"], "%s %s", obj.GetKind(), obj.GetName())
	}
}
