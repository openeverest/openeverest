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

package scaffold

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/modfile"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/chartrender"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/compat"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/generate"
)

func TestDeriveProjectName(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		config        Config
		wantProvider  string
		wantProject   string
		wantShortName string
	}{
		"adds the project prefix": {
			config:        Config{ProviderName: "percona-server-mongodb"},
			wantProvider:  "percona-server-mongodb",
			wantProject:   "provider-percona-server-mongodb",
			wantShortName: "percona-server-mongodb",
		},
		"tolerates a name that already carries the prefix": {
			config:        Config{ProviderName: "provider-mariadb"},
			wantProvider:  "mariadb",
			wantProject:   "provider-mariadb",
			wantShortName: "mariadb",
		},
		"strips only one prefix": {
			config:        Config{ProviderName: "provider-provider-x"},
			wantProvider:  "provider-x",
			wantProject:   "provider-provider-x",
			wantShortName: "provider-x",
		},
		"an explicit short name wins": {
			config:        Config{ProviderName: "percona-server-mongodb", ProviderShortName: "psmdb"},
			wantProvider:  "percona-server-mongodb",
			wantProject:   "provider-percona-server-mongodb",
			wantShortName: "psmdb",
		},
		"an explicit project name wins": {
			config:        Config{ProviderName: "mariadb", ProjectName: "mariadb-provider"},
			wantProvider:  "mariadb",
			wantProject:   "mariadb-provider",
			wantShortName: "mariadb",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := test.config
			config.DeriveDefaults()

			assert.Equal(t, test.wantProvider, config.ProviderName)
			assert.Equal(t, test.wantProject, config.ProjectName)
			assert.Equal(t, test.wantShortName, config.ProviderShortName)
		})
	}
}

