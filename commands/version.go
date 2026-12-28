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

package commands

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/percona/everest/pkg/cli/utils"
	"github.com/percona/everest/pkg/logger"
	"github.com/percona/everest/pkg/output"
	"github.com/percona/everest/pkg/version"
)

var (
	versionCmd = &cobra.Command{
		Use:   "version [flags]",
		Args:  cobra.NoArgs,
		Long:  "Print Everest components version info",
		Short: "Print Everest components version info",
		RunE:  versionRunE,
	}

	// Command flag values.
	clientOnlyFlag bool // Means only info about the client shall be printed
)

func init() {
	rootCmd.AddCommand(versionCmd)

	// local command flags
	versionCmd.Flags().BoolVar(&clientOnlyFlag, "client-only", false, "Print client version only")
}

func versionRunE(cmd *cobra.Command, _ []string) error {
	v := version.Info{
		ProjectName: version.ProjectName,
		Version:     version.Version,
		FullCommit:  version.FullCommit,
	}
	cmdLogger := logger.GetLogger().With("component", "version")

	if !clientOnlyFlag {
		k, err := utils.NewKubeConnector(cmdLogger, rootCmdFlags.KubeconfigPath)
		if v2Err, ok := errors.AsType[*utils.OpenEverestV2Error](err); ok {
			// Print our own version, then point to the openeverest CLI.
			sv := "v" + strings.TrimPrefix(v2Err.Version, "v")
			v.ServerVersion = &sv
			printVersionInfo(v)
			output.PrintError(err, cmdLogger, rootCmdFlags.Pretty)
			os.Exit(1)
		}
		if err != nil {
			return err
		}

		ev, err := version.EverestVersionFromDeployment(cmd.Context(), k)
		if client.IgnoreNotFound(err) != nil {
			cmdLogger.Error(err)
			return err
		}
		sv := "[NOT INSTALLED]"
		if ev != nil {
			sv = fmt.Sprintf("v%s", ev.String())
		}
		v.ServerVersion = &sv
	}

	printVersionInfo(v)
	return nil
}

func printVersionInfo(v version.Info) {
	if rootCmdFlags.JSON {
		_, _ = fmt.Fprintln(os.Stdout, v.JSONString())
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, v)
}
