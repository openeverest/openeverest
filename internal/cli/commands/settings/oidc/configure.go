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

// Package oidc provides OIDC settings CLI commands.
package oidc

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/oidc"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	settingsOIDCConfigureCmd = &cobra.Command{
		Use:  "configure [flags]",
		Args: cobra.NoArgs,
		Long: `Configure OIDC settings: write them to the openeverest-settings ConfigMap and restart the API server.

When the chart renders that ConfigMap from its server.oidc value, or it or the
API server's Deployment carries a mark only Argo CD, Flux or Rancher Fleet sets
(their tracking labels and annotations, or Argo CD's and Flux's field managers,
such as argocd-controller), a change made in the cluster would be put back, so
the command refuses. Set
server.oidc in the chart's values instead: --print-values prints them. When one
of them has only the app.kubernetes.io/instance label outside a Helm release,
which Argo CD tracks by default and other tools set too, the command warns and
goes ahead.`,
		Short: "Configure OIDC settings",
		Example: `openeverest settings oidc configure --issuer-url https://example.com --client-id 123456 --scopes openid,profile,email,groups
openeverest settings oidc configure --issuer-url https://example.com --client-id 123456 --print-values`,
		PreRun: settingsOIDCConfigurePreRun,
		Run:    settingsOIDCConfigureRun,
	}
	settingsOIDCConfigureCfg = &oidc.Config{}
	scopes                   string
	printValues              bool
)

func init() {
	// local command flags
	settingsOIDCConfigureCmd.Flags().StringVar(&settingsOIDCConfigureCfg.IssuerURL, cli.FlagOIDCIssuerURL, "", "OIDC issuer url")
	settingsOIDCConfigureCmd.Flags().StringVar(&settingsOIDCConfigureCfg.ClientID, cli.FlagOIDCClientID, "", "OIDC application client ID")
	settingsOIDCConfigureCmd.Flags().StringVar(&scopes, cli.FlagOIDCScopes, strings.Join(common.DefaultOIDCScopes, ","), "Comma-separated list of scopes")
	settingsOIDCConfigureCmd.Flags().BoolVar(&printValues, oidc.FlagPrintValues, false,
		"Print the core chart's server.oidc values for these flags, and write nothing. Use it when Helm values, Argo CD or Flux manage OpenEverest")
}

func settingsOIDCConfigurePreRun(cmd *cobra.Command, _ []string) {
	// Copy global flags to config
	settingsOIDCConfigureCfg.Pretty = cli.IsPretty(cmd)
	settingsOIDCConfigureCfg.KubeconfigPath = cmd.Flag(cli.FlagKubeconfig).Value.String()
	settingsOIDCConfigureCfg.OpenEverestNamespace = cmd.Flag(cli.FlagOpenEverestNamespace).Value.String()

	// Check if issuer URL is provided
	if settingsOIDCConfigureCfg.IssuerURL == "" {
		// Ask user to provide issuer URL in interactive mode
		if err := settingsOIDCConfigureCfg.PopulateIssuerURL(cmd.Context()); err != nil {
			output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
			os.Exit(1)
		}
	} else {
		// Validate issuer URL provided by user in flags
		if err := oidc.ValidateURL(settingsOIDCConfigureCfg.IssuerURL); err != nil {
			output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
			os.Exit(1)
		}
	}

	// Check if Client ID is provided
	if settingsOIDCConfigureCfg.ClientID == "" {
		// Ask user to provide client ID in interactive mode
		if err := settingsOIDCConfigureCfg.PopulateClientID(cmd.Context()); err != nil {
			output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
			os.Exit(1)
		}
	} else {
		// Validate client ID provided by user in flags
		if err := oidc.ValidateClientID(settingsOIDCConfigureCfg.ClientID); err != nil {
			output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
			os.Exit(1)
		}
	}

	// Validate scopes (default or provided by user in flags)
	scopesList := strings.Split(scopes, ",")
	if err := oidc.ValidateScopes(scopesList); err != nil {
		output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
		os.Exit(1)
	}
	settingsOIDCConfigureCfg.Scopes = scopesList
}

func settingsOIDCConfigureRun(cmd *cobra.Command, _ []string) {
	if printValues {
		values, err := oidc.Values(*settingsOIDCConfigureCfg)
		if err != nil {
			output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(values)
		return
	}

	op, err := oidc.NewOIDC(cmd.Context(), *settingsOIDCConfigureCfg, logger.GetLogger())
	if err != nil {
		output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
		os.Exit(1)
	}

	if err := op.Run(cmd.Context()); err != nil {
		output.PrintError(err, logger.GetLogger(), settingsOIDCConfigureCfg.Pretty)
		os.Exit(1)
	}
}

// GetSettingsOIDCConfigureCmd returns the command to configure OIDC settings.
func GetSettingsOIDCConfigureCmd() *cobra.Command {
	return settingsOIDCConfigureCmd
}