func TestScaffold(t *testing.T) {
	outputDir := t.TempDir()
	// TempDir creates the dir, but Scaffold expects it not to exist.
	// Use a subdirectory.
	dest := filepath.Join(outputDir, "provider-test-db")

	cfg := &Config{
		ProviderName: "test-db",
		ModulePath:   "github.com/example/provider-test-db",
	}

	err := Scaffold(cfg, dest)
	require.NoError(t, err)

	// Verify go.mod was created (renamed from go.mod.tmpl).
	goMod := filepath.Join(dest, "go.mod")
	_, err = os.Stat(goMod)
	assert.NoError(t, err, "go.mod not found")

	// Verify go.mod.tmpl does NOT exist.
	goModTmpl := filepath.Join(dest, "go.mod.tmpl")
	_, err = os.Stat(goModTmpl)
	assert.Error(t, err, "go.mod.tmpl should not exist in output (should be renamed to go.mod)")

	// Verify placeholder substitution in go.mod.
	content, err := os.ReadFile(goMod)
	require.NoError(t, err)
	assert.Contains(t, string(content), "module github.com/example/provider-test-db")

	// Verify chart directory was renamed.
	chartDir := filepath.Join(dest, "charts", "provider-test-db")
	_, err = os.Stat(chartDir)
	assert.NoError(t, err, "chart directory not renamed")

	// Verify __PROVIDER_NAME__ directory does NOT exist.
	placeholderDir := filepath.Join(dest, "charts", "__PROVIDER_NAME__")
	_, err = os.Stat(placeholderDir)
	assert.Error(t, err, "placeholder directory __PROVIDER_NAME__ should not exist in output")

	// Verify __TOPOLOGY_NAME__ directory does NOT exist.
	topoPlaceholderDir := filepath.Join(dest, "definition", "topologies", "__TOPOLOGY_NAME__")
	_, err = os.Stat(topoPlaceholderDir)
	assert.Error(t, err, "placeholder directory __TOPOLOGY_NAME__ should not exist in output")

	// Verify no unresolved Go template directives remain in any file.
	// Template files use [[ .Field ]] syntax; after rendering all should be gone.
	err = filepath.WalkDir(dest, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		assert.NotContains(t, string(data), "[[ .", "unresolved Go template directive in %s", path)
		return nil
	})
	require.NoError(t, err, "walking output directory")

	// Verify Go package derivation.
	specFile := filepath.Join(dest, "internal", "common", "spec.go")
	specContent, err := os.ReadFile(specFile)
	require.NoError(t, err)
	assert.Contains(t, string(specContent), "ProviderName = \"test-db\"")

	// Verify derived GoPackage was substituted.
	genFile := filepath.Join(dest, "gen.go")
	genContent, err := os.ReadFile(genFile)
	require.NoError(t, err)
	assert.Contains(t, string(genContent), "package providertestdb")
	assert.Contains(t, string(genContent), "go tool provider-sdk generate")

	// Verify definition/ directory structure exists (no topology files by default).
	for _, defFile := range []string{
		"definition/provider.yaml",
		"definition/versions.yaml",
		"definition/types.go",
		"definition/README.md",
		"definition/components/types.go",
		"definition/monitoring.yaml",
	} {
		_, err := os.Stat(filepath.Join(dest, defFile))
		assert.NoError(t, err, "definition file %s not found", defFile)
	}

	// Verify NO topology directory is created when none is specified.
	toposDir := filepath.Join(dest, "definition", "topologies")
	entries, err := os.ReadDir(toposDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "expected empty topologies/ directory")

	// Verify definition/provider.yaml has correct provider name and empty components.
	providerYAML, err := os.ReadFile(filepath.Join(dest, "definition", "provider.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(providerYAML), "name: test-db")
	assert.NotContains(t, string(providerYAML), "\n  engine:", "definition/provider.yaml should not have a hardcoded engine component")
	assert.Contains(t, string(providerYAML), "components: {}", "definition/provider.yaml should have an empty components map")

	// A fresh provider must not publish a monitoring contract it does not
	// implement.
	assembled, err := generate.Assemble(filepath.Join(dest, "definition"))
	require.NoError(t, err)
	assert.Nil(t, assembled.Monitoring)

	// Verify generated/provider-spec.yaml exists in chart.
	providerSpec := filepath.Join(chartDir, "generated", "provider-spec.yaml")
	_, err = os.Stat(providerSpec)
	assert.NoError(t, err, "generated/provider-spec.yaml not found in chart")

	// Verify old flat files do NOT exist.
	for _, oldFile := range []string{"provider-config.yaml", "provider.yaml"} {
		_, err := os.Stat(filepath.Join(dest, oldFile))
		assert.Error(t, err, "old file %s should not exist in output", oldFile)
	}
	_, err = os.Stat(filepath.Join(dest, "types"))
	assert.Error(t, err, "old types/ directory should not exist in output")

	// Verify go.mod has provider-sdk tool dependency.
	assert.Contains(t, string(content), "tool github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk")

	// Verify file count.
	count, err := CountFiles(dest)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, count, 35, "expected at least 35 files")

	// Verify README has correct content.
	readme, err := os.ReadFile(filepath.Join(dest, "README.md"))
	require.NoError(t, err)
	assert.Contains(t, string(readme), "# provider-test-db")

	// Verify dotfiles are present.
	for _, dotfile := range []string{".gitignore", ".dockerignore"} {
		_, err := os.Stat(filepath.Join(dest, dotfile))
		assert.NoError(t, err, "dotfile %s not found", dotfile)
	}

	// Verify .github/workflows/ are present.
	workflowDir := filepath.Join(dest, ".github", "workflows")
	_, err = os.Stat(workflowDir)
	assert.NoError(t, err, ".github/workflows/ not found")

	dependabot, err := os.ReadFile(filepath.Join(dest, ".github", "dependabot.yml"))
	require.NoError(t, err, ".github/dependabot.yml not found")
	assert.Contains(t, string(dependabot), `directory: "/charts/provider-test-db"`)

	// Verify executable permissions on .sh files.
	varsSh := filepath.Join(dest, "test", "vars.sh")
	info, err := os.Stat(varsSh)
	require.NoError(t, err, "test/vars.sh not found")
	assert.NotZero(t, info.Mode()&0o111, "test/vars.sh should be executable")
}

