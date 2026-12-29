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

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	instancecli "github.com/openeverest/openeverest/v2/internal/cli/instance"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/waitcmd"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

var (
	createCmd = &cobra.Command{
		Use:   "create [flags]",
		Args:  cobra.NoArgs,
		Short: "Create a new instance",
		Long: `Provision a new instance through the OpenEverest API.

The provider, name, and namespace flags are required. Version and topology are
resolved automatically from the provider's defaults if not specified. Use --set
to override any Instance spec field using dot-notation paths rooted at the spec
(e.g. --set components.engine.replicas=3 or --set backup.enabled=true).

The server defaults no capacity: storage size, CPU and memory depend on your
data and load. With no --preset, no --clusterpreset and no sizing, create
bootstraps from the provider's default preset for the topology (the
ClusterInstancePreset that the Provider names in
spec.topologies.<topology>.defaultPreset), writes its values into the instance
and prints which preset it used. If the provider names none, or names a preset
that does not exist, it fails; then pick a preset or give --storage-size. It
also fails if the named preset is for another provider or topology.

--storage-size, --cpu and --memory size the engine component and win over the
preset, -f and --set. --cpu and --memory set the request and the limit alike.
Sizing given through them, -f or --set (any storage.size or resources) skips
the default preset: the instance gets exactly what you gave.`,
		Example: `  # Minimal: sizing from the provider's default preset for the topology
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb

  # Size the engine yourself (no default preset applied)
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --storage-size 50Gi --cpu 2 --memory 4Gi

  # Bootstrap from a namespace-scoped InstancePreset (provider inferred; version/topology/components from preset)
  openeverest instance create --name my-mongo --namespace everest --preset mongodb-production

  # Bootstrap from a cluster-wide ClusterInstancePreset
  openeverest instance create --name my-mongo --namespace everest --clusterpreset mongodb-default

  # Preset as base, override a field on top
  openeverest instance create --name my-mongo --namespace everest --preset mongodb-production \
    --set components.engine.replicas=5

  # Preset as base, with more storage
  openeverest instance create --name my-mongo --namespace everest --clusterpreset mongodb-default \
    --storage-size 100Gi

  # Override component fields via --set
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --set components.engine.replicas=3 \
    --set components.engine.storage.size=50Gi

  # Enable backup alongside component config
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --set components.engine.replicas=3 \
    --set backup.enabled=true

  # Complex config via values file (like helm -f values.yaml)
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    -f my-values.yaml

  # File as base, --set overrides specific fields on top
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    -f my-values.yaml --set components.engine.replicas=5

  # Explicit version and topology
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --version 8.0.12 --topology sharded

  # Print the instance that would be sent, or have the server validate it without creating it
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb --dry-run=client
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb --dry-run=server

  # Write a complete manifest for Git: the Instance as the server would store it, without status
  # and the metadata fields the server fills in
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
    --dry-run=server -o yaml > my-mongo.yaml

  # Block until the instance is ready (Ctrl-C only stops waiting; the instance keeps provisioning)
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb --wait

  # Bounded wait for CI, then check that clients can connect
  openeverest instance create --name my-mongo --namespace everest --provider percona-server-mongodb \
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
	createCmd.Flags().StringVar(&createOpts.Cluster, cli.FlagInstanceCluster, "main", "Cluster name")
	createCmd.Flags().StringVar(&createOpts.Version, cli.FlagInstanceVersion, "", "Provider version bundle to use (default: the preset's version; a preset that sets none leaves it to the server, which applies the provider's default; with no preset, the provider's default)")
	createCmd.Flags().StringVar(&createOpts.Topology, cli.FlagInstanceTopology, "", "Topology name; cannot be used with --preset or --clusterpreset (default: the provider's defaultTopology, else its first topology)")
	createCmd.Flags().StringVar(&createOpts.Context, cli.FlagInstanceContext, "", "Context to use (default: $OPENEVEREST_CONTEXT, or the current context)")
	createCmd.Flags().StringVarP(&createOpts.ValuesFile, cli.FlagInstanceFile, "f", "", "Path to a YAML file with component overrides (--set takes precedence)")
	createCmd.Flags().StringArrayVar(&createOpts.Set, cli.FlagInstanceSet, nil, "Set a spec field: --set components.engine.replicas=3 or --set backup.enabled=true (repeatable)")
	createCmd.Flags().BoolVar(&createOpts.Wait, cli.FlagInstanceWait, false, "Block until the instance is ready; exit non-zero if it will not become ready without intervention, is deleted, or the wait times out")
	createCmd.Flags().DurationVar(&createOpts.Timeout, cli.FlagInstanceTimeout, 10*time.Minute, "Maximum time to wait (only valid with --wait); must be positive")
	createCmd.Flags().StringVar(&createOpts.DryRun, cli.FlagInstanceDryRun, cli.DryRunNone,
		`"client" prints the instance without sending it; "server" has the server validate it, without creating it, and with -o yaml or -o json prints it as a manifest for Git`,
	)

	createCmd.Flags().StringVar(&createOpts.StorageSize, cli.FlagInstanceStorageSize, "", "Engine storage size, e.g. 10Gi (default: taken from the preset)")
	createCmd.Flags().StringVar(&createOpts.CPU, cli.FlagInstanceCPU, "", "Engine CPU request and limit, e.g. 1 or 500m (default: taken from the preset)")
	createCmd.Flags().StringVar(&createOpts.Memory, cli.FlagInstanceMemory, "", "Engine memory request and limit, e.g. 2Gi (default: taken from the preset)")

	_ = createCmd.MarkFlagRequired(cli.FlagInstanceName)
	_ = createCmd.MarkFlagRequired(cli.FlagInstanceNamespace)
}

func createPreRun(cmd *cobra.Command, _ []string) { //nolint:revive
	createCfg.Pretty = cli.IsPretty(cmd)
	createCfg.YAML = cli.IsYAML(cmd)
}

func createRun(cmd *cobra.Command, _ []string) {
	cfgPath, err := config.Path()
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
		fmt.Sprintf("wait cancelled; instance %q is still provisioning — check with 'openeverest instance status'", createOpts.Name),
		timeoutMsg,
	))
}

// GetCreateCmd returns the create command.
func GetCreateCmd() *cobra.Command {
	return createCmd
}
