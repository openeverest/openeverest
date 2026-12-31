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
	deleteCmd = &cobra.Command{
		Use:   "delete [flags]",
		Args:  cobra.NoArgs,
		Short: "Delete a backup import",
		Long: `Delete a BackupImport through the OpenEverest API.

This only removes the record of the import. The Backups it created and the
data in the storage are kept; use 'backup delete' for those. An import that
is still running may go on to create Backups after it is deleted.

Asks for confirmation first. Pass --yes/-y to skip the prompt; in a
non-interactive context (no terminal, or -o json|yaml) omitting --yes fails
immediately instead of hanging on a prompt nobody can answer.

--ignore-not-found treats an already-absent backup import as success and
skips the confirmation prompt, since there's nothing to confirm.`,
		Example: `  # Delete a backup import
  openeverest backup-import delete --name old-cluster --namespace everest

  # Scripted cleanup
  openeverest backup-import delete --name old-cluster --namespace everest -y --ignore-not-found`,
		PreRun: deletePreRun,
		Run:    deleteRun,
	}
	deleteCfg  = &backupimportcli.Config{}
	deleteOpts = &backupimportcli.DeleteOptions{}
)

func init() {
	deleteCmd.Flags().StringVar(&deleteOpts.Name, cli.FlagBackupImportName, "", "Backup import name (required)")
	deleteCmd.Flags().StringVarP(&deleteOpts.Namespace, cli.FlagBackupImportNamespace, "n", "", "Namespace the backup import is in (required)")
	deleteCmd.Flags().StringVar(&deleteOpts.Cluster, cli.FlagBackupImportCluster, "main", "Cluster name")
	deleteCmd.Flags().StringVar(&deleteOpts.Context, cli.FlagBackupImportContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")
	deleteCmd.Flags().BoolVarP(&deleteOpts.Yes, cli.FlagYes, "y", false, "Skip the confirmation prompt")
	deleteCmd.Flags().BoolVar(&deleteOpts.IgnoreNotFound, cli.FlagBackupImportIgnoreNotFound, false, "Treat \"backup import already gone\" as a successful delete instead of an error")

	_ = deleteCmd.MarkFlagRequired(cli.FlagBackupImportName)
	_ = deleteCmd.MarkFlagRequired(cli.FlagBackupImportNamespace)
}

func deletePreRun(cmd *cobra.Command, _ []string) {
	deleteCfg.Pretty = cli.IsPretty(cmd)
	deleteCfg.YAML = cli.IsYAML(cmd)
	deleteOpts.MachineReadable = cli.IsMachineReadable(cmd)
}

func deleteRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), deleteCfg.Pretty)
		os.Exit(1)
	}

	deleter := backupimportcli.NewDeleter(*deleteCfg, logger.GetLogger())
	if err := deleter.Run(cmd.Context(), *deleteOpts, cfgPath); err != nil {
		output.PrintError(err, logger.GetLogger(), deleteCfg.Pretty)
		os.Exit(1)
	}
}

// GetDeleteCmd returns the delete command.
func GetDeleteCmd() *cobra.Command {
	return deleteCmd
}