// A scaffolded provider's go.mod runs only provider-sdk as a tool: the
// development tools are pinned in tools/go.mod, so that their dependencies
// never raise those the provider builds with.
func TestScaffoldKeepsDevelopmentToolsOutOfGoMod(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))

	data, err := os.ReadFile(filepath.Join(dest, "go.mod"))
	require.NoError(t, err)
	goMod, err := modfile.Parse("go.mod", data, nil)
	require.NoError(t, err)
	require.Len(t, goMod.Tool, 1)
	assert.Equal(t, "github.com/openeverest/openeverest/provider-sdk/v2/cmd/provider-sdk", goMod.Tool[0].Path)

	data, err = os.ReadFile(filepath.Join(dest, "tools", "go.mod"))
	require.NoError(t, err)
	tools, err := modfile.Parse("tools/go.mod", data, nil)
	require.NoError(t, err)
	assert.Equal(t, "github.com/example/provider-test-db/tools", tools.Module.Mod.Path)
	var paths []string
	for _, tool := range tools.Tool {
		paths = append(paths, tool.Path)
	}
	assert.ElementsMatch(t, []string{
		"github.com/golangci/golangci-lint/v2/cmd/golangci-lint",
		"github.com/mikefarah/yq/v4",
		"sigs.k8s.io/controller-tools/cmd/controller-gen",
	}, paths)
	for _, r := range goMod.Require {
		for _, tool := range paths {
			assert.False(t, tool == r.Mod.Path || strings.HasPrefix(tool, r.Mod.Path+"/"), "go.mod requires %s, the module of the development tool %s", r.Mod.Path, tool)
		}
	}
	_, err = os.Stat(filepath.Join(dest, "tools", "go.sum"))
	require.NoError(t, err, "go tool -modfile=tools/go.mod needs tools/go.sum")
	_, err = os.Stat(filepath.Join(dest, "tools", "go.mod.tmpl"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	makefile, err := os.ReadFile(filepath.Join(dest, "Makefile"))
	require.NoError(t, err)
	assert.Contains(t, string(makefile), "go tool -modfile=$(CURDIR)/tools/go.mod")
	assert.NotContains(t, string(makefile), "GOBIN=", "the Makefile must not go install the tools")
}

// A new provider installs core, and itself, into openeverest-system, the
// namespace of a fresh install, unless OPENEVEREST_NAMESPACE says otherwise.
func TestScaffoldInstallsIntoOpenEverestSystem(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))

	for file, want := range map[string]string{
		"dev/Tiltfile":                   `os.getenv('OPENEVEREST_NAMESPACE', 'openeverest-system')`,
		"dev/.env.example":               "OPENEVEREST_NAMESPACE=openeverest-system",
		".github/workflows/release.yaml": "-n openeverest-system",
	} {
		data, err := os.ReadFile(filepath.Clean(filepath.Join(dest, file)))
		require.NoError(t, err)
		assert.Contains(t, string(data), want, file)
	}
	project := os.DirFS(dest)
	err := fs.WalkDir(project, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(project, path)
		if err != nil {
			return err
		}
		assert.NotRegexp(t, `(^|[^-\w])everest-system`, string(data), path)
		return nil
	})
	require.NoError(t, err)
}

// The provider's pod gets no service-link variables: beside core, those of
// core's Services would land in the OPENEVEREST_ prefix.
func TestScaffoldDeploymentTurnsServiceLinksOff(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))

	objects, err := chartrender.Render(filepath.Join(dest, "charts", "provider-test-db"), chartrender.Options{})
	require.NoError(t, err)
	var deployments int
	for _, obj := range objects {
		if !obj.Own() || obj.GroupKind != (schema.GroupKind{Group: "apps", Kind: "Deployment"}) {
			continue
		}
		deployments++
		var deployment appsv1.Deployment
		require.NoError(t, yaml.Unmarshal([]byte(obj.Manifest), &deployment))
		require.NotNil(t, deployment.Spec.Template.Spec.EnableServiceLinks, obj.Name)
		assert.False(t, *deployment.Spec.Template.Spec.EnableServiceLinks, obj.Name)
	}
	assert.Equal(t, 1, deployments)
}

