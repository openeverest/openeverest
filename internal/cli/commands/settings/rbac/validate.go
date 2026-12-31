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
	"context"
	"errors"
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
	"github.com/openeverest/openeverest/v2/internal/upgrade"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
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
		// The policy is only read: an unsupported server gets a notice.
		_ = utils.CheckServer(cmd.Context(), l, client, utils.ReadOnly, os.Stderr)
		k = client
	}

	validation, err := validatePolicy(cmd.Context(), k, rbacValidatePolicyFilePath)
	if !rbacValidatePretty {
		if writeErr := writeValidation(os.Stdout, validation, err, cli.IsYAML(cmd)); writeErr != nil {
			logger.GetLogger().Error(writeErr)
			os.Exit(1)
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}
	if !printValidation(os.Stdout, validation, err) {
		os.Exit(1)
	}
}

type validationResult struct {
	Valid    bool     `json:"valid"`
	Error    string   `json:"error,omitempty"`
	Dropped  []string `json:"dropped,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func writeValidation(w io.Writer, validation rbac.Validation, err error, asYAML bool) error {
	result := validationResult{Valid: err == nil}
	if err != nil {
		result.Error = err.Error()
	}
	for _, rule := range validation.Dropped {
		result.Dropped = append(result.Dropped, rule.String())
	}
	for _, warning := range validation.Warnings {
		result.Warnings = append(result.Warnings, warning.String())
	}
	return cli.Encode(w, result, asYAML)
}

// errV1Policy replaces the errors of validating a policy of OpenEverest
// 1.x, which name every resource of 1.x that 2 doesn't have.
var errV1Policy = errors.New("this is a policy of OpenEverest 1.x: it names resources that OpenEverest 2 doesn't have, " +
	"such as database-clusters. openeverest-v1-to-v2 converts it when it moves the installation to OpenEverest 2: " +
	upgrade.MigrationDocsURL)

// validatePolicy validates the policy in the file at path, or else the one
// of k's namespace, as rbac.ValidatePolicy does, but returns errV1Policy
// for an invalid policy of OpenEverest 1.x.
func validatePolicy(ctx context.Context, k kubernetes.KubernetesConnector, path string) (rbac.Validation, error) {
	validation, err := rbac.ValidatePolicy(ctx, k, path)
	if err == nil {
		return validation, nil
	}
	if text, textErr := rbac.PolicyText(ctx, k, path); textErr == nil && platform.IsV1Policy(text) {
		return validation, errV1Policy
	}
	return validation, err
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
