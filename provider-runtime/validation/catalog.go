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

package validation

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation/field"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// checkCatalog checks the topology, components and versions an Instance names
// against the Provider. The pipeline hands it the Instance with the topology
// it runs filled in; when none resolves, the Instance sets no type and the
// Provider declares no default, the topology's component set is not checked.
func checkCatalog(in *oecorev1.Instance, spec *oecorev1.ProviderSpec) (field.ErrorList, []string) {
	var errs field.ErrorList
	specPath := field.NewPath("spec")

	if v := in.Spec.Version; v != "" && !slices.ContainsFunc(spec.Versions, func(b oecorev1.VersionBundle) bool {
		return b.Name == v
	}) {
		errs = append(errs, field.NotSupported(specPath.Child("version"), v, bundleNames(spec)))
	}

	topologyName := in.GetTopologyType()
	var topology *oecorev1.Topology
	if t, ok := spec.Topologies[topologyName]; ok {
		topology = &t
	} else if topologyName != "" {
		errs = append(errs, field.NotSupported(
			specPath.Child("topology", "type"), topologyName, slices.Sorted(maps.Keys(spec.Topologies)),
		))
	}

	var warnings []string
	componentsPath := specPath.Child("components")
	for _, name := range slices.Sorted(maps.Keys(in.Spec.Components)) {
		componentErrs, warning := checkComponent(componentsPath.Key(name), name, in.Spec.Components[name], spec, topologyName, topology)
		errs = append(errs, componentErrs...)
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}

	if topology != nil {
		for _, name := range slices.Sorted(maps.Keys(topology.Components)) {
			if _, ok := in.Spec.Components[name]; !ok && !topology.Components[name].Optional {
				errs = append(errs, field.Required(
					componentsPath.Key(name), fmt.Sprintf("the %s topology requires this component", topologyName),
				))
			}
		}
	}
	return errs, warnings
}

// checkComponent checks one component against the Provider and, when the
// topology is known, against the topology's component set.
func checkComponent(
	path *field.Path,
	name string,
	component oecorev1.ComponentSpec,
	spec *oecorev1.ProviderSpec,
	topologyName string,
	topology *oecorev1.Topology,
) (field.ErrorList, string) {
	declared, ok := spec.Components[name]
	if !ok {
		return field.ErrorList{field.NotSupported(path, name, slices.Sorted(maps.Keys(spec.Components)))}, ""
	}
	if topology != nil {
		if _, ok := topology.Components[name]; !ok {
			return field.ErrorList{field.Forbidden(path, fmt.Sprintf(
				"not a component of the %s topology, which has %s",
				topologyName, strings.Join(slices.Sorted(maps.Keys(topology.Components)), ", "),
			))}, ""
		}
	}

	var errs field.ErrorList
	componentType := declared.Type
	if component.Type != "" {
		if allowed := allowedTypes(spec, declared, topology, name); slices.Contains(allowed, component.Type) {
			componentType = component.Type
		} else {
			errs = append(errs, field.NotSupported(path.Child("type"), component.Type, allowed))
		}
	}
	if component.Version == "" {
		return errs, ""
	}
	err, warning := checkComponentVersion(path.Child("version"), component.Version, spec.ComponentTypes[componentType])
	if err != nil {
		errs = append(errs, err)
	}
	return errs, warning
}

// allowedTypes returns the types an Instance may give the component: the type
// the Provider declares, unless the topology's supportedFields declare type,
// in which case its enum, or without one every type in the catalog.
func allowedTypes(
	spec *oecorev1.ProviderSpec,
	declared oecorev1.Component,
	topology *oecorev1.Topology,
	name string,
) []string {
	if topology == nil {
		return []string{declared.Type}
	}
	supported := topology.Components[name].SupportedFields
	if supported == nil || supported.OpenAPIV3Schema == nil {
		return []string{declared.Type}
	}
	property, ok := supported.OpenAPIV3Schema.Properties["type"]
	if !ok {
		return []string{declared.Type}
	}
	if len(property.Enum) == 0 {
		return slices.Sorted(maps.Keys(spec.ComponentTypes))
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

// checkComponentVersion returns an error when version is not in the
// component type's catalog, and a warning when the catalog deprecates it or
// offers it as a preview.
func checkComponentVersion(path *field.Path, version string, ct oecorev1.ComponentType) (*field.Error, string) {
	known := make([]string, 0, len(ct.Versions))
	for _, v := range ct.Versions {
		if v.Version != version {
			known = append(known, v.Version)
			continue
		}
		switch v.Stage {
		case oecorev1.ComponentVersionStagePreview:
			return nil, fmt.Sprintf("%s: version %s is a preview, not supported for production yet", path, version)
		case oecorev1.ComponentVersionStageDeprecated:
			warning := fmt.Sprintf("%s: version %s is deprecated", path, version)
			if v.RemovedInVersion != "" {
				warning += fmt.Sprintf(" and is removed in provider release %s", v.RemovedInVersion)
			}
			return nil, warning
		case oecorev1.ComponentVersionStageSupported:
			return nil, ""
		default:
			// A stage this code does not know is Supported.
			return nil, ""
		}
	}
	return field.NotSupported(path, version, known), ""
}

func bundleNames(spec *oecorev1.ProviderSpec) []string {
	names := make([]string, 0, len(spec.Versions))
	for _, b := range spec.Versions {
		names = append(names, b.Name)
	}
	return names
}