func TestScaffoldMonitoringExampleIsValid(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))
	defDir := filepath.Join(dest, "definition")

	scaffolded, err := os.ReadFile(filepath.Join(defDir, "monitoring.yaml"))
	require.NoError(t, err)
	_, example, found := strings.Cut(string(scaffolded), "# Example:\n")
	require.True(t, found, "definition/monitoring.yaml has no example")
	var uncommented strings.Builder
	for _, line := range strings.Split(example, "\n") {
		uncommented.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "#"), " ") + "\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(defDir, "monitoring.yaml"), []byte(uncommented.String()), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(defDir, "provider.yaml"),
		[]byte("name: test-db\ncomponents:\n  engine:\n    type: mydb\ncomponentTypes:\n  mydb:\n    kind: mydb\n"), 0o600))

	assembled, err := generate.Assemble(defDir)
	require.NoError(t, err)
	require.NotNil(t, assembled.Monitoring)
	assert.Contains(t, assembled.Monitoring["componentTypes"], "mydb")
	assert.Equal(t, map[string]any{"kind": "mydb"}, assembled.ComponentTypes["mydb"])
}

// TestScaffoldContractTemplatesAreGenerated keeps the templates a new
// project starts with identical to those generate writes for it, so a
// project renders, and is checked, before its first make generate, which
// then leaves them unchanged. Run `make generate` to update them.
func TestScaffoldContractTemplatesAreGenerated(t *testing.T) {
	t.Parallel()

	for file, want := range map[string]string{
		generate.ContractHelperFile: generate.ContractHelper,
		generate.CompatCheckFile:    generate.CompatCheck([]string{"providers.core.openeverest.io"}),
	} {
		scaffolded, err := templateFS.ReadFile(templateRoot + "/charts/__PROJECT_NAME__/templates/" + file)
		require.NoError(t, err)
		assert.Equal(t, want, string(scaffolded), file)
	}
}

// TestScaffoldRequiresTheCoreOfTheSDK keeps the core a new project requires
// identical to the one provider-sdk requires: provider-sdk built from its
// own module, as `go install` does, then links the core the project builds
// against, so it stamps the project's chart.
func TestScaffoldRequiresTheCoreOfTheSDK(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	require.NoError(t, err)
	sdk, err := compat.RequiredCoreIn("go.mod", data)
	require.NoError(t, err)
	scaffolded, err := RequiredCore()
	require.NoError(t, err)

	assert.Equal(t, sdk.Version, scaffolded.Version)
	assert.Nil(t, scaffolded.Replace, "a scaffolded project must not replace %s", compat.CoreModule)
}

// The Instance CRD accepts only the phases Pending, Provisioned and
// Terminating, which the runtime sets, and the helpers that named another
// phase are deprecated. A scaffolded provider must teach neither.
func TestScaffoldReportsFactsNotPhases(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))

	deprecatedHelper := regexp.MustCompile(`controller\.(Pending|Provisioning|Initializing|Updating|Suspending|Suspended|Resuming)\(`)
	removedPhase := regexp.MustCompile(`phase: (Provisioning|Initializing|Ready|Running|Updating|Failed|Restoring|Suspending|Suspended|Resuming)\b`)
	err := filepath.WalkDir(dest, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		assert.NotRegexp(t, deprecatedHelper, string(data), "deprecated status helper in %s", path)
		assert.NotRegexp(t, removedPhase, string(data), "removed Instance phase in %s", path)
		return nil
	})
	require.NoError(t, err)
}

func TestScaffoldOutputDirExists(t *testing.T) {
	outputDir := t.TempDir()

	cfg := &Config{
		ProviderName: "test",
		ModulePath:   "github.com/example/test",
	}

	err := Scaffold(cfg, outputDir)
	require.Error(t, err, "expected error when output directory exists")
	assert.Contains(t, err.Error(), "already exists")
}

