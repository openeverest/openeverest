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

// Package backupimport provides the backup-import CLI commands.
package backupimport

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli"
	backupimportcli "github.com/openeverest/openeverest/v2/internal/cli/backupimport"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	listCmd = &cobra.Command{
		Use:     "list [flags]",
		Aliases: []string{"ls"},
		Args:    cobra.NoArgs,
		Short:   "List backup imports",
		Long: `List the BackupImport resources of a namespace via the OpenEverest API.

Displays a table with NAME, NAMESPACE, CLASS, STORAGE, STATE, DISCOVERED (the
restorable backups found in the storage), CREATED (the Backups created for
them), AGE and MESSAGE, newest first. A long message is cut short; use
'backup-import get' to read all of it. Pass -o json / --verbose to get the
raw API response instead of the formatted table.`,
		Example: `  # List the backup imports in a namespace
  openeverest backup-import list --namespace everest

  # JSON output — the imports that did not succeed, and why
  openeverest backup-import list --namespace everest -o json \
    | jq '.[] | select(.status.state != "Succeeded") | {name: .metadata.name, message: .status.message}'

  # Specific cluster and context
  openeverest backup-import list --namespace everest --cluster staging --context staging-ctx`,
		PreRun: listPreRun,
		Run:    listRun,
	}
	listCfg  = &backupimportcli.Config{}
	listOpts = &backupimportcli.ListOptions{}
)

func init() {
	listCmd.Flags().StringVarP(&listOpts.Namespace, cli.FlagBackupImportNamespace, "n", "", "Namespace to list backup imports from (required)")
	listCmd.Flags().StringVar(&listOpts.Cluster, cli.FlagBackupImportCluster, "main", "Cluster name")
	listCmd.Flags().StringVar(&listOpts.Context, cli.FlagBackupImportContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")

	_ = listCmd.MarkFlagRequired(cli.FlagBackupImportNamespace)
}

func listPreRun(cmd *cobra.Command, _ []string) {
	listCfg.Pretty = cli.IsPretty(cmd)
	listCfg.YAML = cli.IsYAML(cmd)
}

func listRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), listCfg.Pretty)
		os.Exit(1)
	}

	runner := backupimportcli.NewListRunner(*listCfg, logger.GetLogger())
	if err := runner.Run(cmd.Context(), *listOpts, cfgPath); err != nil {
		output.PrintError(err, logger.GetLogger(), listCfg.Pretty)
		os.Exit(1)
	}
}

// GetListCmd returns the list command.
func GetListCmd() *cobra.Command {
	return listCmd
}
