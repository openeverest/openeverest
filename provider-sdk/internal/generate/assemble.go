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

// Package generate implements the provider definition assembly and Provider CR
// spec generation, reading from the definition/ directory structure and producing
// the Helm chart's generated/provider-spec.yaml intermediate file.
package generate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// AssembledConfig holds the assembled provider configuration from the definition directory.
type AssembledConfig struct {
	// Name is the provider name from definition/provider.yaml.
	Name string

	// Identity is the display name, description, vendor and icon from
	// definition/provider.yaml.
	Identity Identity

	// ComponentTypes maps component type names to their version catalogs
	// from versions.yaml, with the kind provider.yaml declares for each type.
	ComponentTypes map[string]any

	// Components maps logical component names to their spec (type, optional parametersSchema).
	Components map[string]any

	// DefaultVersion names the bundle in Versions used when an Instance
	// omits spec.version.
	DefaultVersion string

	// Versions maps bundle names to their VersionBundle spec.
	Versions []any

	// MinUpgradableFrom is the lowest provider release from which a
	// single-step upgrade to this release is permitted, from the optional
	// release block in definition/versions.yaml. The release version itself
	// is not authored here: it is the chart appVersion, injected at generate
	// time.
	MinUpgradableFrom string

	// DefaultTopology names the topology an Instance gets when it sets none,
	// from definition/provider.yaml.
	DefaultTopology string

	// Topologies maps topology names to their Provider CR spec representation.
	Topologies map[string]any

	// UISchema maps topology names to their UI rendering hints.
	UISchema map[string]any

	// ParametersSchema is the Go type name reference for provider-level parameters, if any.
	ParametersSchema string

	// Monitoring is Provider.spec.monitoring from the optional
	// definition/monitoring.yaml, or nil when the provider declares none.
	Monitoring map[string]any

	// Lifecycle is Provider.spec.lifecycle from the optional lifecycle key
	// in definition/provider.yaml, or nil when the provider declares none.
	Lifecycle map[string]any

	// TypeRefs collects all Go type name references found during assembly
	// (e.g., parametersSchema values on the provider, components, and topologies).
	TypeRefs map[string]bool
}

