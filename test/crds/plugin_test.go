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

package crds_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	extensionsv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
)

// TestPluginState checks the state a Plugin is stored with, and that a
// typed Go client can disable a plugin: with the bool this replaced, the
// client omitted false and the API server defaulted it back to true.
func TestPluginState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		state  any
		stored string
		denied string
	}{
		{name: "omitted", stored: "Enabled"},
		{name: "Enabled", state: "Enabled", stored: "Enabled"},
		{name: "Disabled", state: "Disabled", stored: "Disabled"},
		{name: "an unknown state", state: "Suspended", denied: `spec.state: Unsupported value: "Suspended"`},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := pluginObject(map[string]any{"displayName": "SQL Explorer"})
			if tt.state != nil {
				set(tt.state, "state")(specOf(t, obj))
			}
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
			if tt.denied != "" {
				return
			}
			got, _, err := unstructured.NestedString(specOf(t, obj), "state")
			require.NoError(t, err)
			assert.Equal(t, tt.stored, got)
		})
	}

	t.Run("disabled by a typed client", func(t *testing.T) {
		t.Parallel()

		obj := pluginObject(map[string]any{"displayName": "SQL Explorer"})
		require.NoError(t, c.Create(t.Context(), obj))
		typed := &extensionsv1.Plugin{}
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), typed))
		require.True(t, typed.Spec.IsEnabled())

		typed.Spec.State = extensionsv1.PluginStateDisabled
		require.NoError(t, c.Update(t.Context(), typed))
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), typed))
		assert.False(t, typed.Spec.IsEnabled())
	})
}

func pluginObject(spec map[string]any) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	obj.SetGroupVersionKind(extensionsv1.GroupVersion.WithKind("Plugin"))
	obj.SetGenerateName("plugin-")
	return obj
}

// TestPluginBackend checks that a backend sets exactly one way to reach it,
// and that an external one is an https URL without user info.
func TestPluginBackend(t *testing.T) {
	t.Parallel()

	const (
		exactlyOne = "exactly one of serviceRef or externalUrl is required"
		badURL     = "spec.backend.externalUrl: Invalid value"
	)
	service := map[string]any{"namespace": "everest-system", "name": "sql-explorer", "port": int64(8080)}
	tests := []struct {
		name    string
		backend map[string]any
		denied  string
	}{
		{name: "a Service", backend: map[string]any{"serviceRef": service}},
		{name: "an https URL", backend: map[string]any{"externalUrl": "https://sql-explorer.example.com"}},
		{name: "an https URL with a port and a path", backend: map[string]any{"externalUrl": "https://sql-explorer.example.com:8443/api"}},
		{name: "both", backend: map[string]any{"serviceRef": service, "externalUrl": "https://sql-explorer.example.com"}, denied: exactlyOne},
		{name: "neither", backend: map[string]any{}, denied: exactlyOne},
		{name: "an http URL", backend: map[string]any{"externalUrl": "http://sql-explorer.example.com"}, denied: badURL},
		{name: "user info", backend: map[string]any{"externalUrl": "https://admin@sql-explorer.example.com"}, denied: badURL},
		{name: "no host", backend: map[string]any{"externalUrl": "https:///path"}, denied: badURL},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := pluginObject(map[string]any{"displayName": "SQL Explorer", "backend": tt.backend})
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestPluginReferences checks the Service and ServiceAccount a plugin
// references are valid names in a valid namespace.
func TestPluginReferences(t *testing.T) {
	t.Parallel()

	service := func(namespace, name string) map[string]any {
		return map[string]any{"backend": map[string]any{"serviceRef": map[string]any{"namespace": namespace, "name": name, "port": int64(8080)}}}
	}
	serviceAccount := func(namespace, name string) map[string]any {
		return map[string]any{"access": map[string]any{"workload": map[string]any{"serviceAccountRef": map[string]any{"namespace": namespace, "name": name}}}}
	}
	tests := []struct {
		name   string
		spec   map[string]any
		denied string
	}{
		{name: "a Service", spec: service("everest-system", "sql-explorer")},
		{name: "a Service named with a dot", spec: service("everest-system", "sql.explorer"), denied: `spec.backend.serviceRef.name: Invalid value: "sql.explorer"`},
		{name: "a Service named with a leading digit", spec: service("everest-system", "1sql"), denied: `spec.backend.serviceRef.name: Invalid value: "1sql"`},
		{name: "a Service with a long name", spec: service("everest-system", "s"+strings.Repeat("q", 63)), denied: "spec.backend.serviceRef.name: Too long"},
		{name: "a Service without a namespace", spec: service("", "sql-explorer"), denied: "spec.backend.serviceRef.namespace: Invalid value"},
		{name: "a Service in a bad namespace", spec: service("Everest", "sql-explorer"), denied: `spec.backend.serviceRef.namespace: Invalid value: "Everest"`},
		{name: "a ServiceAccount", spec: serviceAccount("everest-system", "sql-explorer.daemon")},
		{name: "a ServiceAccount without a name", spec: serviceAccount("everest-system", ""), denied: "spec.access.workload.serviceAccountRef.name: Invalid value"},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.spec["displayName"] = "SQL Explorer"
			assertDenied(t, c.Create(t.Context(), pluginObject(tt.spec)), tt.denied)
		})
	}
}

