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

package reconciler

import (
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/config/crd/bases"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

// TestValidSourcesSatisfyStatusSchema feeds validMetrics, validConnections
// and validLogs every edge the Instance CRD's schema of
// status.monitoring.sources draws, and checks what they let through against
// that schema. An entry the schema rejects fails the whole status write, so
// each one must be dropped here first.
func TestValidSourcesSatisfyStatusSchema(t *testing.T) {
	t.Parallel()

	spec := &v1alpha1.ProviderSpec{
		ComponentTypes: map[string]v1alpha1.ComponentType{"pxc": {Kind: "mysql"}},
		Components:     map[string]v1alpha1.Component{"engine": {Type: "pxc"}},
		Monitoring: &v1alpha1.ProviderMonitoring{
			ComponentTypes: map[string]v1alpha1.MonitoringComponentType{
				"pxc": {
					Metrics:    v1alpha1.MetricsSourceExporter,
					Connection: v1alpha1.ConnectionSupported,
					Logs: &v1alpha1.MonitoringComponentLogs{
						Source: v1alpha1.LogsSourceSidecar,
						Types:  []v1alpha1.MonitoringLogType{{Type: "server"}, {Type: "audit", Sensitive: true}},
					},
				},
			},
		},
	}
	in := &v1alpha1.Instance{}
	in.Name = "orders"
	selector := map[string]string{controller.InstanceLabel: "orders", controller.ComponentLabel: "engine"}
	credentials := []v1alpha1.MonitoringCredential{{
		Profile:   v1alpha1.CredentialProfileMonitor,
		SecretRef: common.SecretRef{Name: "orders-monitor"},
	}}

	metric := func(mutate func(*v1alpha1.MetricsEndpoint)) v1alpha1.MetricsEndpoint {
		ep := v1alpha1.MetricsEndpoint{Component: "engine", PodSelector: selector, Port: intstr.FromInt32(9104)}
		mutate(&ep)
		return ep
	}
	connection := func(mutate func(*v1alpha1.ConnectionEndpoint)) v1alpha1.ConnectionEndpoint {
		ep := v1alpha1.ConnectionEndpoint{Component: "engine", PodSelector: selector, Container: "pxc", Port: intstr.FromInt32(3306)}
		mutate(&ep)
		return ep
	}
	stream := func(mutate func(*v1alpha1.LogStream)) v1alpha1.LogStream {
		ls := v1alpha1.LogStream{
			Component: "engine", PodSelector: selector, Container: "pxc",
			Types: []string{"server", "audit"}, Format: v1alpha1.LogFormatText, MultilineStart: `^\d{4}-`,
		}
		mutate(&ls)
		return ls
	}
	keep := func(*v1alpha1.LogStream) {}

	computed := &v1alpha1.MonitoringSources{
		Credentials: credentials,
		Metrics: []v1alpha1.MetricsEndpoint{
			metric(func(*v1alpha1.MetricsEndpoint) {}),
			metric(func(ep *v1alpha1.MetricsEndpoint) { ep.Scheme = "https" }),
			metric(func(ep *v1alpha1.MetricsEndpoint) { ep.Scheme = "ftp" }),
			metric(func(ep *v1alpha1.MetricsEndpoint) { ep.PodSelector = make(map[string]string) }),
			metric(func(ep *v1alpha1.MetricsEndpoint) { ep.Kind = "Not A Kind" }),
			metric(func(ep *v1alpha1.MetricsEndpoint) {
				ep.Auth = &v1alpha1.MetricsEndpointAuth{CredentialProfile: "ghost"}
			}),
		},
		Connections: []v1alpha1.ConnectionEndpoint{
			connection(func(*v1alpha1.ConnectionEndpoint) {}),
			connection(func(ep *v1alpha1.ConnectionEndpoint) { ep.PodSelector = make(map[string]string) }),
			connection(func(ep *v1alpha1.ConnectionEndpoint) { ep.Kind = "Not A Kind" }),
			connection(func(ep *v1alpha1.ConnectionEndpoint) {
				ep.Auth = &v1alpha1.MetricsEndpointAuth{CredentialProfile: "ghost"}
			}),
		},
		Logs: []v1alpha1.LogStream{
			stream(keep),
			stream(func(ls *v1alpha1.LogStream) {
				ls.Container, ls.Types = "json", []string{"server"}
				ls.Format, ls.MultilineStart = v1alpha1.LogFormatJSON, ""
			}),
			stream(func(ls *v1alpha1.LogStream) { ls.Container = strings.Repeat("c", 63) }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container = strings.Repeat("c", 64) }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container = "" }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Types = "dup", []string{"server", "server"} }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Types = "none", nil }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Types = "upper", []string{"Server"} }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Format = "fmt", "logfmt" }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Format = "jsonml", v1alpha1.LogFormatJSON }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.MultilineStart = "long", "^"+strings.Repeat("a", 256) }),
			stream(func(ls *v1alpha1.LogStream) {
				ls.Container, ls.MultilineStart = "longest", "^"+strings.Repeat("a", 255)
			}),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.PodSelector = "nosel", make(map[string]string) }),
			stream(func(ls *v1alpha1.LogStream) { ls.Container, ls.Kind = "kind", "Not A Kind" }),
		},
	}

	schema := sourcesStatusSchema(t)
	require.NotEmpty(t, schema.validate(t, computed), "the inputs exercise no schema rule")

	validated := &v1alpha1.MonitoringSources{
		Credentials: credentials,
		Metrics:     validMetrics(in, spec, credentials, computed.Metrics, logr.Discard()),
		Connections: validConnections(in, spec, credentials, computed.Connections, logr.Discard()),
		Logs:        validLogs(in, spec, computed.Logs, logr.Discard()),
	}
	assert.Empty(t, schema.validate(t, validated))
	assert.Len(t, validated.Metrics, 2)
	assert.Len(t, validated.Connections, 1)
	assert.Len(t, validated.Logs, 4)
}

