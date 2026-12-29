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

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/cli/utils"
	"github.com/openeverest/openeverest/v2/internal/logger"
	"github.com/openeverest/openeverest/v2/internal/version"
)

var (
	versionCmd = &cobra.Command{
		Use:     "version [flags]",
		GroupID: groupAdmin,
		Args:    cobra.NoArgs,
		Long:    "Print OpenEverest components version info",
		Short:   "Print OpenEverest components version info",
		RunE:    versionRunE,
	}

	// Command flag values.
	clientOnlyFlag bool // Means only info about the client shall be printed
)

func init() {
	rootCmd.AddCommand(versionCmd)

	// local command flags
	versionCmd.Flags().BoolVar(&clientOnlyFlag, "client-only", false, "Print client version only")
	cli.AddOpenEverestNamespaceFlag(versionCmd.Flags())
}

// versionInfo is what version prints: the CLI's version, the servers it
// supports and, unless --client-only, the server's version.
type versionInfo struct {
	version.Info

	SupportedServers *skew.Range `json:"supportedServers,omitempty"`
}

// String returns the text form of the version information.
func (v versionInfo) String() string {
	out := []string{
		"ProjectName: " + v.ProjectName,
		"Version: " + v.Version,
		"FullCommit: " + v.FullCommit,
	}
	if v.SupportedServers != nil {
		out = append(out, "Supported servers: "+v.SupportedServers.String())
	}
	if v.ServerVersion != nil {
		out = append(out, "ServerVersion: "+*v.ServerVersion)
	}
	return strings.Join(out, "\n")
}

func versionRunE(cmd *cobra.Command, _ []string) error {
	v := versionInfo{Info: version.Info{
		ProjectName: version.ProjectName,
		Version:     version.Version,
		FullCommit:  version.FullCommit,
	}}
	supported, ok := skew.BuiltIn()
	if ok {
		v.SupportedServers = &supported
	}
	var notice string
	if !clientOnlyFlag {
		sv, n, err := serverVersion(cmd)
		if err != nil {
			return err
		}
		notice = n
		if sv != notInstalled && ok {
			notice = supported.Notice(version.Version, sv)
		}
		v.ServerVersion = &sv
	}

	var err error
	switch rootCmdFlags.Output {
	case cli.OutputJSON, cli.OutputYAML:
		err = cli.Encode(os.Stdout, v, rootCmdFlags.Output == cli.OutputYAML)
	default:
		_, _ = fmt.Fprintln(os.Stdout, v)
	}
	// On standard error, under the server line, so that -o json and -o yaml
	// output stays parseable.
	if notice != "" {
		fmt.Fprintln(os.Stderr, notice)
	}
	return err
}

// notInstalled is the server version the version command prints when
// OpenEverest isn't installed where it looked.
const notInstalled = "[NOT INSTALLED]"

// serverVersion returns the version of the API server in the namespace
// OpenEverest runs in, or notInstalled with a notice that says where it
// looked and how to look elsewhere.
func serverVersion(cmd *cobra.Command) (string, string, error) {
	cmdLogger := logger.GetLogger().With("component", "version")
	k, err := utils.NewKubeConnector(cmd.Context(), cmdLogger, rootCmdFlags.KubeconfigPath, cmd.Flag(cli.FlagOpenEverestNamespace).Value.String())
	if notFound, ok := errors.AsType[*utils.CoreNotFoundError](err); ok {
		return notInstalled, notFound.Error(), nil
	}
	if err != nil {
		return "", "", err
	}

	ev, err := version.EverestVersionFromDeployment(cmd.Context(), k, k.Namespace())
	if client.IgnoreNotFound(err) != nil {
		cmdLogger.Error(err)
		return "", "", err
	}
	if ev == nil {
		return notInstalled, "", nil
	}
	return fmt.Sprintf("v%s", ev.String()), "", nil
}
