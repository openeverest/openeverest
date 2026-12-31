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

package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// NotInstalled is the version ServerVersion returns when OpenEverest isn't
// installed where it looked.
const NotInstalled = "[NOT INSTALLED]"

// versionLabel is the recommended label that holds an object's version,
// which the core chart sets to its appVersion.
const versionLabel = "app.kubernetes.io/version"

// ServerVersion returns the version of the OpenEverest that runs in k's
// namespace: the app.kubernetes.io/version label of its controller's
// Deployment, which the chart sets to its appVersion, or else the tag of
// the API server's image. It returns NotInstalled when neither Deployment
// is there.
func ServerVersion(ctx context.Context, k kubernetes.KubernetesConnector) (string, error) {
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
		return NotInstalled, nil
	}
	return "v" + ev.String(), nil
}

// Access is what a command does with what it reaches through kubeconfig.
type Access int

const (
	// ReadOnly commands only read.
	ReadOnly Access = iota
	// Writes commands write what the server reads: accounts, keys and
	// settings, in formats a server of another version may read
	// differently.
	Writes
)

// SkewError says that a command that writes through kubeconfig stopped
// because this CLI doesn't support the server, or can't tell whether it
// does.
type SkewError struct {
	// Namespace is the namespace the server runs in.
	Namespace string
	// Reason says why.
	Reason string
}

func (e *SkewError) Error() string {
	return fmt.Sprintf("This command writes what OpenEverest in namespace %s reads, so it runs only against a server this CLI supports: %s",
		e.Namespace, e.Reason)
}

// CheckServer checks the version of the OpenEverest in k's namespace
// before a command reaches it through kubeconfig. A ReadOnly command only
// gets the notice of a server outside the supported range, on w, standard
// error, and goes on. A command that Writes returns a *SkewError for a
// server outside the range or whose version it can't tell, unless this CLI
// is a development build, which supports no range. An OpenEverest 1.x
// server never gets here: NewKubeConnector refuses it.
func CheckServer(ctx context.Context, l *zap.SugaredLogger, k kubernetes.KubernetesConnector, access Access, w io.Writer) error {
	server, err := ServerVersion(ctx, k)
	if access == ReadOnly {
		if err != nil {
			l.Debugw("Skipping the server version check", "error", err)
			return nil
		}
		if notice := skew.BuiltInNotice(server); notice != "" {
			fmt.Fprintln(w, notice)
		}
		return nil
	}

	if skew.DevelopmentBuild() {
		l.Debugw("Skipping the server version check: a development build", "server", server, "error", err)
		return nil
	}
	r, ok := skew.BuiltIn()
	if !ok {
		return nil
	}
	switch {
	case k8serrors.IsForbidden(err):
		return &SkewError{Namespace: k.Namespace(), Reason: forbiddenReason(k.Namespace(), err)}
	case err != nil:
		return &SkewError{Namespace: k.Namespace(), Reason: fmt.Sprintf("its version can't be read: %v. %s", err, installAdvice)}
	case server == NotInstalled || !skew.Known(server):
		return &SkewError{Namespace: k.Namespace(), Reason: fmt.Sprintf("its version, %s, can't be compared with the servers this CLI supports, %s. %s", server, r, installAdvice)}
	}
	if notice := r.Notice(version.Version, server); notice != "" {
		return &SkewError{Namespace: k.Namespace(), Reason: notice}
	}
	return nil
}

// forbiddenReason is the Reason of a SkewError when kubeconfig's user may
// not read the Deployment that tells the server's version, as err says: it
// names the permission and how to get it. ServerVersion reads the API
// server's Deployment when it may not read the controller's, so that is the
// one err is about unless it names another.
func forbiddenReason(namespace string, err error) string {
	name := common.PerconaEverestDeploymentName
	if status, ok := errors.AsType[*k8serrors.StatusError](err); ok {
		if d := status.Status().Details; d != nil && d.Name != "" {
			name = d.Name
		}
	}
	return fmt.Sprintf("it can't read Deployment %s/%s: forbidden. The CLI needs get on deployments in namespace %s "+
		"to check the server's version before writing: grant it to your kubeconfig's user with a Role and RoleBinding "+
		"in %s ('kubectl auth can-i get deployments -n %s' checks it), or run the command with a kubeconfig that has it.",
		namespace, name, namespace, namespace, namespace)
}

// installAdvice ends a SkewError whose server version is unknown.
const installAdvice = "Install the openeverest of the server's version: " + skew.InstallURL
