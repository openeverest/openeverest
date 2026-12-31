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

package commands

import (
	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli/commands/backupimport"
	"github.com/openeverest/openeverest/v2/internal/cli/commands/common"
)

var backupImportCmd = &cobra.Command{
	Use:     "backup-import <command> [flags]",
	Aliases: []string{"backupimport"},
	GroupID: groupAPI,
	Args:    common.NoSubcommandArgs,
	Short:   "Import existing backups from a backup storage",
	Long: `Import existing backups from a backup storage.

A BackupImport looks through a BackupStorage once and creates a Backup for
every restorable backup it finds there, so that it can be restored, for
example into a new cluster. Data that a Backup or an Instance in the
namespace already tracks is skipped.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(backupImportCmd)
	backupImportCmd.AddCommand(backupimport.GetListCmd())
	backupImportCmd.AddCommand(backupimport.GetGetCmd())
	backupImportCmd.AddCommand(backupimport.GetCreateCmd())
	backupImportCmd.AddCommand(backupimport.GetDeleteCmd())
	markPreview(backupImportCmd)
}
