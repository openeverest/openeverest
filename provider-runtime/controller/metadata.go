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

package controller

// Provider Spec Helpers
//
// This file provides helper functions for working with the Provider CR spec
// (oecorev1.ProviderSpec). These helpers make it easy to look up version and
// image information from the Provider spec during reconciliation.
//
// The Provider spec is fetched dynamically from the controller-runtime cache
// via Context.ProviderSpec(), ensuring it is always up-to-date without
// hitting the Kubernetes API server.
//
// EXAMPLE USAGE:
//
//	func SyncDatabase(c *controller.Context) error {
//	    spec, err := c.ProviderSpec()
//	    if err != nil {
//	        return err
//	    }
//
//	    // Get the default image for a component type
//	    image := controller.GetDefaultImage(spec, "mongod")
//
//	    // Or go from component name to default image
//	    image = controller.GetDefaultImageForComponent(spec, "engine")
//
//	    // Apply it to your custom resource
//	    myDB.Spec.Image = image
//	    return c.Apply(myDB)
//	}

import (
	"bytes"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// =============================================================================
// PROVIDER SPEC QUERY HELPERS
// =============================================================================

// GetDefaultVersion returns the default ComponentVersion for a given component type.
// Returns nil if the component type doesn't exist or has no default version.
func GetDefaultVersion(spec *oecorev1.ProviderSpec, componentType string) *oecorev1.ComponentVersion {
	ct, ok := spec.ComponentTypes[componentType]
	if !ok || ct.DefaultVersion == "" {
		return nil
	}

	for i, v := range ct.Versions {
		if v.Version == ct.DefaultVersion {
			return &ct.Versions[i]
		}
	}

	return nil
}

// GetDefaultImage returns the default image for a given component type.
// Returns empty string if the component type doesn't exist or has no default version.
func GetDefaultImage(spec *oecorev1.ProviderSpec, componentType string) string {
	version := GetDefaultVersion(spec, componentType)
	if version == nil {
		return ""
	}
	return version.Image
}

// GetComponentType returns the component type name for a given component name.
// For example, if "engine" component uses "mongod" type, GetComponentType(spec, "engine") returns "mongod".
// Returns empty string if the component doesn't exist.
func GetComponentType(spec *oecorev1.ProviderSpec, componentName string) string {
	comp, ok := spec.Components[componentName]
	if !ok {
		return ""
	}
	return comp.Type
}

// GetDefaultImageForComponent returns the default image for a given component name.
// This is a convenience function that combines GetComponentType and GetDefaultImage.
// For example, if "engine" uses "mongod" type, and "mongod" has a default version,
// this returns the image for that default version.
// Returns empty string if the component doesn't exist or has no default version.
func GetDefaultImageForComponent(spec *oecorev1.ProviderSpec, componentName string) string {
	componentType := GetComponentType(spec, componentName)
	if componentType == "" {
		return ""
	}
	return GetDefaultImage(spec, componentType)
}

// GetImageForVersion returns the container image for a specific component name
// and explicit version string. Typical use is inside Sync() after the
// provider-runtime has resolved the version bundle into ComponentSpec.Version.
// Returns empty string if the component, its type, or the requested version
// cannot be found.
func GetImageForVersion(spec *oecorev1.ProviderSpec, componentName, version string) string {
	componentType := GetComponentType(spec, componentName)
	if componentType == "" {
		return ""
	}
	ct, ok := spec.ComponentTypes[componentType]
	if !ok {
		return ""
	}
	for _, v := range ct.Versions {
		if v.Version == version {
			return v.Image
		}
	}
	return ""
}

// =============================================================================
// VERSION BUNDLE HELPERS
// =============================================================================

// ResolveVersionBundle looks up the named version bundle in the ProviderSpec.
// Returns an error if the bundle name is not found.
func ResolveVersionBundle(spec *oecorev1.ProviderSpec, version string) (*oecorev1.VersionBundle, error) {
	for i := range spec.Versions {
		if spec.Versions[i].Name == version {
			return &spec.Versions[i], nil
		}
	}
	return nil, fmt.Errorf("version bundle %q not found in provider spec", version)
}

// GetDefaultVersionBundle returns the bundle named by spec.defaultVersion.
// Returns nil if no default is declared or it names no bundle.
func GetDefaultVersionBundle(spec *oecorev1.ProviderSpec) *oecorev1.VersionBundle {
	if spec.DefaultVersion == "" {
		return nil
	}
	bundle, err := ResolveVersionBundle(spec, spec.DefaultVersion)
	if err != nil {
		return nil
	}
	return bundle
}

// GetDefaultVersionBundleName returns spec.defaultVersion. Returns empty
// string if no default bundle is declared.
func GetDefaultVersionBundleName(spec *oecorev1.ProviderSpec) string {
	return spec.DefaultVersion
}

// EffectiveVersionBundleName returns the bundle in force for an Instance:
//
//  1. spec.version, when the user chose one.
//  2. status.version, frozen on the first reconcile so that upgrading a
//     Provider does not silently move existing Instances to a new bundle.
//  3. the Provider's default bundle.
//
// Returns empty string when the spec declares no bundles at all. This is the
// same order the runtime applies before calling Sync, so a provider that needs
// the bundle itself — to read component versions the runtime does not resolve
// on its behalf — agrees with the runtime by construction.
func EffectiveVersionBundleName(spec *oecorev1.ProviderSpec, in *oecorev1.Instance) string {
	switch {
	case in.Spec.Version != "":
		return in.Spec.Version
	case in.Status.Version != "":
		return in.Status.Version
	default:
		return GetDefaultVersionBundleName(spec)
	}
}

// EffectiveTopologyType returns the topology in force for an Instance:
//
//  1. spec.topology.type, when the user chose one.
//  2. status.topology.type, recorded before the provider is first called,
//     so that upgrading a Provider does not silently move existing
//     Instances to a new default topology.
//  3. the Provider's defaultTopology.
//
// Returns empty string when none is set. The runtime hands the provider an
// Instance whose spec.topology.type holds this value, so a provider reads it
// with GetTopologyType and needs no fallback of its own.
func EffectiveTopologyType(spec *oecorev1.ProviderSpec, in *oecorev1.Instance) string {
	switch {
	case in.GetTopologyType() != "":
		return in.GetTopologyType()
	case RecordedTopologyType(in) != "":
		return RecordedTopologyType(in)
	default:
		return spec.DefaultTopology
	}
}

// RecordedTopologyType returns status.topology.type, the topology the
// runtime recorded for the Instance before the provider was first called,
// or empty string when none is recorded.
func RecordedTopologyType(in *oecorev1.Instance) string {
	if in.Status.Topology == nil {
		return ""
	}
	return in.Status.Topology.Type
}

// =============================================================================
// VALIDATION HELPERS
// =============================================================================

// ValidateProviderSpec checks that a ProviderSpec is internally consistent.
// It verifies that:
//   - All component types referenced by components exist
//   - All components referenced by topologies exist
//   - All component versions referenced in version bundles exist in the catalog
//   - Every defaultVersion names an existing entry
func ValidateProviderSpec(spec *oecorev1.ProviderSpec) error { //nolint:gocognit,cyclop // predates #4158, which only renamed the API types on this line
	// Check that component types referenced by components exist
	for compName, comp := range spec.Components {
		if _, ok := spec.ComponentTypes[comp.Type]; !ok {
			return fmt.Errorf("component %q references unknown component type %q", compName, comp.Type)
		}
	}

	// Check that components referenced by topologies exist
	for topoName, topo := range spec.Topologies {
		for compName := range topo.Components {
			if _, ok := spec.Components[compName]; !ok {
				return fmt.Errorf("topology %q references unknown component %q", topoName, compName)
			}
		}
	}

	// Check that version bundles only reference known components and valid versions
	for _, bundle := range spec.Versions {
		for compName, ver := range bundle.Components {
			comp, ok := spec.Components[compName]
			if !ok {
				return fmt.Errorf("version bundle %q: component %q is not defined", bundle.Name, compName)
			}
			ct, ok := spec.ComponentTypes[comp.Type]
			if !ok {
				return fmt.Errorf("version bundle %q: component %q has unknown type %q", bundle.Name, compName, comp.Type)
			}
			found := false
			for _, v := range ct.Versions {
				if v.Version == ver {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("version bundle %q: component %q version %q not found in componentTypes[%q]", bundle.Name, compName, ver, comp.Type)
			}
		}
	}

	if spec.DefaultVersion != "" {
		if _, err := ResolveVersionBundle(spec, spec.DefaultVersion); err != nil {
			return fmt.Errorf("defaultVersion: %w", err)
		}
	}

	for typeName, ct := range spec.ComponentTypes {
		if ct.DefaultVersion != "" && GetDefaultVersion(spec, typeName) == nil {
			return fmt.Errorf("componentTypes[%q]: defaultVersion %q not found in versions", typeName, ct.DefaultVersion)
		}
	}

	return nil
}

// =============================================================================
// YAML GENERATION
// =============================================================================

// ProviderSpecToYAML converts a ProviderSpec to a YAML manifest string for a Provider CR.
// This is used by CLI tooling to generate the Provider CR for Helm packaging.
func ProviderSpecToYAML(spec *oecorev1.ProviderSpec, name, namespace string) (string, error) {
	provider := &oecorev1.Provider{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "core.openeverest.io/v1",
			Kind:       "Provider",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: *spec,
	}

	data, err := yaml.Marshal(provider)
	if err != nil {
		return "", fmt.Errorf("failed to marshal provider to YAML: %w", err)
	}

	// Add a header comment
	var buf bytes.Buffer
	buf.WriteString("# Provider CR generated from Go code\n")
	buf.WriteString("# Do not edit manually - regenerate using: provider-sdk generate-manifest\n")
	buf.WriteString("---\n")
	buf.Write(data)

	return buf.String(), nil
}
