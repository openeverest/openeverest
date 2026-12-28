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

package generate

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestReferenceDocMarkdown(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{
			name: "escapes HTML and emphasis outside code spans",
			in:   "creates <instance>-metrics when a pgaudit.* parameter is set, see `a <b> *c*`",
			want: "creates &lt;instance&gt;-metrics when a pgaudit.\\* parameter is set, see `a <b> *c*`",
		},
		{
			name: "indented lines after a blank line are code",
			in:   "records such as\n\n  hostssl db user 10.0.0.0/8 scram-sha-256\n  host    db all  all        reject\n\nThen # comments.",
			want: "records such as\n\n```text\nhostssl db user 10.0.0.0/8 scram-sha-256\nhost    db all  all        reject\n```\n\nThen # comments.",
		},
		{
			name: "bullets with continuations and nested bullets, ended by a plain line",
			in:   "Differences:\n* first\n  continued\n* names:\n  * 'a' - x\n  * 'b' - y\nAfter.",
			want: "Differences:\n- first\n  continued\n- names:\n  - 'a' - x\n  - 'b' - y\n\nAfter.",
		},
		{
			name: "a leading # is not a heading",
			in:   "# comments are ignored",
			want: "\\# comments are ignored",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := markdown(tt.in); got != tt.want {
				t.Errorf("markdown() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestReferenceDocTypeName(t *testing.T) {
	str := &apiextensionsv1.JSONSchemaProps{Type: "string"}
	tests := []struct {
		name string
		in   apiextensionsv1.JSONSchemaProps
		want string
	}{
		{"array", apiextensionsv1.JSONSchemaProps{Type: "array", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: str}}, "[]string"},
		{"map", apiextensionsv1.JSONSchemaProps{Type: "object", AdditionalProperties: &apiextensionsv1.JSONSchemaPropsOrBool{Schema: str}}, "map[string]string"},
		{"int or string", apiextensionsv1.JSONSchemaProps{XIntOrString: true}, "integer or string"},
		{"format", apiextensionsv1.JSONSchemaProps{Type: "string", Format: "date-time"}, "string (date-time)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := schemaTypeName(&tt.in); got != tt.want {
				t.Errorf("schemaTypeName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func refProvider(engine *apiextensionsv1.JSONSchemaProps) *oecorev1.Provider {
	p := &oecorev1.Provider{}
	p.Name = "provider-test"
	p.Spec.Components = map[string]oecorev1.Component{
		"engine": {Type: "postgresql", ParametersSchema: &common.ParametersSchema{OpenAPIV3Schema: engine}},
	}
	return p
}

// refInstanceSpec is a small stand-in for the spec of the Instance CRD.
func refInstanceSpec() *apiextensionsv1.JSONSchemaProps {
	open := apiextensionsv1.JSONSchemaProps{Type: "object", Description: "Provider-defined.", XPreserveUnknownFields: boolPtr(true)}
	return &apiextensionsv1.JSONSchemaProps{
		Type: "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"version":    {Type: "string", Description: "Version of the bundle."},
			"parameters": open,
			"topology": {Type: "object", Description: "Topology.", Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"type":       {Type: "string", Description: "Topology name."},
				"parameters": open,
			}},
			"components": {Type: "object", Description: "Components.", AdditionalProperties: &apiextensionsv1.JSONSchemaPropsOrBool{
				Schema: &apiextensionsv1.JSONSchemaProps{Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
					"type":       {Type: "string", Description: "Component type."},
					"replicas":   {Type: "integer", Description: "Number of replicas."},
					"parameters": open,
				}},
			}},
		},
	}
}

func boolPtr(b bool) *bool { return &b }

func TestReferenceDoc(t *testing.T) {
	p := refProvider(&apiextensionsv1.JSONSchemaProps{
		Type:     "object",
		Required: []string{"mode"},
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"mode": {Type: "string", Description: "Mode of the pool.", Enum: []apiextensionsv1.JSON{{Raw: []byte(`"session"`)}, {Raw: []byte(`"transaction"`)}}},
			"roles": {Type: "array", Description: "Roles to manage.", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: &apiextensionsv1.JSONSchemaProps{
				Type:       "object",
				Properties: map[string]apiextensionsv1.JSONSchemaProps{"name": {Type: "string", Description: "Name of the role."}},
			}}},
		},
	})
	p.Spec.DefaultVersion = "17"
	p.Spec.Versions = []oecorev1.VersionBundle{{Name: "17"}, {Name: "16"}}
	doc, err := renderReferenceDoc(p, nil, refInstanceSpec())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# provider-test reference",
		// Core fields, narrowed by the provider.
		"### `spec.version`\n\n`string` · default `\"17\"` · one of `17`, `16`\n\nVersion of the bundle.",
		// Fields every component has, once.
		"## Component fields\n\nSet in `spec.components.<name>` of an Instance",
		"### `spec.components.<name>.replicas`\n\n`integer`\n\nNumber of replicas.",
		// The provider's schema where the core leaves it open.
		"## Component engine (postgresql)\n\nSet in `spec.components.engine` of an Instance, whose `type` is `postgresql`.",
		"#### `spec.components.engine.parameters.mode`\n\n`string` · required · one of `session`, `transaction`\n\nMode of the pool.",
		"#### `spec.components.engine.parameters.roles[].name`\n\n`string`\n\nName of the role.",
	} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("missing %q in\n%s", want, doc)
		}
	}
}

