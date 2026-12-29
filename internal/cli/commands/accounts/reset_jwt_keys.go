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
	accountsResetJWTKeysCmd = &cobra.Command{
		Use:     "reset-jwt-keys [flags]",
		Args:    cobra.NoArgs,
		Example: "openeverest accounts reset-jwt-keys",
		Long:    "Reset the JWT keys used for OpenEverest user authentication",
		Short:   "Reset the JWT keys used for OpenEverest user authentication",
		PreRun:  accountsResetJWTKeysPreRun,
		Run:     accountsResetJWTKeysRun,
	}
	accountsResetJWTKeysCfg = &accountscli.Config{Writes: true}
)

func accountsResetJWTKeysPreRun(cmd *cobra.Command, _ []string) {
	// Copy global flags to config
	accountsResetJWTKeysCfg.Pretty = cli.IsPretty(cmd)
	accountsResetJWTKeysCfg.KubeconfigPath = cmd.Flag(cli.FlagKubeconfig).Value.String()
	accountsResetJWTKeysCfg.OpenEverestNamespace = cmd.Flag(cli.FlagOpenEverestNamespace).Value.String()
}

func accountsResetJWTKeysRun(cmd *cobra.Command, _ []string) {
	cliA, err := accountscli.NewAccounts(cmd.Context(), *accountsResetJWTKeysCfg, logger.GetLogger())
	if err != nil {
		output.PrintError(err, logger.GetLogger(), accountsResetJWTKeysCfg.Pretty)
		os.Exit(1)
	}

	cliA.CreateRSAKeyPair(cmd.Context())
}

// GetResetJWTKeysCmd returns the command to reset the JWT keys used for Everest user authentication.
func GetResetJWTKeysCmd() *cobra.Command {
	return accountsResetJWTKeysCmd
}
