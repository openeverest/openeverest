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
	"fmt"

	"github.com/spf13/cobra"
)

const (
	docsInstallURL   = "https://openeverest.io/docs/current/install/install_everest_helm_charts/"
	docsUpgradeURL   = "https://openeverest.io/docs/current/upgrade/upgrade_with_helm/"
	docsUninstallURL = "https://openeverest.io/docs/current/uninstall/uninstall_everest_helm/"
)

// removedCommands are the commands of the v1 CLI that OpenEverest 2 has
// no use for: Helm, Argo CD and Flux own the install lifecycle, and any namespace
// holds databases without being added first. They stay as hidden commands
// so that a user who types one learns what to do instead.
var removedCommands = []struct{ name, hint string }{
	{"install", "Install OpenEverest with Helm, Argo CD or Flux: " + docsInstallURL},
	{"upgrade", "Upgrade OpenEverest with Helm, Argo CD or Flux: " + docsUpgradeURL},
	{"uninstall", "Uninstall OpenEverest with Helm, Argo CD or Flux: " + docsUninstallURL},
	{"namespaces", "OpenEverest manages databases in any namespace without it being added first; " +
		"create one with `kubectl create namespace <name>`. See " + docsInstallURL},
	{"status", "Check OpenEverest with `helm status <release> -n <namespace>` and " +
		"`kubectl get pods -n <namespace>`. See " + docsInstallURL},
}

func init() {
	for _, c := range removedCommands {
		rootCmd.AddCommand(newRemovedCmd(c.name, c.hint))
	}
}

// newRemovedCmd returns a hidden command that accepts any arguments and
// flags and fails, pointing to hint.
func newRemovedCmd(name, hint string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Short:              "Removed: " + hint,
		Hidden:             true,
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		// main prints the error and exits 1; cobra need not print it, or
		// the usage, too.
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(_ *cobra.Command, _ []string) error {
			return fmt.Errorf("the %s command was removed. %s", name, hint)
		},
	}
}