func TestScaffoldValidation(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")

	tests := []struct {
		name string
		cfg  Config
	}{
		{"missing name", Config{ModulePath: "x"}},
		{"missing module", Config{ProviderName: "x"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			err := Scaffold(&cfg, dest)
			assert.Error(t, err, "expected validation error")
		})
	}
}

func TestScaffoldCustomTopologyName(t *testing.T) {
	outputDir := t.TempDir()
	dest := filepath.Join(outputDir, "provider-test")

	cfg := &Config{
		ProviderName: "provider-test",
		ModulePath:   "github.com/example/provider-test",
		TopologyName: "replicaSet",
	}

	err := Scaffold(cfg, dest)
	require.NoError(t, err)

	// Verify the custom topology directory was created.
	topoDir := filepath.Join(dest, "definition", "topologies", "replicaSet")
	_, err = os.Stat(topoDir)
	assert.NoError(t, err, "custom topology directory not created")

	// Verify the default standalone does NOT exist.
	standaloneDir := filepath.Join(dest, "definition", "topologies", "standalone")
	_, err = os.Stat(standaloneDir)
	assert.Error(t, err, "default standalone topology should not exist when custom topology is specified")

	// Verify topology types.go has correct package and type name.
	typesFile := filepath.Join(topoDir, "types.go")
	typesContent, err := os.ReadFile(typesFile)
	require.NoError(t, err)
	assert.Contains(t, string(typesContent), "package replicaset")
	assert.Contains(t, string(typesContent), "ReplicaSetTopologyParameters")

	// Verify provider-spec.yaml exists in chart (content is a placeholder).
	specFile := filepath.Join(dest, "charts", "provider-test", "generated", "provider-spec.yaml")
	_, err = os.Stat(specFile)
	assert.NoError(t, err, "generated/provider-spec.yaml not found in chart")
}

func TestToPascalCase(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"standalone", "Standalone"},
		{"replicaSet", "ReplicaSet"},
		{"sharded", "Sharded"},
		{"replica-set", "ReplicaSet"},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := toPascalCase(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// The scaffolded chart tells the provider where OpenEverest is through the
// contract's values, and sets a variable only when its value is: unset, the
// provider takes its own namespace (api/contract/ENVIRONMENT.md).
func TestScaffoldChartPassesWhereOpenEverestIs(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "provider-test-db")
	require.NoError(t, Scaffold(&Config{ProviderName: "test-db", ModulePath: "github.com/example/provider-test-db"}, dest))
	chrt, err := loader.Load(filepath.Join(dest, "charts", "provider-test-db"))
	require.NoError(t, err)

	podNamespace := map[string]any{
		"name":      contract.PodNamespaceEnv,
		"valueFrom": map[string]any{"fieldRef": map[string]any{"fieldPath": "metadata.namespace"}},
	}
	tests := []struct {
		name   string
		values map[string]any
		want   []any
	}{
		{name: "defaults", want: []any{podNamespace}},
		{
			name: "both set, and a key the chart does not know",
			values: map[string]any{"openeverest": map[string]any{
				"url":       "https://openeverest.example.com",
				"namespace": "core-ns",
				"caBundle":  "reserved",
			}},
			want: []any{
				podNamespace,
				map[string]any{"name": contract.URLEnv, "value": "https://openeverest.example.com"},
				map[string]any{"name": contract.NamespaceEnv, "value": "core-ns"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			values, err := chartutil.ToRenderValues(chrt, tc.values, chartutil.ReleaseOptions{Name: "p", Namespace: "providers"}, nil)
			require.NoError(t, err)
			out, err := engine.Render(chrt, values)
			require.NoError(t, err)

			var dep struct {
				Spec struct {
					Template struct {
						Spec struct {
							Containers []struct {
								Env []any `json:"env"`
							} `json:"containers"`
						} `json:"spec"`
					} `json:"template"`
				} `json:"spec"`
			}
			require.NoError(t, yaml.Unmarshal([]byte(out["provider-test-db/templates/deployment.yaml"]), &dep))
			containers := dep.Spec.Template.Spec.Containers
			require.Len(t, containers, 1)
			assert.Equal(t, tc.want, containers[0].Env)
		})
	}
}