// Assemble reads the definition directory and builds an assembled provider configuration.
//
// It reads:
//   - definition/provider.yaml    — provider name and identity (display name,
//     description, vendor, icon), component→type mapping, the kind of each
//     component type and lifecycle support
//   - definition/versions.yaml    — component type version catalogs
//   - definition/monitoring.yaml  — monitoring contract (optional)
//   - definition/topologies/*/topology.yaml — topology configs and UI schemas
//
// Type name references (parametersSchema values on the provider, components,
// and topologies) are collected in TypeRefs for later schema resolution.
func Assemble(defDir string) (*AssembledConfig, error) {
	provider, err := readYAML(filepath.Join(defDir, "provider.yaml"))
	if err != nil {
		return nil, fmt.Errorf("reading provider.yaml: %w", err)
	}

	versions, err := readYAML(filepath.Join(defDir, "versions.yaml"))
	if err != nil {
		return nil, fmt.Errorf("reading versions.yaml: %w", err)
	}

	cfg := &AssembledConfig{
		TypeRefs: make(map[string]bool),
	}

	// Provider name.
	if name, ok := provider["name"].(string); ok {
		cfg.Name = name
	}
	if err := checkProviderName(cfg.Name); err != nil {
		return nil, fmt.Errorf("invalid provider.yaml: %w", err)
	}

	if dt, ok := provider["defaultTopology"].(string); ok {
		cfg.DefaultTopology = dt
	}

	// Display name, description, vendor and icon.
	identity, err := assembleIdentity(defDir, provider)
	if err != nil {
		return nil, fmt.Errorf("invalid provider.yaml: %w", err)
	}
	cfg.Identity = identity

	// Components from provider.yaml.
	if comps, ok := provider["components"]; ok {
		if m, ok := comps.(map[string]any); ok {
			cfg.Components = buildComponentsSpec(m, cfg.TypeRefs)
		}
	}

	// Component types from versions.yaml.
	if ct, ok := versions["componentTypes"]; ok {
		if m, ok := ct.(map[string]any); ok {
			cfg.ComponentTypes = m
		}
	}
	if err := checkVersionsDeclareNoKind(cfg.ComponentTypes); err != nil {
		return nil, fmt.Errorf("invalid versions.yaml: %w", err)
	}

	// Component type kinds from provider.yaml.
	kinds, err := componentKinds(provider, cfg.Components)
	if err != nil {
		return nil, fmt.Errorf("invalid provider.yaml: %w", err)
	}

	// Version bundles from versions.yaml.
	if vb, ok := versions["versions"]; ok {
		if list, ok := vb.([]any); ok {
			cfg.Versions = list
			if err := validateVersionBundles(cfg.ComponentTypes, cfg.Components, list); err != nil {
				return nil, fmt.Errorf("invalid version bundles: %w", err)
			}
		}
	}

	// Top-level default version bundle from versions.yaml.
	if dv, ok := versions["defaultVersion"].(string); ok {
		cfg.DefaultVersion = dv
	}

	if err := validateDefaults(cfg.ComponentTypes, cfg.Versions, cfg.DefaultVersion); err != nil {
		return nil, fmt.Errorf("invalid versions.yaml: %w", err)
	}

	// Optional release block from versions.yaml.
	if rel, ok := versions["release"].(map[string]any); ok {
		if from, ok := rel["minUpgradableFrom"].(string); ok {
			cfg.MinUpgradableFrom = from
		}
	}

	// Provider-level parameters schema reference.
	if ps, ok := provider["parametersSchema"].(string); ok && ps != "" {
		cfg.ParametersSchema = ps
		cfg.TypeRefs[ps] = true
	}

	cfg.Lifecycle, err = assembleLifecycle(provider)
	if err != nil {
		return nil, err
	}

	cfg.Monitoring, err = assembleMonitoring(defDir, cfg.Components, kinds)
	if err != nil {
		return nil, err
	}

	// Kinds are added after the version catalog checks, which expect every
	// entry to carry versions.
	cfg.ComponentTypes = withKinds(cfg.ComponentTypes, kinds)

	// Topologies and UI schema from topology directories.
	topologiesDir := filepath.Join(defDir, "topologies")
	entries, err := os.ReadDir(topologiesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("reading topologies directory: %w", err)
	}

	topologies := make(map[string]any)
	uiSchema := make(map[string]any)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		topoName := entry.Name()
		topoFile := filepath.Join(topologiesDir, topoName, "topology.yaml")
		if _, err := os.Stat(topoFile); err != nil {
			continue // skip directories without a topology.yaml
		}
		topoData, err := readYAML(topoFile)
		if err != nil {
			return nil, fmt.Errorf("reading topology %s: %w", topoName, err)
		}
		if configRaw, ok := topoData["config"]; ok {
			if configMap, ok := configRaw.(map[string]any); ok {
				topologies[topoName] = buildTopologySpec(configMap, cfg.TypeRefs)
			}
		}
		if ui, ok := topoData["ui"]; ok {
			uiSchema[topoName] = ui
		}
	}

	if len(topologies) > 0 {
		cfg.Topologies = topologies
	}
	if len(uiSchema) > 0 {
		cfg.UISchema = uiSchema
	}

	return cfg, nil
}

// buildComponentsSpec builds the components section of the Provider CR spec.
// It also collects type references from parametersSchema fields.
func buildComponentsSpec(comps map[string]any, typeRefs map[string]bool) map[string]any {
	spec := make(map[string]any)
	for name, compRaw := range comps {
		comp := make(map[string]any)
		if compMap, ok := compRaw.(map[string]any); ok {
			if t, ok := compMap["type"].(string); ok {
				comp["type"] = t
			}
			if schema, ok := compMap["parametersSchema"].(string); ok && schema != "" {
				typeRefs[schema] = true
				comp["parametersSchema"] = schema // placeholder, resolved later
			}
		}
		spec[name] = comp
	}
	return spec
}

// buildTopologySpec builds a single topology entry for the Provider CR spec.
// It extracts only CR-valid fields (optional, supportedFields, parametersSchema)
// from the topology config, intentionally dropping non-CR fields like "defaults".
func buildTopologySpec(configMap map[string]any, typeRefs map[string]bool) map[string]any {
	result := make(map[string]any)

	// Extract parametersSchema reference (will be resolved to an OpenAPI schema later).
	if ps, ok := configMap["parametersSchema"].(string); ok && ps != "" {
		typeRefs[ps] = true
		result["parametersSchema"] = ps // placeholder, resolved later
	}

	// Extract components, filtering to only CR-valid fields.
	if compsRaw, ok := configMap["components"]; ok {
		if comps, ok := compsRaw.(map[string]any); ok {
			specComps := make(map[string]any)
			for compName, compRaw := range comps {
				specComp := make(map[string]any)
				if compMap, ok := compRaw.(map[string]any); ok {
					if opt, ok := compMap["optional"]; ok {
						specComp["optional"] = opt
					}
					// Wrapped in the ParametersSchema envelope the CR field
					// expects, but not resolved: unlike parametersSchema it is an
					// inline schema over ComponentSpec, not a Go type reference.
					if sf, ok := compMap["supportedFields"]; ok {
						specComp["supportedFields"] = map[string]any{"openAPIV3Schema": sf}
					}
					// Intentionally skip "defaults" and other non-CR fields.
				}
				specComps[compName] = specComp
			}
			result["components"] = specComps
		}
	}

	return result
}

