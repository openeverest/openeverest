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

package instance

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	instancecli "github.com/openeverest/openeverest/v2/internal/cli/instance"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	updateCmd = &cobra.Command{
		Use:   "update [flags]",
		Args:  cobra.NoArgs,
		Short: "Update an instance",
		Long: `Patch an existing instance's spec through the OpenEverest API.

The name and namespace flags are required. Changes are expressed with --set
dot-notation paths and/or a -f values file, using the same merge rules as
'instance create' (--set wins over -f). At least one of --set/-f is required.

The overrides are sent as a single JSON Merge Patch (RFC 7386), which the
server applies:

  - Every field not named by --set/-f keeps its current value, so -f is a
    merge, not a desired-state replacement: it never prunes.
  - Lists are replaced wholesale, never merged element by element. A partial
    backup.storages list in a -f file drops the entries it omits.
  - --set path=null removes the field. Also works in -f files. The server
    rejects removing a required field, such as storage.size, and removing
    replicas, storage or a component's type once they are set.
    storage.storageClass and storage.type can't be changed once set.
    Removing the resources of an engine or a proxy leaves it with no requests
    or limits, the same as {}.
    Removing schedulingPolicy brings back the provider's default placement;
    {} means none. To return a field to a default, set the value.`,
		Example: `  # Scale the engine
  openeverest instance update --name my-mongo --namespace everest \
    --set components.engine.replicas=5

  # Preview a change before applying it
  openeverest instance update --name my-mongo --namespace everest \
    --set components.engine.storage.size=100Gi --dry-run=client

  # Have the server validate a change, admission checks included, without applying it
  openeverest instance update --name my-mongo --namespace everest \
    --set components.engine.storage.size=100Gi --dry-run=server

  # Grow storage and enable backups in one go
  openeverest instance update --name my-mongo --namespace everest \
    --set components.engine.storage.size=100Gi \
    --set backup.enabled=true

  # Remove an optional component, such as the hidden members of a replica set
  openeverest instance update --name my-mongo --namespace everest \
    --set components.hidden=null

  # Bulk changes from a values file (merged, absent fields stay untouched)
  openeverest instance update --name my-mongo --namespace everest -f new-values.yaml`,
		PreRun: updatePreRun,
		Run:    updateRun,
	}
	updateCfg  = &instancecli.Config{}
	updateOpts = &instancecli.UpdateOptions{}
)

func init() {
	updateCmd.Flags().StringVar(&updateOpts.Name, cli.FlagInstanceName, "", "Instance name (required)")
	updateCmd.Flags().StringVarP(&updateOpts.Namespace, cli.FlagInstanceNamespace, "n", "", "Namespace the instance is in (required)")
	updateCmd.Flags().StringVar(&updateOpts.Cluster, cli.FlagInstanceCluster, "main", "Cluster name")
	updateCmd.Flags().StringVar(&updateOpts.Context, cli.FlagInstanceContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")
	updateCmd.Flags().StringVarP(&updateOpts.ValuesFile, cli.FlagInstanceFile, "f", "", "Path to a YAML file with spec overrides (--set takes precedence)")
	updateCmd.Flags().StringArrayVar(&updateOpts.Set, cli.FlagInstanceSet, nil, "Set a spec field: --set components.engine.replicas=3 or --set backup.enabled=true (repeatable)")
	updateCmd.Flags().StringVar(&updateOpts.DryRun, cli.FlagInstanceDryRun, cli.DryRunNone,
		`"client" prints the fields the patch would change without sending it; "server" also has the server validate it, without persisting it`,
	)

	_ = updateCmd.MarkFlagRequired(cli.FlagInstanceName)
	_ = updateCmd.MarkFlagRequired(cli.FlagInstanceNamespace)
}

func updatePreRun(cmd *cobra.Command, _ []string) {
	updateCfg.Pretty = cli.IsPretty(cmd)
	updateCfg.YAML = cli.IsYAML(cmd)
}

func updateRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), updateCfg.Pretty)
		os.Exit(1)
	}

	iu := instancecli.NewUpdater(*updateCfg, logger.GetLogger())
	if err := iu.Run(cmd.Context(), *updateOpts, cfgPath); err != nil {
		output.PrintError(err, logger.GetLogger(), updateCfg.Pretty)
		os.Exit(1)
	}
}

// GetUpdateCmd returns the update command.
func GetUpdateCmd() *cobra.Command {
	return updateCmd
}
