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
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/provider-runtime/v2/uischema"
)

// Options configures the generate command.
type Options struct {
	// DefinitionDir is the path to the definition directory (default: "definition").
	DefinitionDir string

	// ChartDir is the path to the Helm chart directory.
	// If empty, auto-detected as charts/<provider-name> from definition/provider.yaml.
	ChartDir string

	// TypesPackages are Go package patterns for type definition loading.
	// Default: ["./definition/..."]
	TypesPackages []string

	// ContractVersion is the contract version the chart is stamped with.
	// Default: contract.Version of the OpenEverest core this build links.
	ContractVersion string

	// APIVersions are API versions the cluster serves when the chart is
	// rendered, on top of Kubernetes' built-in APIs, those of the chart's
	// CRDs in crds/ and those Chart.yaml lists in
	// chartrender.APIVersionsAnnotation.
	APIVersions []string

	// ReferenceDoc is the path of a Markdown reference of every field to
	// write. Empty writes none.
	ReferenceDoc string
}

// Run assembles definition/ files, resolves Go type schemas, and writes
// the Provider CR spec to charts/<name>/generated/provider-spec.yaml.
//
// This follows the same pattern as RBAC generation:
//
//	controller-gen → config/rbac/role.yaml → helm-sync-rbac → charts/.../generated/rbac-rules.yaml
//	definition/    → provider-sdk generate →                   charts/.../generated/provider-spec.yaml
func Run(opts Options) error {
	if opts.DefinitionDir == "" {
		opts.DefinitionDir = "definition"
	}
	if len(opts.TypesPackages) == 0 {
		opts.TypesPackages = []string{"./definition/..."}
	}
	if opts.ContractVersion == "" {
		opts.ContractVersion = contract.Version
	}

	// 1. Assemble definition/ files into internal config.
	cfg, err := Assemble(opts.DefinitionDir)
	if err != nil {
		return fmt.Errorf("assembling definition files: %w", err)
	}

	// 1a. Reject a provider whose default topology the UI cannot start a form
	//     from.
	if err := ValidateDefaultTopology(cfg); err != nil {
		return fmt.Errorf("validating the default topology: %w", err)
	}

	// 1b. Point version pickers at the declared default so the UI can
	//     pre-select it.
	InjectDefaultValuePaths(cfg)

	// 1c. Assemble BackupClasses, collecting any additional type references
	//     into the same TypeRefs set so a single ResolveSchemas pass picks
	//     them up alongside topology and component schemas.
	backupClasses, err := AssembleBackupClasses(opts.DefinitionDir, cfg.TypeRefs)
	if err != nil {
		return fmt.Errorf("assembling backup classes: %w", err)
	}

	// 1d. Assemble Secrets, collecting type references for schema resolution.
	secrets, err := AssembleSecrets(opts.DefinitionDir, cfg.TypeRefs)
	if err != nil {
		return fmt.Errorf("assembling secrets: %w", err)
	}

	// 1e. Assemble ConfigMaps, collecting type references for schema resolution.
	configMaps, err := AssembleConfigMaps(opts.DefinitionDir, cfg.TypeRefs)
	if err != nil {
		return fmt.Errorf("assembling configmaps: %w", err)
	}

	// Auto-detect chart dir if not specified.
	if opts.ChartDir == "" {
		detected, err := detectChartDir()
		if err != nil {
			return fmt.Errorf("auto-detecting chart directory: %w; specify --chart-dir explicitly", err)
		}
		opts.ChartDir = detected
	}

	// 2. Resolve Go type schemas if any type references found.
	typeNames := make([]string, 0, len(cfg.TypeRefs))
	for name := range cfg.TypeRefs {
		typeNames = append(typeNames, name)
	}

	var schemas map[string]any
	if len(typeNames) > 0 {
		schemas, err = ResolveSchemas(opts.TypesPackages, typeNames)
		if err != nil {
			return fmt.Errorf("resolving type schemas: %w", err)
		}
	}

	// 2b. Reject CEL rules the UI cannot evaluate, so a form never accepts
	//     what the server then rejects.
	celIssues, err := ValidateCELRules(cfg, schemas)
	if err != nil {
		return fmt.Errorf("validating CEL rules: %w", err)
	}
	if len(celIssues) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d x-kubernetes-validations rule(s) the UI cannot evaluate:", len(celIssues))
		for _, issue := range celIssues {
			fmt.Fprintf(&b, "\n  - %s", issue)
		}
		return errors.New(b.String())
	}

	// 3. Reject UI schema paths that do not address a real Instance field. The
	//    schemas are copied verbatim into the Provider CR, so emitting an
	//    unresolvable path publishes a broken form to every cluster.
	issues, err := ValidateUISchemaPaths(cfg, opts.TypesPackages)
	if err != nil {
		return fmt.Errorf("validating UI schema paths: %w", err)
	}
	if len(issues) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d UI schema path(s) do not address a real Instance field:", len(issues))
		for _, issue := range issues {
			fmt.Fprintf(&b, "\n  - %s", issue)
		}
		return errors.New(b.String())
	}

	// 3b. Reject a supportedFields declaration that does not select from
	//     ComponentSpec, or a form control bound to a core field the component
	//     does not declare it honours.
	fieldIssues, err := ValidateSupportedFields(cfg, opts.TypesPackages)
	if err != nil {
		return fmt.Errorf("validating supportedFields: %w", err)
	}
	fieldIssues = append(fieldIssues, ValidateUIPathsAreDeclared(cfg)...)
	if len(fieldIssues) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d supportedFields problem(s):", len(fieldIssues))
		for _, issue := range fieldIssues {
			fmt.Fprintf(&b, "\n  - %s", issue)
		}
		return errors.New(b.String())
	}

	// 3c. Reject UI schemas the UI would only render through a fallback.
	//     Providers run the SDK via `go tool`, which builds it with the
	//     provider's module graph, so these are the rules of the openeverest
	//     version the provider pins.
	if uiIssues := uischema.Validate(uischema.Input{UISchema: cfg.UISchema}); len(uiIssues) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d UI schema problem(s):", len(uiIssues))
		for _, issue := range uiIssues {
			fmt.Fprintf(&b, "\n  - %s", issue)
		}
		return errors.New(b.String())
	}

	// 4. Build the Provider CR spec map with schemas injected.
	specMap := buildSpecMap(cfg, schemas, secrets, configMaps)

	// 4b. Inject the release identity: version from the chart appVersion (the
	//     single source of truth for the provider release), upgrade floor from
	//     the release block in definition/versions.yaml.
	appVersion, err := chartAppVersion(opts.ChartDir)
	if err != nil {
		return fmt.Errorf("reading chart appVersion: %w", err)
	}
	if release := buildReleaseSpec(appVersion, cfg.MinUpgradableFrom); release != nil {
		specMap["release"] = release
	}

	// 5. Write to chart generated directory.
	outputDir := filepath.Join(opts.ChartDir, "generated")
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}

	outputFile := filepath.Join(outputDir, "provider-spec.yaml")

	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(map[string]any{"spec": specMap}); err != nil {
		return fmt.Errorf("marshaling spec: %w", err)
	}
	encoder.Close()

	header := "# This file is generated by `provider-sdk generate` from definition/ files.\n" +
		"# Do not edit manually. Run `make generate` to update.\n"

	if err := os.WriteFile(outputFile, []byte(header+buf.String()), 0o644); err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Generated: %s\n", outputFile)

	// 6. Emit BackupClass manifests, one per definition/backupclasses/<name>/,
	//    stamped with the release and the contract version, and embed them in
	//    the provider binary, which claims them.
	var backupClassDocs [][]byte
	if len(backupClasses) > 0 {
		bcOutDir := filepath.Join(opts.ChartDir, "generated", "backupclasses")
		backupClassDocs, err = writeBackupClassManifests(bcOutDir, backupClasses, schemas, cfg.Name, stamps{
			release:         appVersion,
			contractVersion: opts.ContractVersion,
		})
		if err != nil {
			return fmt.Errorf("writing backup class manifests: %w", err)
		}
	}
	if err := writeShippedBackupClasses(opts.DefinitionDir, backupClassDocs); err != nil {
		return fmt.Errorf("writing shipped backup classes: %w", err)
	}

	// 7. Stamp the chart with the contract version of the OpenEverest this
	//    build links, for the templates to put on the Provider.
	if err := stampChart(opts.ChartDir, opts.ContractVersion); err != nil {
		return err
	}

	// 8. Fail the chart's render on an OpenEverest that does not serve the
	//    stamp, reading the CRDs of the objects the chart applies.
	if err := writeCompatCheck(opts.ChartDir, opts.APIVersions); err != nil {
		return err
	}

	// 9. Document the fields users set, when asked to.
	if opts.ReferenceDoc != "" {
		if err := writeReferenceDoc(opts.ReferenceDoc, cfg.Name, specMap, backupClassDocs); err != nil {
			return fmt.Errorf("writing reference doc: %w", err)
		}
	}

	return nil
}