// providerPrefix starts the name of a provider's repository, chart and
// image, never the name of its Provider.
const providerPrefix = "provider-"

// checkProviderName refuses a Provider named provider-<x>: a Provider is
// named after its bare engine, <x>, which is the value of
// spec.providerRef.name on every Instance and can't change once released.
func checkProviderName(name string) error {
	if bare, found := strings.CutPrefix(name, providerPrefix); found {
		return fmt.Errorf("name %q: a Provider is named after its bare engine, without the %q prefix of its repository "+
			"and chart; name it %q", name, providerPrefix, bare)
	}
	return nil
}

func readYAML(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return m, nil
}

// validateVersionBundles checks that every component version referenced in a
// bundle exists in the componentTypes version catalog, and that every component
// name exists in the components map.
func validateVersionBundles(componentTypes, components map[string]any, bundles []any) error {
	// Build a lookup: componentName → componentType
	compTypeOf := make(map[string]string)
	for compName, raw := range components {
		if m, ok := raw.(map[string]any); ok {
			if t, ok := m["type"].(string); ok {
				compTypeOf[compName] = t
			}
		}
	}

	// Build a lookup: componentType → set of known versions
	knownVersions := make(map[string]map[string]bool)
	for typeName, raw := range componentTypes {
		if m, ok := raw.(map[string]any); ok {
			if vs, ok := m["versions"]; ok {
				versions := make(map[string]bool)
				if vList, ok := vs.([]any); ok {
					for _, v := range vList {
						if vm, ok := v.(map[string]any); ok {
							if ver, ok := vm["version"].(string); ok {
								versions[ver] = true
							}
						}
					}
				}
				knownVersions[typeName] = versions
			}
		}
	}

	for i, bundleRaw := range bundles {
		bundleMap, ok := bundleRaw.(map[string]any)
		if !ok {
			continue
		}
		bundleName, _ := bundleMap["name"].(string)
		if bundleName == "" {
			return fmt.Errorf("version bundle at index %d is missing required 'name' field", i)
		}
		compsRaw, ok := bundleMap["components"]
		if !ok {
			continue
		}
		comps, ok := compsRaw.(map[string]any)
		if !ok {
			continue
		}
		for compName, ver := range comps {
			verStr, ok := ver.(string)
			if !ok {
				return fmt.Errorf("bundle %q: component %q version must be a string", bundleName, compName)
			}

			compType, exists := compTypeOf[compName]
			if !exists {
				return fmt.Errorf("bundle %q: component %q is not defined in provider.yaml", bundleName, compName)
			}
			versions, exists := knownVersions[compType]
			if !exists {
				return fmt.Errorf("bundle %q: component %q has unknown type %q", bundleName, compName, compType)
			}
			if !versions[verStr] {
				return fmt.Errorf("bundle %q: component %q version %q not found in componentTypes[%q]", bundleName, compName, verStr, compType)
			}
		}
	}
	return nil
}

// validateDefaults checks that every defaultVersion names an existing entry
// and that no list entry still carries the removed per-entry `default` flag.
func validateDefaults(componentTypes map[string]any, bundles []any, defaultVersion string) error {
	if defaultVersion != "" {
		found := false
		for _, bundleRaw := range bundles {
			if m, ok := bundleRaw.(map[string]any); ok {
				if name, _ := m["name"].(string); name == defaultVersion {
					found = true
					break
				}
			}
		}
		if !found {
			return fmt.Errorf("defaultVersion %q not found in versions", defaultVersion)
		}
	}

	for _, bundleRaw := range bundles {
		if m, ok := bundleRaw.(map[string]any); ok {
			if _, has := m["default"]; has {
				name, _ := m["name"].(string)
				return fmt.Errorf("version bundle %q: per-entry `default` was removed; set the top-level `defaultVersion` field instead", name)
			}
		}
	}

	for typeName, raw := range componentTypes {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		versionsList, _ := m["versions"].([]any)
		for _, v := range versionsList {
			if vm, ok := v.(map[string]any); ok {
				if _, has := vm["default"]; has {
					return fmt.Errorf("componentTypes[%q]: per-entry `default` was removed; set `defaultVersion` on the component type instead", typeName)
				}
			}
		}
		dv, _ := m["defaultVersion"].(string)
		if dv == "" {
			continue
		}
		found := false
		for _, v := range versionsList {
			if vm, ok := v.(map[string]any); ok {
				if ver, _ := vm["version"].(string); ver == dv {
					found = true
					break
				}
			}
		}
		if !found {
			return fmt.Errorf("componentTypes[%q]: defaultVersion %q not found in versions", typeName, dv)
		}
	}
	return nil
}
