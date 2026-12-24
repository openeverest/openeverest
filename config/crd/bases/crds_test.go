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

package bases_test

import (
	"encoding/base64"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/config/crd/bases"
)

// specSchema checks values against the spec schema of a CRD the way the API
// server checks a new custom resource: the OpenAPI value validations, then
// the x-kubernetes-validations rules.
type specSchema struct {
	structural *structuralschema.Structural
	openAPI    apiextensionsvalidation.SchemaValidator
	cel        *cel.Validator
}

func crdSpecSchema(t *testing.T, file string) *specSchema {
	t.Helper()
	data, err := bases.CRDs.ReadFile(file)
	require.NoError(t, err)
	crd := new(apiextensionsv1.CustomResourceDefinition)
	require.NoError(t, yaml.Unmarshal(data, crd))
	require.Len(t, crd.Spec.Versions, 1)
	spec, ok := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
	require.True(t, ok, "%s has no spec", file)

	internal := new(apiextensions.JSONSchemaProps)
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(&spec, internal, nil))
	structural, err := structuralschema.NewStructural(internal)
	require.NoError(t, err)
	openAPI, _, err := apiextensionsvalidation.NewSchemaValidator(internal)
	require.NoError(t, err)
	return &specSchema{
		structural: structural,
		openAPI:    openAPI,
		cel:        cel.NewValidator(structural, false, celconfig.PerCallLimit),
	}
}

