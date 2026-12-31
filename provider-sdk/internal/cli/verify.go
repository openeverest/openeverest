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
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/compat"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/generate"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/imagebin"
	"github.com/openeverest/openeverest/provider-sdk/v2/internal/verify"
)

var verifyOpts struct {
	chartDir       string
	definitionDir  string
	release        bool
	releaseVersion string
	apiVersions    []string
	image          string
}

func init() {
	f := verifyCmd.Flags()
	f.StringVar(&verifyOpts.chartDir, "chart-dir", "", "Path to the Helm chart directory (default: auto-detect from charts/)")
	f.StringVar(&verifyOpts.definitionDir, "definition-dir", "definition", "Path to the definition directory")
	f.BoolVar(&verifyOpts.release, "release", false, "Also fail when the provider is built against an unreleased OpenEverest")
	f.StringVar(&verifyOpts.releaseVersion, "version", "", "Also fail unless the Chart.yaml appVersion is this provider release, e.g. the version of the tag being released")
	f.StringSliceVar(&verifyOpts.apiVersions, "api-versions", nil, apiVersionsUsage)
	f.StringVar(&verifyOpts.image, "image", "", "Also check that the chart deploys this image, such as ghcr.io/<owner>/<provider>:<version>, and that it is built against the OpenEverest core go.mod requires")

	rootCmd.AddCommand(verifyCmd)
}

var verifyCmd = &cobra.Command{
	Use:          "verify",
	Short:        "Check the Helm chart is stamped with the OpenEverest it is built against",
	SilenceUsage: true,
	Long: `Render the Helm chart with its default values, without a cluster, and
check that Chart.yaml and every object OpenEverest interprets (Provider,
BackupClass, BackupStorageClass, MonitoringClass, ClusterInstancePreset) carry
the annotation openeverest.io/contract-version with the contract version of the
OpenEverest this provider is built against, the core its go.mod requires.

provider-sdk generate writes the stamp into Chart.yaml and the generated
BackupClasses; chart templates render it on other objects with
{{ include "openeverest.contract.annotations" . }}. verify also checks that
the templates generate writes, _openeverest_contract.tpl and
openeverest-compat-check.yaml, are those of this provider-sdk and the chart,
and that with compatibility.acknowledge.coreVersion set every stamped object
carries the acknowledgement, which provider-runtime reads on the Provider.

verify also checks that the chart's ClusterRoles allow what provider-runtime
requests before it starts a new build: get on the CustomResourceDefinition
providers.core.openeverest.io, where OpenEverest publishes the versions it
supports, and patch on the status of the chart's Provider, where the build
records its version. controller-gen does not read the RBAC markers of a
dependency, so internal/provider/rbac.go declares them; without them a new
build stays unready. A chart that renders no ClusterRole is not checked.

With --release, also fail when the stamp is a development contract version
(OpenEverest's contract changed since its last release) or when go.mod replaces
OpenEverest. A release names the oldest OpenEverest it works with, which users
must be able to install. Requiring a commit of OpenEverest's main branch is
fine while main's contract is still that of a release.

verify also checks the provider release: generate stamps the Chart.yaml
appVersion into the Provider's spec.release.version and into the
openeverest.io/provider-version annotation of every BackupClass, both the
chart's and those in definition/backupclasses, which the provider binary
embeds. The image is built from the commit and the chart is packaged from
it, so they must agree: a provider that runs a BackupClass stamped with
another release never accepts it. With --version, the appVersion must also be
that release. Run it with the tag's version before building a release: a
release commits ` + "`make bump VERSION=<version>`" + ` before it is tagged.

With --image, also check that the chart deploys that image, and that on every
platform the binary the image runs links the OpenEverest core go.mod requires,
the core whose contract version the chart is stamped with. provider-runtime's
startup gate checks the contract version of the core the binary links, and
OpenEverest and installers read the stamp: an image built from another commit,
or from a stale build cache, could carry a contract other than the chart's. The
image is read from its registry, which the reference must name, with the
credentials docker login stores; a registry on localhost is reached over plain
HTTP.

` + renderHelp + `

Run it as ` + "`go tool provider-sdk verify`" + ` from the provider's module.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		required, err := checkLinkedCore()
		if err != nil {
			return err
		}
		chartDir := verifyOpts.chartDir
		if chartDir == "" {
			if chartDir, err = generate.DetectChartDir(); err != nil {
				return fmt.Errorf("auto-detecting chart directory: %w; specify --chart-dir explicitly", err)
			}
		}

		opts := verify.Options{
			ChartDir:        chartDir,
			ContractVersion: contract.Version,
			Release:         verifyOpts.release,
			Core:            required,
			ReleaseVersion:  verifyOpts.releaseVersion,
			DefinitionDir:   verifyOpts.definitionDir,
			APIVersions:     verifyOpts.apiVersions,
		}
		if verifyOpts.image != "" {
			binaries, err := imagebin.ReadRemote(cmd.Context(), verifyOpts.image)
			if err != nil {
				return fmt.Errorf("reading the binaries of the image %s: %w", verifyOpts.image, err)
			}
			opts.Image = &verify.Image{Reference: verifyOpts.image, Binaries: binaries}
		}

		res, err := verify.Run(opts)
		if err != nil {
			return err
		}
		if len(res.Stamped) > 0 {
			fmt.Fprintf(os.Stderr, "Stamped with %s=%s:\n", contract.VersionAnnotation, contract.Version)
			for _, s := range res.Stamped {
				fmt.Fprintf(os.Stderr, "  %s\n", s)
			}
		}
		if len(res.Linked) > 0 {
			fmt.Fprintf(os.Stderr, "Built against the core the chart is stamped for, in %s:\n", verifyOpts.image)
			for _, s := range res.Linked {
				fmt.Fprintf(os.Stderr, "  %s\n", s)
			}
		}
		if len(res.Problems) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "%d problem(s) in %s:", len(res.Problems), chartDir)
			for _, p := range res.Problems {
				fmt.Fprintf(&b, "\n  - %s", p)
			}
			return errors.New(b.String())
		}
		fmt.Fprintln(os.Stderr, compat.Floor(contract.Version))
		return nil
	},
}

// checkLinkedCore returns the OpenEverest core the module in the working
// directory requires, after checking it is the one this binary links: the
// stamp is the contract version of the linked core, so it is only right for
// a provider built against that same core.
func checkLinkedCore() (compat.Module, error) {
	linked, err := compat.LinkedCore()
	if err != nil {
		return compat.Module{}, err
	}
	required, err := compat.RequiredCore(".")
	if err != nil {
		return compat.Module{}, err
	}
	warning, err := compat.CheckCore(linked, required)
	if err != nil {
		return compat.Module{}, err
	}
	if warning != "" {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}
	return required, nil
}
