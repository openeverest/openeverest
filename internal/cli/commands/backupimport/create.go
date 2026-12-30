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
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli"
	backupimportcli "github.com/openeverest/openeverest/v2/internal/cli/backupimport"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/waitcmd"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	createCmd = &cobra.Command{
		Use:   "create [flags]",
		Args:  cobra.NoArgs,
		Short: "Import the backups found in a backup storage",
		Long: `Create a BackupImport via the OpenEverest API.

The namespace, backup-class and backup-storage flags are required. The
BackupStorage has to be in the same namespace, and the BackupClass has to
support imports. When --name is omitted, the server generates a name from the
storage name plus a random suffix (metadata.generateName).

Use --wait to block until the import reaches a terminal state (Succeeded or
Failed); --timeout bounds how long --wait blocks for. Pending and Error are
not terminal: the import goes on once the missing object exists or a retry
works, and the reason is printed while waiting. Ctrl-C during --wait stops
the CLI but leaves the import running server-side.

An import runs once and cannot be changed. To look through the storage again,
create another one.`,
		Example: `  # Import the backups in a storage
  openeverest backup-import create --namespace everest \
    --backup-class percona-backup-mongodb --backup-storage my-s3

  # With an explicit name, and wait for completion
  openeverest backup-import create --namespace everest --name old-cluster \
    --backup-class percona-backup-mongodb --backup-storage my-s3 --wait

  # Bounded wait for CI, then print how many backups were created
  openeverest backup-import create --namespace everest \
    --backup-class percona-backup-mongodb --backup-storage my-s3 \
    --wait --timeout 10m -o json | jq '.status.createdCount'

  # Specific cluster and context
  openeverest backup-import create --namespace everest \
    --backup-class percona-backup-mongodb --backup-storage my-s3 --cluster staging --context staging-ctx`,
		PreRun: createPreRun,
		Run:    createRun,
	}
	createCfg  = &backupimportcli.Config{}
	createOpts = &backupimportcli.CreateOptions{}
)

func init() {
	createCmd.Flags().StringVarP(&createOpts.Namespace, cli.FlagBackupImportNamespace, "n", "", "Namespace the backup storage is in, and the backups are created in (required)")
	createCmd.Flags().StringVar(&createOpts.BackupClass, cli.FlagBackupImportBackupClass, "", "BackupClass that reads the backups in the storage (required)")
	createCmd.Flags().StringVar(&createOpts.BackupStorage, cli.FlagBackupImportBackupStorage, "", "BackupStorage to import the backups from (required)")
	createCmd.Flags().StringVar(&createOpts.Name, cli.FlagBackupImportName, "", "Backup import name (default: generated from the backup storage name)")
	createCmd.Flags().StringVar(&createOpts.Cluster, cli.FlagBackupImportCluster, "main", "Cluster name")
	createCmd.Flags().StringVar(&createOpts.Context, cli.FlagBackupImportContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")
	createCmd.Flags().BoolVar(&createOpts.Wait, cli.FlagBackupImportWait, false, "Block until the import reaches a terminal state; exit non-zero if it fails or times out")
	createCmd.Flags().DurationVar(&createOpts.Timeout, cli.FlagBackupImportTimeout, 30*time.Minute, "Maximum time to wait (only valid with --wait); must be positive")

	_ = createCmd.MarkFlagRequired(cli.FlagBackupImportNamespace)
	_ = createCmd.MarkFlagRequired(cli.FlagBackupImportBackupClass)
	_ = createCmd.MarkFlagRequired(cli.FlagBackupImportBackupStorage)
}

func createPreRun(cmd *cobra.Command, _ []string) {
	createCfg.Pretty = cli.IsPretty(cmd)
	createCfg.YAML = cli.IsYAML(cmd)
}

func createRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), createCfg.Pretty)
		os.Exit(waitcmd.ExitFailed)
	}

	if err := waitcmd.ValidateWaitFlags(createOpts.Wait, cmd.Flags().Changed(cli.FlagBackupImportTimeout), createOpts.Timeout); err != nil {
		output.PrintError(err, logger.GetLogger(), createCfg.Pretty)
		os.Exit(waitcmd.ExitFailed)
	}

	ctx := cmd.Context()
	var stop context.CancelFunc
	if createOpts.Wait {
		// Ctrl-C cancels only the wait; the import keeps running server-side.
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}

	runner := backupimportcli.NewCreateRunner(*createCfg, logger.GetLogger())
	runErr := runner.Run(ctx, *createOpts, cfgPath)
	if stop != nil {
		stop()
	}
	os.Exit(waitcmd.ExitCode(runErr, logger.GetLogger(), createCfg.Pretty,
		fmt.Sprintf("wait cancelled; the backup import is still running — check with 'openeverest backup-import list --namespace %s'", createOpts.Namespace),
		fmt.Sprintf("timed out after %s waiting for the backup import to complete", createOpts.Timeout),
	))
}

// GetCreateCmd returns the create command.
func GetCreateCmd() *cobra.Command {
	return createCmd
}