func TestReferenceDocRejectsUndocumentedProviderFields(t *testing.T) {
	_, err := renderReferenceDoc(refProvider(&apiextensionsv1.JSONSchemaProps{
		Type: "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"bootstrap": {Type: "object", Description: "How it starts.", Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"name": {Type: "string"},
			}},
		},
	}), nil, refInstanceSpec())
	if err == nil || !strings.Contains(err.Error(), "Component engine (postgresql): spec.components.engine.parameters.bootstrap.name") {
		t.Fatalf("renderReferenceDoc() error = %v, want one naming bootstrap.name", err)
	}
}

func TestReferenceDocToleratesUndocumentedCoreFields(t *testing.T) {
	spec := refInstanceSpec()
	spec.Properties["undocumented"] = apiextensionsv1.JSONSchemaProps{Type: "string"}
	doc, err := renderReferenceDoc(refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"}), nil, spec)
	if err != nil {
		t.Fatalf("renderReferenceDoc() error = %v, want none: the core API's fields are not the provider's to document", err)
	}
	if !strings.Contains(string(doc), "### `spec.undocumented`") {
		t.Errorf("a core field without a description is missing from\n%s", doc)
	}
}

func TestReferenceDocInstanceSectionsSplicesBackupClassParameters(t *testing.T) {
	spec := refInstanceSpec()
	spec.Properties["backup"] = apiextensionsv1.JSONSchemaProps{Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
		"storages": {Type: "array", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: &apiextensionsv1.JSONSchemaProps{
			Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"schedules": {Type: "array", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
						"parameters": {Type: "object", XPreserveUnknownFields: boolPtr(true)},
					},
				}}},
			},
		}}},
	}}
	class := backupv1.BackupClass{}
	class.Spec.ParametersSchema = common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
		Type:       "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{"fullBackup": {Type: "boolean"}},
	}}
	_, err := renderReferenceDoc(refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"}), []backupv1.BackupClass{class}, spec)
	if err == nil || !strings.Contains(err.Error(), "spec.backup.storages[].schedules[].parameters.fullBackup") {
		t.Fatalf("renderReferenceDoc() error = %v, want the schedule parameter the BackupClass defines to be checked", err)
	}
}

func TestReferenceDocSeveralBackupClasses(t *testing.T) {
	schema := func(field string) common.ParametersSchema {
		return common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
			Type:       "object",
			Properties: map[string]apiextensionsv1.JSONSchemaProps{field: {Type: "string", Description: "A value."}},
		}}
	}
	var classes []backupv1.BackupClass
	for _, name := range []string{"first", "second"} {
		class := backupv1.BackupClass{}
		class.Name = name
		class.Spec.ParametersSchema = schema(name + "Schedule")
		pitr := schema(name + "PITR")
		class.Spec.ProviderManaged = &backupv1.ProviderManagedSpec{PITRParametersSchema: &pitr}
		classes = append(classes, class)
	}
	doc, err := renderReferenceDoc(refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"}), classes, refInstanceSpec())
	require.NoError(t, err)
	for _, name := range []string{"first", "second"} {
		assert.Contains(t, string(doc), "## BackupClass "+name+": backups")
		assert.Contains(t, string(doc), "`"+name+"Schedule`")
		assert.Contains(t, string(doc), "## BackupClass "+name+": point-in-time recovery")
		assert.Contains(t, string(doc), "`"+name+"PITR`")
	}
}

