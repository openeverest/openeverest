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

const canCmdLong = `Test whether a subject, a user or a role such as role:admin, may perform an
action on an object of an RBAC resource, according to OpenEverest's RBAC
policy.

The object is cluster/namespace/name for a resource in a namespace, such as
instances, backups and restores; cluster/name for a resource of a cluster,
such as providers and backup-classes; and name for clusters. Any segment may
be a pattern, such as dev-*, and '*' or 'all' stands for every object of the
resource. The cluster OpenEverest runs in is named main.

The shell expands an unquoted asterisk (*), so quote it.`

const canCmdExamples = `  # Can user alice read instance mongo-1 in namespace dev?
  openeverest settings rbac can alice read instances main/dev/mongo-1

  # Can alice perform every action on that instance?
  openeverest settings rbac can alice '*' instances main/dev/mongo-1

  # Can role:admin update backup nightly-1 in namespace prod?
  openeverest settings rbac can role:admin update backups main/prod/nightly-1

  # Can user bob delete every backup in namespace prod?
  openeverest settings rbac can bob delete backups 'main/prod/*'

  # Can bob create a restore in every namespace of every cluster?
  openeverest settings rbac can bob create restores all

  # Can alice read every provider? Providers belong to a cluster: cluster/name.
  openeverest settings rbac can alice read providers 'main/*'`

var (
	settingsRBACCanCmd = &cobra.Command{
		Use:     "can <subject> <action> <resource> <object> [flags]",
		Args:    cobra.ExactArgs(4),
		Long:    canCmdLong,
		Short:   "Test RBAC policy",
		Example: canCmdExamples,
		PreRunE: settingsRBACCanPreRunE,
		Run:     settingsRBACCanRun,
	}
	rbacCanPolicyFilePath string
	rbacCanKubeconfigPath string
	rbacCanNamespace      string
	rbacCanPretty         bool
)

func init() {
	// local command flags
	settingsRBACCanCmd.Flags().StringVar(&rbacCanPolicyFilePath, cli.FlagRBACPolicyFile, "", "Path to the policy file to use, otherwise use policy from OpenEverest deployment.")
}

func settingsRBACCanPreRunE(cmd *cobra.Command, args []string) error {
	// validate action
	if !rbac.ValidateAction(args[1]) {
		return fmt.Errorf(
			"invalid action '%s'. Supported actions: %s",
			args[1], strings.Join(rbac.SupportedActions, `,`),
		)
	}

	// Copy global flags to config
	rbacCanPretty = cli.IsPretty(cmd)
	rbacCanKubeconfigPath = cmd.Flag(cli.FlagKubeconfig).Value.String()
	rbacCanNamespace = cmd.Flag(cli.FlagOpenEverestNamespace).Value.String()
	return nil
}

func settingsRBACCanRun(cmd *cobra.Command, args []string) {
	var k kubernetes.KubernetesConnector
	if rbacCanPolicyFilePath == "" {
		// check over policy in Everest deployment (ConfigMap).
		var l *zap.SugaredLogger
		if rbacCanPretty {
			l = zap.NewNop().Sugar()
		} else {
			l = logger.GetLogger().With("component", "rbac")
		}

		client, err := utils.NewKubeConnector(cmd.Context(), l, rbacCanKubeconfigPath, rbacCanNamespace)
		if err != nil {
			output.PrintError(err, logger.GetLogger(), rbacCanPretty)
			os.Exit(1)
		}
		// The policy is only read: an unsupported server gets a notice.
		_ = utils.CheckServer(cmd.Context(), l, client, utils.ReadOnly, os.Stderr)
		k = client
	}

	can, err := rbac.Can(cmd.Context(), rbacCanPolicyFilePath, k, args...)
	if err != nil {
		output.PrintError(err, logger.GetLogger(), rbacCanPretty)
		os.Exit(1)
	}

	if err := writeCan(os.Stdout, can, rbacCanPretty, cli.IsYAML(cmd)); err != nil {
		output.PrintError(err, logger.GetLogger(), rbacCanPretty)
		os.Exit(1)
	}
}

func writeCan(w io.Writer, can, pretty, asYAML bool) error {
	if !pretty {
		return cli.Encode(w, struct {
			Can bool `json:"can"`
		}{Can: can}, asYAML)
	}
	answer := "No"
	if can {
		answer = "Yes"
	}
	_, err := fmt.Fprintln(w, answer)
	return err
}

// GetSettingsRBACCanCmd returns the command to test RBAC policy.
func GetSettingsRBACCanCmd() *cobra.Command {
	return settingsRBACCanCmd
}
