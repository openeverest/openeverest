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

// Package instance holds commands for the instance subcommand group.
package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/pkg/cli"
	"github.com/openeverest/openeverest/v2/pkg/cli/config"
	instancecli "github.com/openeverest/openeverest/v2/pkg/cli/instance"
	"github.com/openeverest/openeverest/v2/pkg/cli/waitcmd"
	"github.com/openeverest/openeverest/v2/pkg/logger"
	"github.com/openeverest/openeverest/v2/pkg/output"
)

var (
	createCmd = &cobra.Command{
		Use:   "create [flags]",
		Args:  cobra.NoArgs,
		Short: "Create a new instance",
		Long: `Provision a new instance through the Everest API.

The provider, name, and namespace flags are required. Version and topology are
resolved automatically from the provider's defaults if not specified. Use --set
to override any Instance spec field using dot-notation paths rooted at the spec
(e.g. --set components.engine.replicas=3 or --set backup.enabled=true).`,
		Example: `  # Minimal: server defaults for all components
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb

  # Bootstrap from a namespace-scoped InstancePreset (provider inferred; version/topology/components from preset)
  everestctl instance create --name my-mongo --namespace everest --preset mongodb-production

  # Bootstrap from a cluster-wide ClusterInstancePreset
  everestctl instance create --name my-mongo --namespace everest --clusterpreset mongodb-default

  # Preset as base, override a field on top
  everestctl instance create --name my-mongo --namespace everest --preset mongodb-production \
    --set components.engine.replicas=5

  # Override component fields via --set
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --set components.engine.replicas=3 \
    --set components.engine.storage.size=50Gi

  # Enable backup alongside component config
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --set components.engine.replicas=3 \
    --set backup.enabled=true

  # Complex config via values file (like helm -f values.yaml)
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    -f my-values.yaml

  # File as base, --set overrides specific fields on top
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    -f my-values.yaml --set components.engine.replicas=5

  # Explicit version and topology
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --version 8.0.12 --topology sharded

  # Print the instance that would be sent, or have the server validate it without creating it
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb --dry-run=client
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb --dry-run=server

  # Block until the instance is ready (Ctrl-C only stops waiting; the instance keeps provisioning)
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb --wait

  # Bounded wait for CI, then check that clients can connect
  everestctl instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --wait --timeout 15m -o json | jq -r '.status.conditions[] | select(.type == "Available") | .status'`,
		PreRun: createPreRun,
		Run:    createRun,
	}
	createCfg  = &instancecli.Config{}
	createOpts = &instancecli.CreateOptions{}
)

func init() {
	createCmd.Flags().StringVar(&createOpts.Name, cli.FlagInstanceName, "", "Instance name (required)")
	createCmd.Flags().StringVarP(&createOpts.Namespace, cli.FlagInstanceNamespace, "n", "", "Namespace to create the instance in (required)")
	createCmd.Flags().StringVar(&createOpts.Provider, cli.FlagInstanceProvider, "", "Provider name, e.g. percona-server-mongodb (required unless --preset or --clusterpreset is given)")
	createCmd.Flags().StringVar(&createOpts.Preset, cli.FlagInstancePreset, "", "InstancePreset to bootstrap from; --provider is inferred from the preset when omitted; cannot be used with --clusterpreset ")
	createCmd.Flags().StringVar(&createOpts.ClusterPreset, cli.FlagInstanceClusterPreset, "", "ClusterInstancePreset to bootstrap from; --provider is inferred from the preset when omitted; cannot be used with --preset")
	createCmd.MarkFlagsMutuallyExclusive(cli.FlagInstancePreset, cli.FlagInstanceClusterPreset)
	createCmd.Flags().StringVar(&createOpts.Cluster, cli.FlagInstanceCluster, "", "Cluster name (auto-detected when only one cluster is registered)")
	createCmd.Flags().StringVar(&createOpts.Version, cli.FlagInstanceVersion, "", "Provider version bundle to use (default: taken from the preset if --preset or --clusterpreset is given, otherwise provider's default)")
	createCmd.Flags().StringVar(&createOpts.Topology, cli.FlagInstanceTopology, "", "Topology name; cannot be used with --preset or --clusterpreset (default: provider's first topology)")
	createCmd.Flags().StringVar(&createOpts.Context, cli.FlagInstanceContext, "", "Context to use (default: current context)")
	createCmd.Flags().StringVarP(&createOpts.ValuesFile, cli.FlagInstanceFile, "f", "", "Path to a YAML file with component overrides (--set takes precedence)")
	createCmd.Flags().StringArrayVar(&createOpts.Set, cli.FlagInstanceSet, nil, "Set a spec field: --set components.engine.replicas=3 or --set backup.enabled=true (repeatable)")
	createCmd.Flags().BoolVar(&createOpts.Wait, cli.FlagInstanceWait, false, "Block until the instance is ready; exit non-zero if it will not become ready without intervention, is deleted, or the wait times out")
	createCmd.Flags().DurationVar(&createOpts.Timeout, cli.FlagInstanceTimeout, 10*time.Minute, "Maximum time to wait (only valid with --wait); must be positive")
	createCmd.Flags().StringVar(&createOpts.DryRun, cli.FlagInstanceDryRun, cli.DryRunNone,
		`"client" prints the instance without sending it; "server" has the server validate it, without creating it`,
	)

	_ = createCmd.MarkFlagRequired(cli.FlagInstanceName)
	_ = createCmd.MarkFlagRequired(cli.FlagInstanceNamespace)
}

func createPreRun(cmd *cobra.Command, _ []string) { //nolint:revive
	createCfg.Pretty = cli.IsPretty(cmd)
	createCfg.YAML = cli.IsYAML(cmd)
}

func createRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.DefaultPath()
	if err != nil {
		output.PrintError(err, logger.GetLogger(), createCfg.Pretty)
		os.Exit(waitcmd.ExitFailed)
	}

	if err := waitcmd.ValidateWaitFlags(createOpts.Wait, cmd.Flags().Changed(cli.FlagInstanceTimeout), createOpts.Timeout); err != nil {
		output.PrintError(err, logger.GetLogger(), createCfg.Pretty)
		os.Exit(waitcmd.ExitFailed)
	}

	ctx := cmd.Context()
	stop := func() {}
	if createOpts.Wait {
		// Ctrl-C cancels only the wait; the instance keeps provisioning.
		var cancel context.CancelFunc
		ctx, cancel = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		stop = cancel
	}

	ic := instancecli.NewInstanceCreator(*createCfg, logger.GetLogger())
	runErr := ic.Run(ctx, *createOpts, cfgPath)
	// Release the signal handler before os.Exit (which skips defers).
	stop()
	timeoutMsg := fmt.Sprintf("timed out after %s waiting for instance %q to become ready", createOpts.Timeout, createOpts.Name)
	if timedOut, ok := errors.AsType[*instancecli.TimeoutError](runErr); ok {
		// It says what the instance's status read when the wait ended.
		timeoutMsg = timedOut.Error()
	}
	os.Exit(waitcmd.ExitCode(runErr, logger.GetLogger(), createCfg.Pretty,
		fmt.Sprintf("wait cancelled; instance %q is still provisioning — check with 'everestctl instance status'", createOpts.Name),
		timeoutMsg,
	))
}

// GetCreateCmd returns the create command.
func GetCreateCmd() *cobra.Command {
	return createCmd
}
