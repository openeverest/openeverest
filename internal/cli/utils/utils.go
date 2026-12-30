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

// Package utils provides utility functions for the Everest CLI.
package utils

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

// DefaultOpenEverestNamespace is the namespace a fresh install of
// OpenEverest runs in. Installs migrated from v1 run in
// common.V1SystemNamespace.
const DefaultOpenEverestNamespace = "openeverest-system"

// OpenEverestNamespace returns the namespace OpenEverest runs in, for a
// command that reaches it through kubeconfig, then where it came from: the
// --openeverest-namespace flag, whose value is flag, else
// OPENEVEREST_NAMESPACE, else DefaultOpenEverestNamespace. A namespace saved
// with the login context may come between the variable and the default in a
// later release. The kube context's namespace is never used: it is the
// user's working namespace, not OpenEverest's.
func OpenEverestNamespace(flag string) (string, string) {
	if ns := strings.TrimSpace(flag); ns != "" {
		return ns, "--" + cli.FlagOpenEverestNamespace
	}
	if ns := strings.TrimSpace(os.Getenv(contract.NamespaceEnv)); ns != "" {
		return ns, contract.NamespaceEnv
	}
	return DefaultOpenEverestNamespace, "the default"
}

// CoreNotFoundError says that OpenEverest isn't installed in the namespace a
// command looked in, and how to point it at another.
type CoreNotFoundError struct {
	// Namespace is where the command looked.
	Namespace string
	// From is where Namespace came from, as OpenEverestNamespace returns it.
	From string
}

func (e *CoreNotFoundError) Error() string {
	return fmt.Sprintf("OpenEverest isn't installed in namespace %s (from %s): it has no Deployment %s. "+
		"Set --%s or %s to the namespace OpenEverest runs in; installs migrated from v1 run in %s",
		e.Namespace, e.From, common.ControllerDeploymentName,
		cli.FlagOpenEverestNamespace, contract.NamespaceEnv, common.V1SystemNamespace)
}

// NewKubeConnector creates a Kubernetes client for the namespace OpenEverest
// runs in, which OpenEverestNamespace works out from namespaceFlag, the value
// of --openeverest-namespace, and checks that OpenEverest 2 is there. It
// returns a *cli.V1Error when OpenEverest 1.x runs there instead, and a
// *CoreNotFoundError when neither does.
func NewKubeConnector(ctx context.Context, l *zap.SugaredLogger, kubeconfigPath, namespaceFlag string) (kubernetes.KubernetesConnector, error) {
	namespace, from := OpenEverestNamespace(namespaceFlag)
	k, err := kubernetes.New(kubeconfigPath, l, namespace)
	if err != nil {
		logUnreachable(l, err)
		return nil, err
	}
	if err := checkCore(ctx, l, k, from); err != nil {
		logUnreachable(l, err)
		return nil, err
	}
	return k, nil
}

// checkCore checks that OpenEverest runs in k's namespace, which came from
// from, by its controller's Deployment. When it doesn't, it returns a
// *cli.V1Error if OpenEverest 1.x runs there (v1OperatorIn), or else a
// *CoreNotFoundError. A user allowed to manage OpenEverest but not to read
// Deployments skips the check, and the command reports whatever it fails
// on.
func checkCore(ctx context.Context, l *zap.SugaredLogger, k kubernetes.KubernetesConnector, from string) error {
	_, err := k.GetDeployment(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: common.ControllerDeploymentName})
	switch {
	case err == nil:
		return nil
	case k8serrors.IsNotFound(err):
		if v1, ok := v1OperatorIn(ctx, l, k); ok {
			return &cli.V1Error{Namespace: k.Namespace(), Version: v1}
		}
		return &CoreNotFoundError{Namespace: k.Namespace(), From: from}
	case k8serrors.IsForbidden(err):
		l.Debugw("Cannot check that OpenEverest runs in the namespace", "namespace", k.Namespace(), "error", err)
		return nil
	default:
		return fmt.Errorf("check that OpenEverest runs in namespace %s: %w", k.Namespace(), err)
	}
}

// v1OperatorIn reports whether OpenEverest 1.x runs in k's namespace: its
// operator's Deployment is there, the signal internal/upgrade.CheckV1 and
// the core chart use. It returns the 1.x version, the tag of the
// operator's image, or "" when the tag isn't a version. A failed read
// counts as no 1.x: the caller then reports that OpenEverest 2 isn't
// there, which is true either way.
func v1OperatorIn(ctx context.Context, l *zap.SugaredLogger, k kubernetes.KubernetesConnector) (string, bool) {
	d, err := k.GetDeployment(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: upgrade.V1OperatorDeployment})
	if err != nil {
		if !k8serrors.IsNotFound(err) {
			l.Debugw("Cannot check whether OpenEverest 1.x runs in the namespace", "namespace", k.Namespace(), "error", err)
		}
		return "", false
	}
	for _, c := range d.Spec.Template.Spec.Containers {
		if i := strings.LastIndex(c.Image, ":"); i >= 0 && skew.IsV1(c.Image[i+1:]) {
			return c.Image[i+1:], true
		}
	}
	return "", true
}

func logUnreachable(l *zap.SugaredLogger, err error) {
	if _, ok := errors.AsType[*url.Error](err); ok {
		l.Error("Could not connect to Kubernetes. " +
			"Make sure Kubernetes is running and is accessible from this computer/server.")
	}
}
