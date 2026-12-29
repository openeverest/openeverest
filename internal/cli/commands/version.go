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
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apiclient "github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	authcli "github.com/openeverest/openeverest/v2/internal/cli/auth"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/cli/utils"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/logger"
	"github.com/openeverest/openeverest/v2/internal/version"
)

var (
	versionCmd = &cobra.Command{
		Use:     "version [flags]",
		GroupID: groupAdmin,
		Args:    cobra.NoArgs,
		Long: `Print the version of this CLI, the servers it supports, and the version of the server.

With an API session (a current context that 'openeverest auth login' saved,
OPENEVEREST_CONTEXT, or a token in OPENEVEREST_TOKEN or
OPENEVEREST_TOKEN_FILE), the server is that session's, asked over the API.
Without one, it is the OpenEverest that runs in the namespace
--openeverest-namespace names, read through kubeconfig.`,
		Short: "Print OpenEverest components version info",
		RunE:  versionRunE,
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
// supports and, unless --client-only, the server's version, and its URL
// when it was asked over the API.
type versionInfo struct {
	version.Info

	SupportedServers *skew.Range `json:"supportedServers,omitempty"`
	ServerURL        string      `json:"server,omitempty"`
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
	if v.ServerURL != "" {
		out = append(out, "Server: "+v.ServerURL)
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
		report, err := serverVersion(cmd)
		if err != nil {
			return err
		}
		v.ServerVersion = &report.version
		v.ServerURL = report.url
		notice = report.notice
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

// serverReport is what the version command says about the server.
type serverReport struct {
	// version is the server's version, or notInstalled.
	version string
	// url is the server's URL when it was asked over the API.
	url string
	// notice is printed on standard error: why the server isn't
	// supported, or where the command looked for it.
	notice string
}

// serverVersion reports on the server of the API session when there is
// one, and else on the OpenEverest that runs in the namespace
// --openeverest-namespace names, through kubeconfig. A config file it
// can't find or read counts as no session: version is what one runs to
// see what is wrong, and the commands that need the session report it.
func serverVersion(cmd *cobra.Command) (serverReport, error) {
	cmdLogger := logger.GetLogger().With("component", "version")
	cfgPath, err := config.Path()
	hasSession := false
	if err == nil {
		hasSession, err = cli.HasSession(cfgPath)
	}
	if err != nil {
		cmdLogger.Debugf("Looking for an API session: %v", err)
	}
	if hasSession {
		c, server, err := authcli.NewSessionClient(authcli.Config{Pretty: rootCmdFlags.Pretty}, cmdLogger, cfgPath, "")
		if err != nil {
			return serverReport{}, err
		}
		return serverVersionOverAPI(cmd.Context(), c, server)
	}

	k, err := utils.NewKubeConnector(cmd.Context(), cmdLogger, rootCmdFlags.KubeconfigPath, cmd.Flag(cli.FlagOpenEverestNamespace).Value.String())
	if notFound, ok := errors.AsType[*utils.CoreNotFoundError](err); ok {
		return serverReport{version: notInstalled, notice: notFound.Error()}, nil
	}
	if v1, ok := errors.AsType[*cli.V1Error](err); ok {
		sv := v1.Version
		if sv == "" {
			sv = "1.x"
		}
		return serverReport{version: sv, notice: v1.Error()}, nil
	}
	if err != nil {
		return serverReport{}, err
	}
	sv, err := serverVersionInCluster(cmd.Context(), k)
	if err != nil {
		cmdLogger.Error(err)
		return serverReport{}, err
	}
	return serverReport{version: sv, notice: skew.BuiltInNotice(sv)}, nil
}

// serverVersionOverAPI asks the server at the URL server, through c, for
// its version.
func serverVersionOverAPI(ctx context.Context, c apiclient.ClientWithResponsesInterface, server string) (serverReport, error) {
	sv, err := cli.ServerVersion(ctx, c)
	if err != nil {
		return serverReport{}, fmt.Errorf("the server at %s: %w", server, err)
	}
	r := serverReport{version: sv, url: server, notice: skew.BuiltInNotice(sv)}
	if skew.IsV1(sv) {
		r.notice = (&cli.V1Error{Server: server, Version: sv}).Error()
	}
	return r, nil
}

// serverVersionInCluster returns the version of the OpenEverest that runs
// in k's namespace: the app.kubernetes.io/version label of its controller's
// Deployment, which the chart sets to its appVersion, or else the tag of
// the API server's image. It returns notInstalled when neither Deployment
// is there.
func serverVersionInCluster(ctx context.Context, k kubernetes.KubernetesConnector) (string, error) {
	controller, err := k.GetDeployment(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: common.ControllerDeploymentName})
	if client.IgnoreNotFound(err) != nil && !k8serrors.IsForbidden(err) {
		return "", err
	}
	if err == nil {
		if v := controller.GetLabels()[versionLabel]; v != "" {
			return "v" + strings.TrimPrefix(v, "v"), nil
		}
	}
	ev, err := version.EverestVersionFromDeployment(ctx, k, k.Namespace())
	if client.IgnoreNotFound(err) != nil {
		return "", err
	}
	if ev == nil {
		return notInstalled, nil
	}
	return "v" + ev.String(), nil
}

// versionLabel is the recommended label that holds an object's version,
// which the core chart sets to its appVersion.
const versionLabel = "app.kubernetes.io/version"