// TestPluginLists checks the bounds of the Plugin's lists and that a
// provider is listed once.
func TestPluginLists(t *testing.T) {
	t.Parallel()

	points := func(n int) []any {
		out := make([]any, 0, n)
		for range n {
			out = append(out, map[string]any{"type": "clusterDetailTab", "label": "SQL"})
		}
		return out
	}
	permissions := func(n int) []any {
		out := make([]any, 0, n)
		for i := range n {
			out = append(out, map[string]any{"verb": "read", "resource": fmt.Sprintf("resource-%d", i)})
		}
		return out
	}
	tests := []struct {
		name   string
		spec   map[string]any
		denied string
	}{
		{name: "64 extension points", spec: map[string]any{"frontend": map[string]any{"extensionPoints": points(64)}}},
		{name: "65 extension points", spec: map[string]any{"frontend": map[string]any{"extensionPoints": points(65)}}, denied: "spec.frontend.extensionPoints: Too many"},
		{
			name: "a provider listed twice",
			spec: map[string]any{"frontend": map[string]any{"extensionPoints": []any{map[string]any{
				"type": "clusterDetailTab", "providers": []any{"percona-server-mongodb", "percona-server-mongodb"},
			}}}},
			denied: `spec.frontend.extensionPoints[0].providers[1]: Duplicate value: "percona-server-mongodb"`,
		},
		{name: "64 delegated permissions", spec: map[string]any{"access": map[string]any{"delegated": map[string]any{"permissions": permissions(64)}}}},
		{name: "65 delegated permissions", spec: map[string]any{"access": map[string]any{"delegated": map[string]any{"permissions": permissions(65)}}}, denied: "spec.access.delegated.permissions: Too many"},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.spec["displayName"] = "SQL Explorer"
			assertDenied(t, c.Create(t.Context(), pluginObject(tt.spec)), tt.denied)
		})
	}
}

// TestPluginName checks that a Plugin is named by the canonical plugin
// name of spec 003 §7.1, which its routes, tokens and RBAC objects use.
func TestPluginName(t *testing.T) {
	t.Parallel()

	const denied = "a Plugin name must be a lowercase letter followed by at most 62 lowercase letters, digits and hyphens"
	tests := []struct {
		name   string
		plugin string
		denied string
	}{
		{name: "lowercase letters and hyphens", plugin: "sql-explorer"},
		{name: "a digit", plugin: "explorer2"},
		{name: "63 characters", plugin: "p" + strings.Repeat("a", 62)},
		{name: "64 characters", plugin: "p" + strings.Repeat("a", 63), denied: denied},
		{name: "a leading digit", plugin: "2explorer", denied: denied},
		{name: "a dot", plugin: "sql.explorer", denied: denied},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := pluginObject(map[string]any{"displayName": "SQL Explorer"})
			obj.SetGenerateName("")
			obj.SetName(tt.plugin)
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
			assert.Equal(t, tt.denied == "", extensionsv1.IsValidPluginName(tt.plugin), "IsValidPluginName must agree with the CRD")
		})
	}
}

