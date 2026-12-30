// everest
// Copyright (C) 2023 Percona LLC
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

// Package commands ...
package commands

import (
	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/commands/common"
	"github.com/openeverest/openeverest/v2/internal/cli/commands/settings"
)

var settingsCmd = &cobra.Command{
	Use:     "settings <command> [flags]",
	GroupID: groupAdmin,
	Args:    common.NoSubcommandArgs,
	Long:    "Configure OpenEverest settings",
	Short:   "Configure OpenEverest settings",
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(settingsCmd)
	cli.AddOpenEverestNamespaceFlag(settingsCmd.PersistentFlags())

	settingsCmd.AddCommand(settings.GetSettingsOIDCCmd())
	settingsCmd.AddCommand(settings.GetSettingsRBACCmd())
}
