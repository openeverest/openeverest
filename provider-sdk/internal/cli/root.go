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
)

var rootCmd = &cobra.Command{
	Use:   "provider-sdk",
	Short: "OpenEverest Provider SDK CLI",
	Long: `Provider SDK CLI tool for OpenEverest provider developers.

Provides utilities for scaffolding and extending provider projects.

Commands:
  init          Scaffold a new provider project from the built-in template
  add component Add a new component to an existing provider project
  add topology  Add a new topology to an existing provider project
  generate      Generate Provider CR spec from definition/ files
  verify        Check the chart is stamped with the OpenEverest it is built against
  migrate       Move a provider onto the OpenEverest modules of provider-sdk/v2`,
	// Execute prints the error once; cobra would print it a second time.
	SilenceErrors: true,
}

// Execute executes the root command.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}
