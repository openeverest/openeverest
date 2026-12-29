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

// Package rbac provides RBAC settings CLI commands.
package rbac

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/utils"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/logger"
	"github.com/openeverest/openeverest/v2/internal/rbac"
)

var (
	settingsRBACValidateCmd = &cobra.Command{
		Use:     "validate [flags]",
		Args:    cobra.NoArgs,
		Long:    "Validate RBAC settings",
		Short:   "Validate RBAC settings",
		Example: "openeverest settings rbac validate --policy-file <file_path>",
		PreRun:  settingsRBACValidatePreRun,
		Run:     settingsRBACValidateRun,
	}
	rbacValidatePolicyFilePath string
	rbacValidateKubeconfigPath string
	rbacValidateNamespace      string
	rbacValidatePretty         bool
)

func init() {
	// local command flags
	settingsRBACValidateCmd.Flags().StringVar(&rbacValidatePolicyFilePath, cli.FlagRBACPolicyFile, "", "Path to the policy file to use, otherwise use policy from OpenEverest deployment.")
}

func settingsRBACValidatePreRun(cmd *cobra.Command, _ []string) {
	// Copy global flags to config
	rbacValidatePretty = cli.IsPretty(cmd)
	rbacValidateKubeconfigPath = cmd.Flag(cli.FlagKubeconfig).Value.String()
	rbacValidateNamespace = cmd.Flag(cli.FlagOpenEverestNamespace).Value.String()
}

func settingsRBACValidateRun(cmd *cobra.Command, _ []string) {
	var k kubernetes.KubernetesConnector
	if rbacValidatePolicyFilePath == "" {
		// check over policy in Everest deployment (ConfigMap).
		var l *zap.SugaredLogger
		if rbacValidatePretty {
			l = zap.NewNop().Sugar()
		} else {
			l = logger.GetLogger().With("component", "rbac")
		}

		client, err := utils.NewKubeConnector(cmd.Context(), l, rbacValidateKubeconfigPath, rbacValidateNamespace)
		if err != nil {
			logger.GetLogger().Error(err)
			os.Exit(1)
		}
		k = client
	}

	validation, err := rbac.ValidatePolicy(cmd.Context(), k, rbacValidatePolicyFilePath)
	if !printValidation(os.Stdout, validation, err) {
		os.Exit(1)
	}
}

// printValidation prints the outcome of validating a policy and reports
// whether the policy is valid. A valid policy may still have lines that can
// never match, which Everest ignores, and lines that likely don't do what
// their author meant: both are printed as warnings.
func printValidation(w io.Writer, validation rbac.Validation, err error) bool {
	if err != nil {
		_, _ = fmt.Fprint(w, output.Failure("Invalid"))
		msg := err.Error()
		msg = strings.Join(strings.Split(msg, "\n"), " - ")
		_, _ = fmt.Fprintln(w, msg)
		return false
	}
	for _, d := range validation.Dropped {
		_, _ = fmt.Fprint(w, output.Warn("Line %s; OpenEverest ignores it", d))
	}
	for _, warning := range validation.Warnings {
		_, _ = fmt.Fprint(w, output.Warn("Line %s", warning))
	}
	_, _ = fmt.Fprintln(w, output.Success("Valid"))
	return true
}

// GetSettingsRBACValidateCmd returns the command to validate RBAC policies.
func GetSettingsRBACValidateCmd() *cobra.Command {
	return settingsRBACValidateCmd
}
