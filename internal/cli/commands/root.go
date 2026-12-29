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

// Package commands implements main logic for cli commands.
package commands

import (
	"strings"

	"github.com/go-logr/zapr"
	"github.com/kelseyhightower/envconfig"
	"github.com/spf13/cobra"
	ctrlruntimelog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/logger"
)

type (
	globalFlags struct {
		Verbose bool // Enable Verbose mode
		// Output is set by -o/--output to json or yaml; empty means pretty (unless --verbose).
		Output cli.OutputFormat `ignored:"true"`
		// If set, we will print the Pretty output.
		Pretty bool
		// Path to a kubeconfig
		KubeconfigPath string `default:"~/.kube/config" envconfig:"KUBECONFIG"`
	}
)

// The groups the root command's help lists its commands in.
const (
	// groupAPI holds the commands that call the API server. They are a
	// preview: see markPreview.
	groupAPI = "api"
	// groupAdmin holds the commands that reach the cluster through kubeconfig.
	groupAdmin = "admin"
)

const rootLong = `openeverest manages OpenEverest 2 from the command line.

Its commands reach OpenEverest in one of two ways:

  API commands (preview) call the OpenEverest API server. They use the
  session that 'openeverest auth login' stores, or a token from
  OPENEVEREST_TOKEN or OPENEVEREST_TOKEN_FILE, and OpenEverest's RBAC
  decides what they may do. Their flags and output may still change in a
  minor release.

  Administration commands talk to the Kubernetes cluster OpenEverest runs
  in through your kubeconfig (--kubeconfig, or KUBECONFIG), with the
  permissions of its current context. They work without an API session,
  and find OpenEverest in the namespace --openeverest-namespace or
  OPENEVEREST_NAMESPACE names, else openeverest-system. Installs migrated
  from v1 run in everest-system.

Install, upgrade and uninstall OpenEverest with Helm, Argo CD or Flux.`

// previewNote ends the Long of every API command.
const previewNote = "This command is a preview: its flags and output may change in a minor release."

var (
	rootCmd = &cobra.Command{
		Use:              "openeverest <command> [flags]",
		Long:             rootLong,
		Short:            "CLI for managing OpenEverest",
		PersistentPreRun: rootPersistentPreRun,
	}
	// Contains global variables applied to all commands and subcommands.
	rootCmdFlags = &globalFlags{}
)

func init() {
	rootCmd.AddGroup(
		&cobra.Group{ID: groupAPI, Title: "API commands (preview):"},
		&cobra.Group{ID: groupAdmin, Title: "Administration through kubeconfig:"},
	)

	rootCmd.PersistentFlags().BoolVarP(&rootCmdFlags.Verbose, cli.FlagVerbose, "v", false, "Enable Verbose mode")
	rootCmd.PersistentFlags().VarP(&rootCmdFlags.Output, cli.FlagOutput, "o", `Output format. One of: json|yaml`)
	_ = rootCmd.RegisterFlagCompletionFunc(cli.FlagOutput, cobra.FixedCompletions([]string{"json", "yaml"}, cobra.ShellCompDirectiveNoFileComp))

	// Read KUBECONFIG ENV var first.
	_ = envconfig.Process("", rootCmdFlags)
	// if kubeconfig is passed explicitly via CLI - use it instead of ENV var.
	rootCmd.PersistentFlags().StringVarP(&rootCmdFlags.KubeconfigPath, cli.FlagKubeconfig, "k", rootCmdFlags.KubeconfigPath, "Path to a kubeconfig. If not set, will use KUBECONFIG env var")
}

func rootPersistentPreRun(_ *cobra.Command, _ []string) {
	logger.InitLoggerInRootCmd(rootCmdFlags.Verbose, rootCmdFlags.Output == cli.OutputJSON, "openeverest")

	// This is required because controller-runtime requires a logger
	// to be set within 30 seconds of the program initialization.
	ctrlruntimelog.SetLogger(zapr.NewLogger(logger.GetLogger().Desugar()))

	rootCmdFlags.Pretty = !rootCmdFlags.Verbose && rootCmdFlags.Output == ""
	logger.GetLogger().Debug("Debug logging enabled")
}

// Execute executes the root command.
func Execute() error {
	return rootCmd.Execute()
}

// markPreview marks cmd, a top-level API command, as a preview: its Short
// ends in "(preview)", and the Long of cmd and of every command under it
// ends in previewNote. Call it once the subcommands are added.
func markPreview(cmd *cobra.Command) {
	cmd.Short += " (preview)"
	var mark func(*cobra.Command)
	mark = func(c *cobra.Command) {
		long := c.Long
		if long == "" {
			long = c.Short
		}
		c.Long = strings.TrimRight(long, "\n") + "\n\n" + previewNote
		for _, sub := range c.Commands() {
			mark(sub)
		}
	}
	mark(cmd)
}