func TestReferenceDocSecretsAndConfigMaps(t *testing.T) {
	p := refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"})
	schema := &common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
		Type:       "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{"password": {Type: "string"}},
	}}
	p.Spec.Secrets = map[string]oecorev1.SecretDefinition{"users": {ParametersSchema: schema}, "empty": {}}
	p.Spec.ConfigMaps = map[string]oecorev1.ConfigMapDefinition{"tuning": {ParametersSchema: schema}}
	_, err := renderReferenceDoc(p, nil, refInstanceSpec())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Secret users: password")
	assert.Contains(t, err.Error(), "ConfigMap tuning: password")
	assert.NotContains(t, err.Error(), "Secret empty")
}

func TestReferenceDocComponentTypeChoice(t *testing.T) {
	p := refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"})
	p.Spec.Topologies = map[string]oecorev1.Topology{"ha": {Components: map[string]oecorev1.TopologyComponent{
		"engine": {SupportedFields: &common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
			Properties: map[string]apiextensionsv1.JSONSchemaProps{"type": {Enum: []apiextensionsv1.JSON{
				{Raw: []byte(`"postgresql"`)}, {Raw: []byte(`"other"`)},
			}}},
		}}},
	}}}
	doc, err := renderReferenceDoc(p, nil, refInstanceSpec())
	require.NoError(t, err)
	assert.Contains(t, string(doc), "| `ha` | `engine` | postgresql, other |  |")
	assert.Contains(t, string(doc), "whose `type` is `postgresql` or `other`.")
}

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

// TestWriteReferenceDoc renders a provider as generate holds it in memory,
// against the Instance CRD of the core this module requires.
func TestWriteReferenceDoc(t *testing.T) {
	object := func(field string) map[string]any {
		return map[string]any{"openAPIV3Schema": map[string]any{
			"type":       "object",
			"properties": map[string]any{field: map[string]any{"type": "string", "description": "A value."}},
		}}
	}
	spec := map[string]any{
		"defaultVersion": "1.0",
		"versions":       []any{map[string]any{"name": "1.0", "components": map[string]any{"engine": "1.0.1"}}},
		"componentTypes": map[string]any{"db": map[string]any{"versions": []any{map[string]any{"version": "1.0.1", "image": "db:1.0.1"}}}},
		"components":     map[string]any{"engine": map[string]any{"type": "db", "parametersSchema": object("engineSetting")}},
		"topologies": map[string]any{"standalone": map[string]any{
			"components":       map[string]any{"engine": map[string]any{}},
			"parametersSchema": object("topologySetting"),
		}},
		"parametersSchema": object("instanceSetting"),
	}
	class := []byte("metadata:\n  name: dump\nspec:\n  parametersSchema:\n    openAPIV3Schema:\n" +
		"      type: object\n      properties:\n        full:\n          type: boolean\n          description: Take a full backup.\n")

	out := filepath.Join(t.TempDir(), "docs", "reference.md")
	require.NoError(t, writeReferenceDoc(out, "test-db", spec, [][]byte{class}))
	got, err := os.ReadFile(out)
	require.NoError(t, err)

	require.NoError(t, writeReferenceDoc(out, "test-db", spec, [][]byte{class}))
	again, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(again), "the output is deterministic")

	// The golden file covers the part that does not change with the core.
	head, _, found := strings.Cut(string(got), "\n## Instance\n")
	require.True(t, found)
	golden := filepath.Join("testdata", "referencedoc.golden.md")
	if *updateGolden {
		require.NoError(t, os.WriteFile(golden, []byte(head), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, strings.ReplaceAll(string(want), "\r\n", "\n"), head)

	for _, field := range []string{
		"spec.parameters.instanceSetting",
		"spec.topology.parameters.topologySetting",
		"spec.components.engine.parameters.engineSetting",
		"spec.backup.storages[].schedules[].parameters.full",
	} {
		assert.Contains(t, string(got), "`"+field+"`")
	}
}

func supported(properties map[string]apiextensionsv1.JSONSchemaProps) *common.ParametersSchema {
	return &common.ParametersSchema{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{Properties: properties}}
}

func TestReferenceDocComponentFieldsFollowSupportedFields(t *testing.T) {
	one := float64(1)
	spec := refInstanceSpec()
	component := spec.Properties["components"].AdditionalProperties.Schema
	component.Properties["image"] = apiextensionsv1.JSONSchemaProps{Type: "string", Description: "Image to run."}
	component.Properties["replicas"] = apiextensionsv1.JSONSchemaProps{Type: "integer", Description: "Number of replicas."}

	p := refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"})
	p.Spec.ComponentTypes = map[string]oecorev1.ComponentType{"postgresql": {}, "pooler": {}}
	engine := oecorev1.TopologyComponent{SupportedFields: supported(map[string]apiextensionsv1.JSONSchemaProps{
		"replicas": {Minimum: &one},
		"type":     {},
	})}
	p.Spec.Topologies = map[string]oecorev1.Topology{
		"a": {Components: map[string]oecorev1.TopologyComponent{"engine": engine}},
		"b": {Components: map[string]oecorev1.TopologyComponent{"engine": engine}},
	}
	doc, err := renderReferenceDoc(p, nil, spec)
	require.NoError(t, err)
	got := string(doc)

	assert.Contains(t, got, "## Component engine in topologies a, b\n")
	assert.Contains(t, got, "[Component engine in topologies a, b](#component-engine-in-topologies-a-b)")
	section := got[strings.Index(got, "## Component engine in topologies"):]
	section = section[:strings.Index(section, "## Component engine (postgresql)")]
	assert.Contains(t, section, "### `spec.components.engine.replicas`\n\n`integer` · minimum 1")
	assert.NotContains(t, section, "image")
	assert.Contains(t, section, "one of `pooler`, `postgresql`")
	assert.Contains(t, got, "whose `type` is `postgresql` or `pooler`")
	assert.NotContains(t, got, "## Component fields")
}

func TestReferenceDocSupportedFieldsDescend(t *testing.T) {
	core := &apiextensionsv1.JSONSchemaProps{Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
		"scheduling": {Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"tolerations": {Type: "array"}, "nodeSelector": {Type: "object"},
		}},
		"storage": {Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{"size": {Type: "string"}}},
	}}
	got := supportedSchema(core, &apiextensionsv1.JSONSchemaProps{Properties: map[string]apiextensionsv1.JSONSchemaProps{
		"scheduling": {Properties: map[string]apiextensionsv1.JSONSchemaProps{"tolerations": {}}},
		"storage":    {},
		"unknown":    {},
	}})
	assert.Contains(t, got.Properties["scheduling"].Properties, "tolerations")
	assert.NotContains(t, got.Properties["scheduling"].Properties, "nodeSelector")
	assert.Contains(t, got.Properties["storage"].Properties, "size", "a declared property without properties accepts all beneath it")
	assert.NotContains(t, got.Properties, "unknown")
}

