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
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// allowedComponentTypes returns the types an Instance may give the component
// name in a topology, as the provider runtime checks them: the type the
// Provider declares, unless the topology's supportedFields declare type, in
// which case its enum, or without one every type in the catalog.
func allowedComponentTypes(spec oecorev1.ProviderSpec, name string, c oecorev1.TopologyComponent) []string {
	declared := []string{spec.Components[name].Type}
	if c.SupportedFields == nil || c.SupportedFields.OpenAPIV3Schema == nil {
		return declared
	}
	property, ok := c.SupportedFields.OpenAPIV3Schema.Properties["type"]
	if !ok {
		return declared
	}
	if len(property.Enum) == 0 {
		return sortedKeys(spec.ComponentTypes)
	}
	types := make([]string, 0, len(property.Enum))
	for _, value := range property.Enum {
		var t string
		if json.Unmarshal(value.Raw, &t) == nil {
			types = append(types, t)
		}
	}
	return types
}

// supportedSchema is the part of core a topology supports: the properties
// declared has, with its constraints applied, and below a declared property
// that has properties of its own only those. A declared property with none
// accepts everything beneath it, as the provider runtime checks.
func supportedSchema(core, declared *apiextensionsv1.JSONSchemaProps) *apiextensionsv1.JSONSchemaProps {
	out := core.DeepCopy()
	out.Properties = map[string]apiextensionsv1.JSONSchemaProps{}
	for name, d := range declared.Properties {
		c, ok := core.Properties[name]
		if !ok {
			continue
		}
		out.Properties[name] = *supportedProperty(&c, &d)
	}
	var required []string
	for _, name := range slices.Concat(core.Required, declared.Required) {
		if _, ok := out.Properties[name]; ok && !slices.Contains(required, name) {
			required = append(required, name)
		}
	}
	out.Required = required
	return out
}

func supportedProperty(core, declared *apiextensionsv1.JSONSchemaProps) *apiextensionsv1.JSONSchemaProps {
	out := core.DeepCopy()
	if len(declared.Properties) > 0 {
		narrowed := supportedSchema(core, declared)
		out.Properties, out.Required = narrowed.Properties, narrowed.Required
	}
	if out.Description == "" {
		out.Description = declared.Description
	}
	if declared.Default != nil {
		out.Default = declared.Default
	}
	if len(declared.Enum) > 0 {
		out.Enum = declared.Enum
	}
	if declared.Pattern != "" {
		out.Pattern = declared.Pattern
	}
	if declared.Minimum != nil {
		out.Minimum = declared.Minimum
	}
	if declared.Maximum != nil {
		out.Maximum = declared.Maximum
	}
	if declared.MultipleOf != nil {
		out.MultipleOf = declared.MultipleOf
	}
	if declared.MinLength != nil {
		out.MinLength = declared.MinLength
	}
	if declared.MaxLength != nil {
		out.MaxLength = declared.MaxLength
	}
	if declared.MinItems != nil {
		out.MinItems = declared.MinItems
	}
	if declared.MaxItems != nil {
		out.MaxItems = declared.MaxItems
	}
	out.XValidations = append(out.XValidations, declared.XValidations...)
	return out
}

// componentSections are the core fields of a component, which a topology may
// restrict with the supportedFields it declares per component. Components
// whose topology declares none accept every field and share one section;
// the others have a section per component, for the topologies that support
// the same fields.
func componentSections(spec oecorev1.ProviderSpec, component *apiextensionsv1.JSONSchemaProps) []section {
	type group struct {
		key        string
		topologies []string
		schema     *apiextensionsv1.JSONSchemaProps
	}
	shared := len(spec.Topologies) == 0
	var restricted []section
	for _, name := range sortedKeys(spec.Components) {
		var groups []*group
		for _, topology := range sortedKeys(spec.Topologies) {
			member, ok := spec.Topologies[topology].Components[name]
			if !ok {
				continue
			}
			if member.SupportedFields == nil || member.SupportedFields.OpenAPIV3Schema == nil {
				shared = true
				continue
			}
			s := supportedSchema(component, member.SupportedFields.OpenAPIV3Schema)
			delete(s.Properties, "parameters")
			typeField := component.Properties["type"]
			restrict(&typeField, allowedComponentTypes(spec, name, member)...)
			s.Properties["type"] = typeField

			key := string(mustJSON(s))
			i := slices.IndexFunc(groups, func(g *group) bool { return g.key == key })
			if i < 0 {
				groups = append(groups, &group{key: key, schema: s})
				i = len(groups) - 1
			}
			groups[i].topologies = append(groups[i].topologies, topology)
		}
		for _, g := range groups {
			noun, where := "topology", "the topology"
			if len(g.topologies) > 1 {
				noun, where = "topologies", "each of these topologies"
			}
			list := strings.Join(g.topologies, ", ")
			restricted = append(restricted, section{
				title: fmt.Sprintf("Component %s in %s %s", name, noun, list),
				where: fmt.Sprintf("`spec.components.%s` of an Instance with `spec.topology.type` %s, the fields %s supports. "+
					"The provider rejects any other", name, strings.Join(wrapAll(g.topologies, "`"), " or "), where),
				schema: g.schema,
				prefix: fmt.Sprintf("spec.components.%s.", name),
			})
		}
	}

	var out []section
	if shared {
		where := "`spec.components.<name>` of an Instance, for every component the topology has"
		if len(restricted) > 0 {
			where = "`spec.components.<name>` of an Instance, for a component whose topology does not restrict its fields, " +
				"which accepts all of them. The sections that follow list the fields of the components it does"
		}
		out = append(out, section{
			title:  "Component fields",
			where:  where,
			schema: component.DeepCopy(),
			prefix: "spec.components.<name>.",
		})
	}
	return append(out, restricted...)
}

func wrapAll(values []string, quote string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = quote + v + quote
	}
	return out
}

// monitoringIntegrations are the sorted names of the integrations that publish
// a schema for the parameters of an Instance's destinations.
func monitoringIntegrations(spec oecorev1.ProviderSpec) []string {
	if spec.Monitoring == nil {
		return nil
	}
	var names []string
	for _, name := range sortedKeys(spec.Monitoring.Integrations) {
		if hasFields(spec.Monitoring.Integrations[name].InstanceParametersSchema) {
			names = append(names, name)
		}
	}
	return names
}

// monitoringSections are the parameters of an Instance's monitoring
// destinations, per integration, for when there are several. With one, the
// Instance section has them.
func monitoringSections(spec oecorev1.ProviderSpec) []section {
	names := monitoringIntegrations(spec)
	if len(names) < 2 {
		return nil
	}
	var out []section
	for _, name := range names {
		out = append(out, section{
			title: fmt.Sprintf("Monitoring integration %s", name),
			where: fmt.Sprintf("`spec.monitoring.destinations[].parameters` of an Instance, for a destination whose "+
				"MonitoringClass is of the integration `%s`", name),
			schema: spec.Monitoring.Integrations[name].InstanceParametersSchema.OpenAPIV3Schema,
			prefix: "spec.monitoring.destinations[].parameters.",
		})
	}
	return out
}