// statusSchema validates values the way the API server validates a custom
// resource against its CRD schema: OpenAPI rules, list types and CEL rules.
type statusSchema struct {
	structural *structuralschema.Structural
	openAPI    apiextensionsvalidation.SchemaValidator
	cel        *cel.Validator
}

// sourcesStatusSchema compiles the Instance CRD's schema of
// status.monitoring.sources.
func sourcesStatusSchema(t *testing.T) *statusSchema {
	t.Helper()
	data, err := bases.CRDs.ReadFile("core.openeverest.io_instances.yaml")
	require.NoError(t, err)
	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, yaml.Unmarshal(data, crd))
	require.Len(t, crd.Spec.Versions, 1)
	sources := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["status"].Properties["monitoring"].Properties["sources"]
	require.NotEmpty(t, sources.Properties, "status.monitoring.sources has no schema")

	internal := &apiextensions.JSONSchemaProps{}
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(&sources, internal, nil))
	structural, err := structuralschema.NewStructural(internal)
	require.NoError(t, err)
	openAPI, _, err := apiextensionsvalidation.NewSchemaValidator(internal)
	require.NoError(t, err)
	return &statusSchema{
		structural: structural,
		openAPI:    openAPI,
		cel:        cel.NewValidator(structural, false, celconfig.PerCallLimit),
	}
}

func (s *statusSchema) validate(t *testing.T, sources *v1alpha1.MonitoringSources) field.ErrorList {
	t.Helper()
	value, err := runtime.DefaultUnstructuredConverter.ToUnstructured(sources)
	require.NoError(t, err)
	path := field.NewPath("status", "monitoring", "sources")
	errs := apiextensionsvalidation.ValidateCustomResource(path, value, s.openAPI)
	errs = append(errs, listtype.ValidateListSetsAndMaps(path, s.structural, value)...)
	celErrs, _ := s.cel.Validate(t.Context(), path, s.structural, value, nil, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}
