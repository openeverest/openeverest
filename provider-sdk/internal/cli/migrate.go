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
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/migrate"
)

var migrateOpts struct {
	dir     string
	version string
	tidy    bool
}

func init() {
	f := migrateCmd.Flags()
	f.StringVar(&migrateOpts.dir, "dir", ".", "Root directory of the module to migrate")
	f.StringVar(&migrateOpts.version, "version", "", "Version of the OpenEverest modules to require (default: the version this provider-sdk is released with)")
	f.BoolVar(&migrateOpts.tidy, "tidy", false, "Run go mod tidy afterwards, unless something is left to fix by hand")

	rootCmd.AddCommand(migrateCmd)
}

var migrateCmd = &cobra.Command{
	Use:          "migrate",
	Short:        "Move a provider or integration onto the OpenEverest modules of provider-sdk/v2",
	SilenceUsage: true,
	Long: `Migrate the Go module in the working directory, a provider or an
integration built against OpenEverest up to v2.0.0-alpha.2 and provider-sdk
v0, onto the modules OpenEverest split its repository into:

  ` + migrate.APIModule + `             the API types, the contract and the CRDs
  ` + migrate.RuntimeModule + `  provider-runtime
  ` + migrate.StorageClassesModule + `  the BackupStorageClass decoders
  ` + migrate.ClientModule + `          the Go client of the HTTP API
  ` + migrate.SDKModule + `    provider-sdk and classgen

It rewrites the imports of every Go file of the module, the labels that moved
from core's pkg/common to the contract package, and the calls of the
BackupStorage helpers provider-runtime removed, Context.BackupStorageS3 and
controller.NewS3Client, which it implements in internal/openeverestcompat on
top of the APIs that replace them. It updates go.mod: it drops
` + migrate.OldCoreModule + ` and ` + migrate.OldSDKModule + `, requires the new
modules the code uses at --version, and rewrites the tool directives of
provider-sdk and classgen. It records the migration in .provider-sdk.yaml.

It is idempotent: a second run reports nothing to do. What it cannot migrate,
such as a use of a core package that is internal now, it reports with the
error the build gives, and so it does a dependency that still requires
` + migrate.OldCoreModule + `: such a build links both sets of API types,
which fails to compile where they meet, or panics with "Double registration of
different types" where both register in one scheme.

Run it with the provider-sdk of the release to migrate to:

  go run ` + migrate.SDKModule + `/cmd/provider-sdk@<version> migrate --tidy`,
	RunE: func(cmd *cobra.Command, args []string) error {
		version := migrateOpts.version
		if version == "" {
			v, err := migrate.LinkedVersion()
			if err != nil {
				return err
			}
			version = v
		}
		res, err := migrate.Run(migrate.Options{
			Dir:               migrateOpts.dir,
			Version:           version,
			Tidy:              migrateOpts.tidy,
			CheckDependencies: true,
		})
		if res != nil {
			printMigration(os.Stdout, res)
		}
		if err != nil {
			return err
		}
		if len(res.Problems) > 0 || len(res.Blockers) > 0 {
			return fmt.Errorf("%d problem(s) and %d dependency(ies) left to fix by hand, listed above", len(res.Problems), len(res.Blockers))
		}
		return nil
	},
}

// printMigration prints what a migration changed and what is left to do.
func printMigration(w io.Writer, res *migrate.Result) {
	if res.NothingToDo() {
		fmt.Fprintf(w, "Nothing to do: the module is on the OpenEverest modules at %s.\n", res.Version)
	} else {
		fmt.Fprintf(w, "Migrated to the OpenEverest modules at %s:\n", res.Version)
		for _, c := range res.Changes {
			mark := "M"
			if c.Created {
				mark = "A"
			}
			fmt.Fprintf(w, "  %s %s\n", mark, c.Path)
			for _, n := range c.Notes {
				fmt.Fprintf(w, "      %s\n", n)
			}
		}
	}
	for _, s := range res.Warnings {
		fmt.Fprintf(w, "\nWarning: %s\n", s)
	}
	if len(res.Problems) > 0 {
		fmt.Fprintf(w, "\nFix by hand before go mod tidy, which would require %s again for them:\n", migrate.OldCoreModule)
		for _, p := range res.Problems {
			fmt.Fprintf(w, "  %s\n", p)
		}
	}
	if len(res.Blockers) > 0 {
		fmt.Fprintf(w, "\nThese dependencies still require the old modules:\n")
		for _, b := range res.Blockers {
			fmt.Fprintf(w, "  %s\n", b)
		}
		fmt.Fprintf(w, `A dependency built against %s links its API types beside those of
%s. Where the two meet, go build reports errors such as
  cannot use x (variable of type *"%s/core/v1alpha1".Instance) as *"%s/api/core/v1alpha1".Instance value
and where both register in one scheme, the provider panics at startup with
  Double registration of different types for core.openeverest.io/v1alpha1, Kind=Instance
Bump each of them to a release built on %s, or migrate it first.
`, migrate.OldCoreModule, migrate.APIModule, migrate.APIModule, migrate.OldCoreModule, migrate.APIModule)
	}
	if len(res.References) > 0 {
		fmt.Fprintf(w, "\nReview by hand: these name the old modules in strings or files other than Go sources:\n")
		for _, r := range res.References {
			fmt.Fprintf(w, "  %s\n", r)
		}
	}
	goModChanged := false
	for _, c := range res.Changes {
		goModChanged = goModChanged || c.Path == "go.mod"
	}
	switch {
	case len(res.Problems) > 0:
		fmt.Fprintf(w, "\nNext: fix the problems above, then run go mod tidy && go build ./... && go test ./...\n")
	case res.Tidied:
		fmt.Fprintf(w, "\nRan go mod tidy. Next: go build ./... && go test ./...\n")
	case goModChanged:
		fmt.Fprintf(w, "\nNext: go mod tidy && go build ./... && go test ./...\n")
	}
}