func TestReferenceDocUnrestrictedComponentsShareFields(t *testing.T) {
	p := refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"})
	p.Spec.Topologies = map[string]oecorev1.Topology{"a": {Components: map[string]oecorev1.TopologyComponent{"engine": {}}}}
	doc, err := renderReferenceDoc(p, nil, refInstanceSpec())
	require.NoError(t, err)
	assert.Contains(t, string(doc), "## Component fields\n\nSet in `spec.components.<name>` of an Instance, for every component the topology has.")
}

func TestReferenceDocMonitoringParameters(t *testing.T) {
	spec := refInstanceSpec()
	spec.Properties["monitoring"] = apiextensionsv1.JSONSchemaProps{Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
		"destinations": {Type: "array", Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: &apiextensionsv1.JSONSchemaProps{
			Type: "object", Properties: map[string]apiextensionsv1.JSONSchemaProps{
				"parameters": {Type: "object", Description: "Validated by the class.", XPreserveUnknownFields: boolPtr(true)},
			},
		}}},
	}}
	integration := func(field string) oecorev1.MonitoringIntegration {
		return oecorev1.MonitoringIntegration{InstanceParametersSchema: &common.ParametersSchema{
			OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
				Type:       "object",
				Properties: map[string]apiextensionsv1.JSONSchemaProps{field: {Type: "string"}},
			},
		}}
	}
	p := refProvider(&apiextensionsv1.JSONSchemaProps{Type: "object"})

	// A schema without descriptions is not an error: the contract's is not the provider's.
	p.Spec.Monitoring = &oecorev1.ProviderMonitoring{Integrations: map[string]oecorev1.MonitoringIntegration{"pmm": integration("serviceName")}}
	doc, err := renderReferenceDoc(p, nil, spec)
	require.NoError(t, err)
	assert.Contains(t, string(doc), "`spec.monitoring.destinations[].parameters.serviceName`")

	p.Spec.Monitoring.Integrations["other"] = integration("endpoint")
	doc, err = renderReferenceDoc(p, nil, spec)
	require.NoError(t, err)
	for _, want := range []string{
		"## Monitoring integration other\n", "## Monitoring integration pmm\n",
		"`spec.monitoring.destinations[].parameters.endpoint`", "`spec.monitoring.destinations[].parameters.serviceName`",
	} {
		assert.Contains(t, string(doc), want)
	}
}
