// everest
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

// Package auth holds commands for the auth subcommand.
package auth

import (
	"cmp"
	"os"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/api/v2/contract"
	accountscli "github.com/openeverest/openeverest/v2/internal/accounts/cli"
	"github.com/openeverest/openeverest/v2/internal/cli"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/tui"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	loginCmd = &cobra.Command{
		Use:     "login [flags]",
		Args:    cobra.NoArgs,
		Example: "openeverest auth login --server http://localhost:8080 --username admin",
		Short:   "Log in to an OpenEverest server",
		Long: `Authenticate with an OpenEverest server and store credentials locally.

Exchanges your username and password for an access token and refresh token,
persisted to the CLI's config file: openeverest/config.yaml in your user
configuration directory (~/.config on Linux, ~/Library/Application Support
on macOS, %AppData% on Windows), or the file OPENEVEREST_CONFIG names. The
context is named username@host:port by default; use --context-name to
override.

The server, username and password default to OPENEVEREST_URL,
OPENEVEREST_USERNAME and OPENEVEREST_PASSWORD; a flag takes precedence
over its variable, and anything still missing is prompted for.`,
		PreRun: loginPreRun,
		Run:    loginRun,
	}
	loginCfg  = &authcli.Config{}
	loginOpts = &authcli.LoginOptions{}
)

func init() {
	loginCmd.Flags().StringVar(&loginOpts.Server, cli.FlagAuthServer, "", "OpenEverest server URL (e.g. http://localhost:8080; default: $OPENEVEREST_URL)")
	loginCmd.Flags().StringVarP(&loginOpts.Username, cli.FlagAccountsUsername, "u", "", "Username (default: $OPENEVEREST_USERNAME)")
	loginCmd.Flags().StringVarP(&loginOpts.Password, cli.FlagAccountsCreatePassword, "p", "", "Password (default: $OPENEVEREST_PASSWORD)")
	loginCmd.Flags().StringVar(&loginOpts.ContextName, cli.FlagAuthContextName, "", "Context name (default: server hostname)")
}

func loginPreRun(cmd *cobra.Command, _ []string) { //nolint:revive
	loginCfg.Pretty = cli.IsPretty(cmd)
	loginOpts.Server = cmp.Or(loginOpts.Server, os.Getenv(contract.URLEnv))
	loginOpts.Username = cmp.Or(loginOpts.Username, os.Getenv(contract.UsernameEnv))
	loginOpts.Password = cmp.Or(loginOpts.Password, os.Getenv(contract.PasswordEnv))

	if loginOpts.Server == "" {
		server, err := tui.NewInput(cmd.Context(), "OpenEverest server URL").Run()
		if err != nil {
			output.PrintError(err, logger.GetLogger(), loginCfg.Pretty)
			os.Exit(1)
		}
		loginOpts.Server = server
	}

	if loginOpts.Username == "" {
		username, err := accountscli.PopulateUsername(cmd.Context())
		if err != nil {
			output.PrintError(err, logger.GetLogger(), loginCfg.Pretty)
			os.Exit(1)
		}
		loginOpts.Username = username
	}

	if loginOpts.Password == "" {
		password, err := tui.NewInputPassword(cmd.Context(), "Provide password").Run()
		if err != nil {
			output.PrintError(err, logger.GetLogger(), loginCfg.Pretty)
			os.Exit(1)
		}
		loginOpts.Password = password
	}
}

func loginRun(cmd *cobra.Command, _ []string) { //nolint:revive
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), loginCfg.Pretty)
		os.Exit(1)
	}

	lo := authcli.NewLogin(*loginCfg, logger.GetLogger())
	if err := lo.Run(cmd.Context(), *loginOpts, cfgPath); err != nil {
		output.PrintError(err, logger.GetLogger(), loginCfg.Pretty)
		os.Exit(1)
	}
}

// GetLoginCmd returns the login command.
func GetLoginCmd() *cobra.Command {
	return loginCmd
}
