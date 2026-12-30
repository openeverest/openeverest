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

// Package accounts holds commands for accounts command.
package accounts

import (
	"os"

	"github.com/spf13/cobra"

	accountscli "github.com/openeverest/openeverest/v2/internal/accounts/cli"
	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	accountsDeleteCmd = &cobra.Command{
		Use:     "delete [flags]",
		Args:    cobra.NoArgs,
		Example: "openeverest accounts delete --username user1",
		Short:   "Delete an existing OpenEverest user account",
		Long:    "Delete an existing OpenEverest user account",
		PreRun:  accountsDeletePreRun,
		Run:     accountsDeleteRun,
	}
	accountsDeleteCfg      = &accountscli.Config{Writes: true}
	accountsDeleteUsername string
)

func init() {
	// local command flags
	accountsDeleteCmd.Flags().StringVarP(&accountsDeleteUsername, cli.FlagAccountsUsername, "u", "", "Username of the account")
}

func accountsDeletePreRun(cmd *cobra.Command, _ []string) {
	// Copy global flags to config
	accountsDeleteCfg.Pretty = cli.IsPretty(cmd)
	accountsDeleteCfg.KubeconfigPath = cmd.Flag(cli.FlagKubeconfig).Value.String()
	accountsDeleteCfg.OpenEverestNamespace = cmd.Flag(cli.FlagOpenEverestNamespace).Value.String()

	// Check username
	if accountsDeleteUsername != "" {
		// Validate provided username to be deleted.
		if err := accountscli.ValidateUsername(accountsDeleteUsername); err != nil {
			output.PrintError(err, logger.GetLogger(), accountsDeleteCfg.Pretty)
			os.Exit(1)
		}
	} else {
		// Ask user in interactive mode to provide username to delete.
		username, err := accountscli.PopulateUsername(cmd.Context())
		if err != nil {
			output.PrintError(err, logger.GetLogger(), accountsDeleteCfg.Pretty)
			os.Exit(1)
		}
		accountsDeleteUsername = username
	}
}

func accountsDeleteRun(cmd *cobra.Command, _ []string) {
	cliA, err := accountscli.NewAccounts(cmd.Context(), *accountsDeleteCfg, logger.GetLogger())
	if err != nil {
		output.PrintError(err, logger.GetLogger(), accountsDeleteCfg.Pretty)
		os.Exit(1)
	}

	if err := cliA.Delete(cmd.Context(), accountsDeleteUsername); err != nil {
		output.PrintError(err, logger.GetLogger(), accountsDeleteCfg.Pretty)
		os.Exit(1)
	}
}

// GetDeleteCmd returns the command to delete account.
func GetDeleteCmd() *cobra.Command {
	return accountsDeleteCmd
}
