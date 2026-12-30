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
	"github.com/openeverest/openeverest/v2/internal/cli/commands/accounts"
	"github.com/openeverest/openeverest/v2/internal/cli/commands/common"
)

var accountsCmd = &cobra.Command{
	Use:     "accounts <command> [flags]",
	GroupID: groupAdmin,
	Args:    common.NoSubcommandArgs,
	Long:    "Manage OpenEverest accounts",
	Short:   "Manage OpenEverest accounts",
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(accountsCmd)
	cli.AddOpenEverestNamespaceFlag(accountsCmd.PersistentFlags())

	accountsCmd.AddCommand(accounts.GetCreateCmd())
	accountsCmd.AddCommand(accounts.GetListCmd())
	accountsCmd.AddCommand(accounts.GetDeleteCmd())
	accountsCmd.AddCommand(accounts.GetSetPasswordCmd())
	accountsCmd.AddCommand(accounts.GetResetJWTKeysCmd())
	accountsCmd.AddCommand(accounts.GetInitAdminPasswordCmd())
}