// DetectChartDir returns the provider's chart directory, charts/<name>, the
// only directory under charts/ with a Chart.yaml.
func DetectChartDir() (string, error) {
	return detectChartDir()
}

// chartAppVersion returns the appVersion from the chart's Chart.yaml, or ""
// when the chart does not declare one.
func chartAppVersion(chartDir string) (string, error) {
	chart, err := readYAML(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		return "", err
	}
	appVersion, _ := chart["appVersion"].(string)
	return appVersion, nil
}

// buildReleaseSpec assembles the spec.release group, or nil when neither
// field is set.
func buildReleaseSpec(version, minUpgradableFrom string) map[string]any {
	release := make(map[string]any)
	if version != "" {
		release["version"] = version
	}
	if minUpgradableFrom != "" {
		release["minUpgradableFrom"] = minUpgradableFrom
	}
	if len(release) == 0 {
		return nil
	}
	return release
}

// detectChartDir finds the Helm chart directory by scanning charts/ for
// subdirectories containing a Chart.yaml file.
func detectChartDir() (string, error) {
	entries, err := os.ReadDir("charts")
	if err != nil {
		return "", fmt.Errorf("reading charts/ directory: %w", err)
	}

	var candidates []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		chartFile := filepath.Join("charts", entry.Name(), "Chart.yaml")
		if _, err := os.Stat(chartFile); err == nil {
			candidates = append(candidates, filepath.Join("charts", entry.Name()))
		}
	}

	switch len(candidates) {
	case 0:
		return "", fmt.Errorf("no Helm charts found in charts/")
	case 1:
		return candidates[0], nil
	default:
		return "", fmt.Errorf("multiple Helm charts found in charts/: %v", candidates)
	}
}

