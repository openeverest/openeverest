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
	"strings"
	"sync"

	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/percona/everest/pkg/kubernetes"
	"github.com/percona/everest/pkg/version"
)

const (
	// openEverestV2VersionLabel is the label OpenEverest 2 sets on its core
	// CRDs, with the installed release as its value.
	openEverestV2VersionLabel = "openeverest.io/version"
	// openEverestV2GroupSuffix is the suffix of the API groups of the
	// OpenEverest 2 CRDs (core.openeverest.io, backup.openeverest.io, ...).
	openEverestV2GroupSuffix = ".openeverest.io"
	// openEverestCLIDocsURL is the page that explains how to install the
	// openeverest CLI, which manages OpenEverest 2.
	openEverestCLIDocsURL = "https://openeverest.io/docs/current/install/install_cli/"
)

// OpenEverestV2Error is returned when everestctl connects to a cluster that
// runs OpenEverest 2, which everestctl does not manage.
type OpenEverestV2Error struct {
	// Version is the OpenEverest version running in the cluster.
	Version string
}

func (e *OpenEverestV2Error) Error() string {
	return fmt.Sprintf(
		"this cluster runs OpenEverest %s, which everestctl does not manage.\n"+
			"Use the openeverest CLI instead. Install it with 'brew install openeverest/tap/openeverest', "+
			"or download it from https://github.com/openeverest/openeverest/releases.\n"+
			"See %s",
		e.Version, openEverestCLIDocsURL,
	)
}

//nolint:gochecknoglobals
var openEverestV2Check struct {
	once sync.Once
	err  error
}

// CheckNotOpenEverestV2 returns an *OpenEverestV2Error if the cluster runs
// OpenEverest 2. The cluster is checked only once per process: every later
// call returns the first result.
// If the check itself fails, for example because the cluster can't be reached,
// it is logged and nil is returned, so the command reports the problem itself.
func CheckNotOpenEverestV2(ctx context.Context, l *zap.SugaredLogger, k kubernetes.KubernetesConnector) error {
	openEverestV2Check.once.Do(func() {
		v, err := DetectOpenEverestV2(ctx, k)
		if err != nil {
			l.Debugf("Could not check whether the cluster runs OpenEverest 2: %s", err)
			return
		}
		if v != "" {
			openEverestV2Check.err = &OpenEverestV2Error{Version: v}
		}
	})
	return openEverestV2Check.err
}

// DetectOpenEverestV2 returns the OpenEverest version running in the cluster
// if it is 2.0.0 or later, and an empty string otherwise.
// The cluster runs OpenEverest 2 when the image tag of the Everest server
// Deployment is 2.x, or when a CRD of an *.openeverest.io group carries the
// openeverest.io/version label.
// Lookups the user isn't allowed to make count as "not found": they tell
// nothing about the cluster, and must not get in the way of v1 users with
// limited rights.
func DetectOpenEverestV2(ctx context.Context, k kubernetes.KubernetesConnector) (string, error) {
	ev, depErr := version.EverestVersionFromDeployment(ctx, k)
	switch {
	case depErr == nil:
		if ev.Segments()[0] >= 2 { //nolint:mnd
			return ev.String(), nil
		}
	case k8serrors.IsNotFound(depErr), k8serrors.IsForbidden(depErr):
		depErr = nil
	}

	// Look at the CRDs even if the Deployment couldn't be read: a fresh
	// OpenEverest 2 install has no Deployment in everest-system.
	crds, err := k.ListCRDs(ctx, ctrlclient.HasLabels{openEverestV2VersionLabel})
	switch {
	case err == nil:
		for _, crd := range crds.Items {
			if strings.HasSuffix(crd.Spec.Group, openEverestV2GroupSuffix) {
				if v := crd.GetLabels()[openEverestV2VersionLabel]; v != "" {
					return v, nil
				}
				return "2", nil
			}
		}
	case k8serrors.IsForbidden(err):
	default:
		return "", errors.Join(depErr, err)
	}
	return "", depErr
}