// TestPluginFormats checks the formats of the Plugin's strings.
func TestPluginFormats(t *testing.T) {
	t.Parallel()

	point := func(fields map[string]any) map[string]any {
		ep := map[string]any{"type": "route", "label": "SQL"}
		maps.Copy(ep, fields)
		return map[string]any{"frontend": map[string]any{"extensionPoints": []any{ep}}}
	}
	tests := []struct {
		name   string
		spec   map[string]any
		denied string
	}{
		{name: "a SemVer version", spec: map[string]any{"version": "1.2.0-rc.1+build.5"}},
		{name: "a v prefix", spec: map[string]any{"version": "v1.2.0"}, denied: `spec.version: Invalid value: "v1.2.0"`},
		{name: "a partial version", spec: map[string]any{"version": "1.2"}, denied: `spec.version: Invalid value: "1.2"`},

		{name: "a range of two comparators", spec: map[string]any{"compatibleHostVersions": ">=2.0.0 <3.0.0"}},
		{name: "a caret range", spec: map[string]any{"compatibleUiContractVersions": "^18.0.0"}},
		{name: "alternatives", spec: map[string]any{"compatibleHostVersions": "~2.1.0 || >=2.3.0-alpha.1"}},
		{name: "an empty range", spec: map[string]any{"compatibleHostVersions": ""}},
		{name: "a partial range", spec: map[string]any{"compatibleHostVersions": ">=2.0"}, denied: "spec.compatibleHostVersions: Invalid value"},
		{name: "a wildcard range", spec: map[string]any{"compatibleUiContractVersions": "18.x"}, denied: "spec.compatibleUiContractVersions: Invalid value"},
		{name: "a space after the operator", spec: map[string]any{"compatibleHostVersions": ">= 2.0.0"}, denied: "spec.compatibleHostVersions: Invalid value"},

		{name: "a bundle path", spec: map[string]any{"frontend": map[string]any{"bundlePath": "/static/js/main.4f2a.js"}}},
		{name: "a relative bundle path", spec: map[string]any{"frontend": map[string]any{"bundlePath": "main.js"}}, denied: "spec.frontend.bundlePath: Invalid value"},
		{name: "a .. bundle path segment", spec: map[string]any{"frontend": map[string]any{"bundlePath": "/static/../main.js"}}, denied: "spec.frontend.bundlePath: Invalid value"},
		{name: "a bundle path query", spec: map[string]any{"frontend": map[string]any{"bundlePath": "/main.js?v=1"}}, denied: "spec.frontend.bundlePath: Invalid value"},

		{name: "an SRI hash", spec: map[string]any{"frontend": map[string]any{"bundleIntegrity": "sha384-" + strings.Repeat("A", 64)}}},
		{name: "an SRI hash of another algorithm", spec: map[string]any{"frontend": map[string]any{"bundleIntegrity": "md5-" + strings.Repeat("A", 22) + "=="}}, denied: "spec.frontend.bundleIntegrity: Invalid value"},

		{name: "an unknown extension point type", spec: point(map[string]any{"type": "themeOverride"}), denied: `spec.frontend.extensionPoints[0].type: Unsupported value: "themeOverride"`},
		{name: "a route path", spec: point(map[string]any{"path": "/sql-explorer"})},
		{name: "a tab slug", spec: point(map[string]any{"type": "clusterDetailTab", "path": "sql-explorer"})},
		{name: "a provider catalog", spec: point(map[string]any{"type": "providerCatalog", "label": "Plugin Hub", "path": "/providers"})},
		{name: "a provider catalog on the plugin's page", spec: point(map[string]any{"type": "providerCatalog", "label": "Plugin Hub"})},
		{name: "a relative provider catalog path", spec: point(map[string]any{"type": "providerCatalog", "path": "providers"}), denied: "a providerCatalog path must start with /"},
		{name: "a provider catalog path out of the plugin", spec: point(map[string]any{"type": "providerCatalog", "path": "/../../settings"}), denied: "spec.frontend.extensionPoints[0].path: Invalid value"},
		{name: "the old extensionCatalog type", spec: point(map[string]any{"type": "extensionCatalog"}), denied: `spec.frontend.extensionPoints[0].type: Unsupported value: "extensionCatalog"`},
		{name: "a .. path segment", spec: point(map[string]any{"path": "/sql/../admin"}), denied: "spec.frontend.extensionPoints[0].path: Invalid value"},
		{name: "a long label", spec: point(map[string]any{"label": strings.Repeat("a", 64)}), denied: "spec.frontend.extensionPoints[0].label: Too long"},
		{name: "a Provider name", spec: point(map[string]any{"providers": []any{"percona-server-mongodb"}})},
		{name: "an upper-case Provider name", spec: point(map[string]any{"providers": []any{"Percona"}}), denied: `spec.frontend.extensionPoints[0].providers[0]: Invalid value: "Percona"`},
	}

	c, _ := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tt.spec["displayName"] = "SQL Explorer"
			assertDenied(t, c.Create(t.Context(), pluginObject(tt.spec)), tt.denied)
		})
	}
}