// buildSpecMap constructs the Provider CR spec as a map, with type references
// replaced by their resolved OpenAPI schemas.
func buildSpecMap(cfg *AssembledConfig, schemas map[string]any, secrets []SecretDefinitionAssembled, configMaps []ConfigMapDefinitionAssembled) map[string]any {
	spec := make(map[string]any)

	buildIdentitySpec(spec, cfg.Identity)

	if cfg.ComponentTypes != nil {
		spec["componentTypes"] = cfg.ComponentTypes
	}

	if cfg.DefaultVersion != "" {
		spec["defaultVersion"] = cfg.DefaultVersion
	}

	if cfg.DefaultTopology != "" {
		spec["defaultTopology"] = cfg.DefaultTopology
	}

	if cfg.Versions != nil {
		spec["versions"] = cfg.Versions
	}

	// Components — resolve parametersSchema references, wrapping the resolved
	// schema in the ParametersSchema envelope ({openAPIV3Schema: ...}).
	if cfg.Components != nil {
		comps := make(map[string]any)
		for name, compRaw := range cfg.Components {
			if comp, ok := compRaw.(map[string]any); ok {
				resolved := make(map[string]any)
				for k, v := range comp {
					if k == "parametersSchema" {
						if typeName, ok := v.(string); ok && schemas != nil {
							if schema, ok := schemas[typeName]; ok {
								resolved[k] = map[string]any{"openAPIV3Schema": schema}
							}
						}
					} else {
						resolved[k] = v
					}
				}
				comps[name] = resolved
			} else {
				comps[name] = compRaw
			}
		}
		spec["components"] = comps
	}

	// Topologies — resolve parametersSchema references, wrapping the resolved
	// schema in the ParametersSchema envelope ({openAPIV3Schema: ...}).
	if cfg.Topologies != nil {
		topos := make(map[string]any)
		for name, topoRaw := range cfg.Topologies {
			if topo, ok := topoRaw.(map[string]any); ok {
				resolved := make(map[string]any)
				for k, v := range topo {
					if k == "parametersSchema" {
						if typeName, ok := v.(string); ok && schemas != nil {
							if schema, ok := schemas[typeName]; ok {
								resolved[k] = map[string]any{"openAPIV3Schema": schema}
							}
						}
					} else {
						resolved[k] = v
					}
				}
				topos[name] = resolved
			} else {
				topos[name] = topoRaw
			}
		}
		spec["topologies"] = topos
	}

	// Provider-level parameters schema.
	if cfg.ParametersSchema != "" && schemas != nil {
		if schema, ok := schemas[cfg.ParametersSchema]; ok {
			spec["parametersSchema"] = map[string]any{"openAPIV3Schema": schema}
		}
	}

	if cfg.UISchema != nil {
		spec["uiSchema"] = cfg.UISchema
	}

	if cfg.Monitoring != nil {
		spec["monitoring"] = cfg.Monitoring
	}

	if cfg.Lifecycle != nil {
		spec["lifecycle"] = cfg.Lifecycle
	}

	// Secrets — build from assembled secret definitions.
	if secretsSpec := buildSecretsSpec(secrets, schemas); secretsSpec != nil {
		spec["secrets"] = secretsSpec
	}

	// ConfigMaps — build from assembled configmap definitions.
	if configMapsSpec := buildConfigMapsSpec(configMaps, schemas); configMapsSpec != nil {
		spec["configMaps"] = configMapsSpec
	}

	return spec
}
