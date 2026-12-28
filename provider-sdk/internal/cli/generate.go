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

package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/compat"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/generate"
)

var generateOpts struct {
	definitionDir string
	chartDir      string
	typesPackages []string
	apiVersions   []string
	referenceDoc  string
}

func init() {
	f := generateCmd.Flags()
	f.StringVar(&generateOpts.definitionDir, "definition-dir", "definition", "Path to the definition directory")
	f.StringVar(&generateOpts.chartDir, "chart-dir", "", "Path to the Helm chart directory (default: auto-detect from provider name)")
	f.StringSliceVar(&generateOpts.typesPackages, "types-package", nil, "Go package patterns containing type definitions (default: ./definition/...)")
	f.StringSliceVar(&generateOpts.apiVersions, "api-versions", nil, apiVersionsUsage)
	f.StringVar(&generateOpts.referenceDoc, "reference-doc", "", "Write a Markdown reference of every field to this path, e.g. docs/reference.md")

	rootCmd.AddCommand(generateCmd)
}

var generateCmd = &cobra.Command{
	Use:          "generate",
	Short:        "Generate Provider CR spec for Helm chart from definition/ files",
	SilenceUsage: true,
	Long: `Read the definition/ directory, resolve Go type schemas, and generate
the Provider CR spec YAML for the Helm chart.

The generated file is written to charts/<name>/generated/provider-spec.yaml,
following the same intermediate-file pattern used for RBAC rules
(generated via controller-gen + yq → charts/.../generated/rbac-rules.yaml).

The Helm chart template then includes the generated spec using:
  {{ .Files.Get "generated/provider-spec.yaml" | nindent 0 }}

Usage via go:generate (in gen.go):

  //go:generate go tool provider-sdk generate

The command reads definition/provider.yaml, definition/versions.yaml,
the optional definition/monitoring.yaml, and
definition/topologies/*/topology.yaml to build the Provider CR spec.

If any topology or component references a Go type via parametersSchema, the
command loads the specified Go packages and performs
static type analysis to generate OpenAPI schemas.

It also stamps the chart with the contract version of the OpenEverest the
provider is built against: the annotation openeverest.io/contract-version in
Chart.yaml and on the generated BackupClasses, and the helper
templates/_openeverest_contract.tpl that renders it on the Provider and the
other objects OpenEverest interprets, with the annotations set in the chart
value openeverest.annotations. The stamp is that of the core this binary
links, so generate refuses to run when it is not the core the module
requires: run it as ` + "`go tool provider-sdk`" + `.

Last, it writes templates/openeverest-compat-check.yaml, which fails the
chart's render on an OpenEverest that does not serve the stamp, reading the
CRDs of the objects the chart applies with its default values.

With --reference-doc, it also writes a Markdown reference of every field of
an Instance's spec, and of the values the provider defines for BackupClasses,
Secrets, ConfigMaps and monitoring integrations. It fails if a field the
provider defines has no doc comment, and warns about undocumented fields of
the OpenEverest API.

` + renderHelp,
	RunE: func(cmd *cobra.Command, args []string) error {
		if _, err := checkLinkedCore(); err != nil {
			return err
		}
		if err := generate.Run(generate.Options{
			DefinitionDir: generateOpts.definitionDir,
			ChartDir:      generateOpts.chartDir,
			TypesPackages: generateOpts.typesPackages,
			APIVersions:   generateOpts.apiVersions,
			ReferenceDoc:  generateOpts.referenceDoc,
		}); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, compat.Floor(contract.Version))
		return nil
	},
}