func (s *specSchema) validate(t *testing.T, spec map[string]any) field.ErrorList {
	t.Helper()
	path := field.NewPath("spec")
	errs := apiextensionsvalidation.ValidateCustomResource(path, spec, s.openAPI)
	celErrs, _ := s.cel.Validate(t.Context(), path, s.structural, spec, nil, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}

// assertRejects asserts errs is empty when want is, and otherwise that one
// of errs contains want.
func assertRejects(t *testing.T, errs field.ErrorList, want string) {
	t.Helper()
	if want == "" {
		assert.Empty(t, errs)
		return
	}
	assert.Contains(t, errs.ToAggregate().Error(), want)
}

// image returns size bytes that start with header.
func image(header string, size int) []byte {
	return append([]byte(header), make([]byte, size-len(header))...)
}

const (
	pngHeader  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	webpHeader = "RIFF\x00\x00\x00\x00WEBPVP8L"
)

func dataURL(mediaType string, data []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// iconDataCases are the iconData values every CRD that has the field must
// accept, or reject with an error that contains want.
func iconDataCases(t *testing.T) []struct {
	name  string
	value string
	want  string
} {
	t.Helper()
	fromImage := func(image []byte) string {
		icon, err := common.IconDataFromImage(image)
		require.NoError(t, err)
		return string(icon)
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	return []struct {
		name  string
		value string
		want  string
	}{
		{name: "PNG", value: fromImage(image(pngHeader, 1000))},
		{name: "WebP", value: fromImage(image(webpHeader, 1000))},
		{name: "PNG of 16 KiB", value: fromImage(image(pngHeader, common.IconDataMaxBytes))},
		{name: "WebP of 16 KiB", value: fromImage(image(webpHeader, common.IconDataMaxBytes))},
		{name: "PNG of 16 KiB and 1 byte", value: dataURL("image/png", image(pngHeader, common.IconDataMaxBytes+1)), want: "must hold at most 16 KiB (16384 bytes) of image data"},
		{name: "WebP of 16 KiB and 2 bytes", value: dataURL("image/webp", image(webpHeader, common.IconDataMaxBytes+2)), want: "must hold at most 16 KiB (16384 bytes) of image data"},
		{name: "PNG of 16 KiB and 3 bytes", value: dataURL("image/png", image(pngHeader, common.IconDataMaxBytes+3)), want: "Too long"},
		{name: "PNG of 64 KiB", value: dataURL("image/png", image(pngHeader, 64*1024)), want: "Too long"},
		{name: "SVG", value: dataURL("image/svg+xml", svg), want: "should match"},
		{name: "SVG labelled PNG", value: dataURL("image/png", svg), want: "must be a PNG or WebP image"},
		{name: "SVG labelled WebP", value: dataURL("image/webp", svg), want: "must be a PNG or WebP image"},
		{name: "JPEG", value: dataURL("image/jpeg", []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01")), want: "should match"},
		{name: "WebP labelled PNG", value: dataURL("image/png", image(webpHeader, 100)), want: "must be a PNG or WebP image"},
		{name: "PNG labelled WebP", value: dataURL("image/webp", image(pngHeader, 100)), want: "must be a PNG or WebP image"},
		{name: "RIFF that is not WebP", value: dataURL("image/webp", image("RIFF\x00\x00\x00\x00WAVEfmt ", 100)), want: "must be a PNG or WebP image"},
		{name: "not base64", value: "data:image/png;base64,iVBORw0KGgo!!!", want: "should match"},
		{name: "unpadded base64", value: strings.TrimRight(fromImage(image(pngHeader, 100)), "="), want: "should match"},
		{name: "no data", value: "data:image/png;base64,", want: "should match"},
		{name: "URL", value: "https://example.com/icon.png", want: "should match"},
		{name: "path", value: "/icon.png", want: "should match"},
	}
}

func TestProviderSpec(t *testing.T) {
	t.Parallel()
	s := crdSpecSchema(t, "core.openeverest.io_providers.yaml")

	t.Run("identity", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, s.validate(t, make(map[string]any)))
		assert.Empty(t, s.validate(t, map[string]any{
			"displayName": strings.Repeat("a", 63),
			"description": strings.Repeat("a", 1024),
			"vendor":      strings.Repeat("a", 63),
			"iconData":    dataURL("image/png", image(pngHeader, 100)),
		}))
		for _, f := range []struct {
			name string
			max  int
		}{{"displayName", 63}, {"description", 1024}, {"vendor", 63}} {
			assert.NotEmpty(t, s.validate(t, map[string]any{f.name: strings.Repeat("a", f.max+1)}), f.name)
		}
	})

	for _, tt := range iconDataCases(t) {
		t.Run("iconData/"+tt.name, func(t *testing.T) {
			t.Parallel()
			assertRejects(t, s.validate(t, map[string]any{"iconData": tt.value}), tt.want)
		})
	}
}

func TestPluginSpec(t *testing.T) {
	t.Parallel()
	s := crdSpecSchema(t, "extensions.openeverest.io_plugins.yaml")
	plugin := func(fields map[string]any) map[string]any {
		spec := map[string]any{"displayName": "Plugin Hub"}
		maps.Copy(spec, fields)
		return spec
	}
	withExtensionPointIcon := func(icon string) map[string]any {
		return plugin(map[string]any{"frontend": map[string]any{"extensionPoints": []any{
			map[string]any{"type": "sidebarItem", "label": "Plugin Hub", "path": "/plugin-hub", "icon": icon},
		}}})
	}

	t.Run("lengths", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, s.validate(t, plugin(map[string]any{
			"displayName": strings.Repeat("a", 63),
			"description": strings.Repeat("a", 1024),
		})))
		assert.NotEmpty(t, s.validate(t, plugin(map[string]any{"displayName": strings.Repeat("a", 64)})))
		assert.NotEmpty(t, s.validate(t, plugin(map[string]any{"description": strings.Repeat("a", 1025)})))
	})

	for _, tt := range iconDataCases(t) {
		t.Run("iconData/"+tt.name, func(t *testing.T) {
			t.Parallel()
			assertRejects(t, s.validate(t, plugin(map[string]any{"iconData": tt.value})), tt.want)
		})
	}

	// spec.icon and the extension points' icon are paths the plugin proxy
	// serves from the plugin's backend. Every plugin chart sets "/icon.png".
	icons := []struct {
		icon  string
		valid bool
	}{
		{icon: "/icon.png", valid: true},
		{icon: "icon.png", valid: true},
		{icon: "/static/img/icon-24x24.webp", valid: true},
		{icon: "/v1/clusters/main/plugins/plugin-hub/icon.png", valid: true},
		{icon: ".well-known/icon.png", valid: true},
		{icon: "/..icon.png", valid: true},
		{icon: "/static/.../icon.png", valid: true},
		{icon: "https://cdn.example.com/icon.png"},
		{icon: "http://example.com/icon.png"},
		{icon: "//cdn.example.com/icon.png"},
		{icon: "data:image/png;base64,iVBORw0KGgo="},
		{icon: "javascript:alert(1)"},
		{icon: "/icon.png?v=1"},
		{icon: "/icon.png#x"},
		{icon: "/icon%2Epng"},
		{icon: "/../other-plugin/icon.png"},
		{icon: "../icon.png"},
		{icon: "/static/./icon.png"},
		{icon: "/static/.."},
		{icon: "."},
		{icon: "/static/"},
		{icon: "/"},
		{icon: "/" + strings.Repeat("a", 255)},
	}
	for _, tt := range icons {
		t.Run("icon/"+tt.icon, func(t *testing.T) {
			t.Parallel()
			for name, spec := range map[string]map[string]any{
				"spec.icon":                          plugin(map[string]any{"icon": tt.icon}),
				"spec.frontend.extensionPoints.icon": withExtensionPointIcon(tt.icon),
			} {
				errs := s.validate(t, spec)
				if tt.valid {
					assert.Empty(t, errs, name)
				} else {
					assert.NotEmpty(t, errs, name)
				}
			}
		})
	}
}

// TestClassIdentityLengths checks the limits on displayName and description
// of the kinds that had them before Provider.
func TestClassIdentityLengths(t *testing.T) {
	t.Parallel()
	for _, file := range []string{
		"backup.openeverest.io_backupclasses.yaml",
		"backup.openeverest.io_backupstorageclasses.yaml",
		"monitoring.openeverest.io_monitoringclasses.yaml",
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			data, err := bases.CRDs.ReadFile(file)
			require.NoError(t, err)
			crd := new(apiextensionsv1.CustomResourceDefinition)
			require.NoError(t, yaml.Unmarshal(data, crd))
			spec := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
			for name, want := range map[string]int64{"displayName": 63, "description": 1024} {
				prop, ok := spec.Properties[name]
				require.True(t, ok, name)
				require.NotNil(t, prop.MaxLength, name)
				assert.Equal(t, want, *prop.MaxLength, name)
			}
		})
	}
}

// TestIconDataMarkers checks the maxLength of every iconData in the CRDs
// against common.IconDataMaxLength, as markers cannot reference constants.
func TestIconDataMarkers(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"core.openeverest.io_providers.yaml", "extensions.openeverest.io_plugins.yaml"} {
		data, err := bases.CRDs.ReadFile(file)
		require.NoError(t, err)
		crd := new(apiextensionsv1.CustomResourceDefinition)
		require.NoError(t, yaml.Unmarshal(data, crd))
		prop := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["iconData"]
		require.NotNil(t, prop.MaxLength, file)
		assert.Equal(t, int64(common.IconDataMaxLength), *prop.MaxLength, file)
	}
}
