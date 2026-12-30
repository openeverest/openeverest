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
	getCmd = &cobra.Command{
		Use:   "get [flags]",
		Args:  cobra.NoArgs,
		Short: "Show a backup import",
		Long: `Show a BackupImport via the OpenEverest API: its class and storage, its
state, how many restorable backups it discovered in the storage, how many
Backups it created for them, and the full message that explains the state.

Fewer Backups are created than discovered when some of the data is already
tracked in the namespace. Pass -o json / --verbose to get the raw API
response instead of the summary.`,
		Example: `  # Show a backup import
  openeverest backup-import get --name old-cluster --namespace everest

  # JSON output — only the state
  openeverest backup-import get --name old-cluster --namespace everest -o json | jq -r '.status.state'

  # Specific cluster and context
  openeverest backup-import get --name old-cluster --namespace everest --cluster staging --context staging-ctx`,
		PreRun: getPreRun,
		Run:    getRun,
	}
	getCfg  = &backupimportcli.Config{}
	getOpts = &backupimportcli.GetOptions{}
)

func init() {
	getCmd.Flags().StringVar(&getOpts.Name, cli.FlagBackupImportName, "", "Backup import name (required)")
	getCmd.Flags().StringVarP(&getOpts.Namespace, cli.FlagBackupImportNamespace, "n", "", "Namespace the backup import is in (required)")
	getCmd.Flags().StringVar(&getOpts.Cluster, cli.FlagBackupImportCluster, "main", "Cluster name")
	getCmd.Flags().StringVar(&getOpts.Context, cli.FlagBackupImportContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")

	_ = getCmd.MarkFlagRequired(cli.FlagBackupImportName)
	_ = getCmd.MarkFlagRequired(cli.FlagBackupImportNamespace)
}

func getPreRun(cmd *cobra.Command, _ []string) {
	getCfg.Pretty = cli.IsPretty(cmd)
	getCfg.YAML = cli.IsYAML(cmd)
}

func getRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), getCfg.Pretty)
		os.Exit(1)
	}

	runner := backupimportcli.NewGetRunner(*getCfg, logger.GetLogger())
	if err := runner.Run(cmd.Context(), *getOpts, cfgPath); err != nil {
		output.PrintError(err, logger.GetLogger(), getCfg.Pretty)
		os.Exit(1)
	}
}

// GetGetCmd returns the get command.
func GetGetCmd() *cobra.Command {
	return getCmd
}
