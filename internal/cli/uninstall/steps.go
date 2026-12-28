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

package uninstall

import (
	"context"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/cli/helm"
	"github.com/openeverest/openeverest/v2/internal/cli/steps"
	"github.com/openeverest/openeverest/v2/internal/common"
	inuseuninstall "github.com/openeverest/openeverest/v2/internal/inuse/uninstall"
)

func (u *Uninstall) newStepUninstallHelmChart() steps.Step {
	return steps.Step{
		Desc: "Uninstalling Helm chart",
		F: func(ctx context.Context) error {
			return u.uninstallHelmChart(ctx)
		},
	}
}

// newStepWaitForInUseRelease waits until core protects no object with an
// in-use finalizer any more, so that uninstalling it leaves nothing that
// cannot be deleted. The database namespaces are gone by now, and core,
// still running, releases what they used. It fails at once when no object
// held is being deleted, since waiting would release nothing, and after
// checkTimeout otherwise, either way with the objects held and what to do.
// It only reads.
func (u *Uninstall) newStepWaitForInUseRelease() steps.Step {
	return steps.Step{
		Desc: "Waiting for OpenEverest to release in-use objects",
		F: func(ctx context.Context) error {
			r, err := u.newCheckReader()
			if err != nil {
				return fmt.Errorf("failed to create Kubernetes client: %w", err)
			}
			return u.waitForInUseRelease(ctx, r)
		},
	}
}

func (u *Uninstall) waitForInUseRelease(ctx context.Context, r ctrlclient.Reader) error {
	var held *inuseuninstall.HeldError
	err := wait.PollUntilContextTimeout(ctx, u.checkInterval, u.checkTimeout, true, func(ctx context.Context) (bool, error) {
		err := inuseuninstall.Check(ctx, r)
		if err == nil {
			return true, nil
		}
		var ok bool
		if held, ok = errors.AsType[*inuseuninstall.HeldError](err); !ok {
			return false, err
		}
		if !held.AnyDeleting() {
			return false, held
		}
		u.l.Infof("Waiting for OpenEverest to release %s", countHeld(held))
		return false, nil
	})
	if held != nil && wait.Interrupted(err) {
		return held
	}
	return err
}

// countHeld counts the objects held per kind, e.g. "2 MonitoringDestination(s), 1 Secret(s)".
func countHeld(held *inuseuninstall.HeldError) string {
	counts := make([]string, 0, len(held.Held))
	for _, h := range held.Held {
		counts = append(counts, fmt.Sprintf("%d %s(s)", len(h.Objects), h.Kind))
	}
	return strings.Join(counts, ", ")
}

func (u *Uninstall) newStepDeleteNamespace(ns string) steps.Step {
	return steps.Step{
		Desc: fmt.Sprintf("Deleting namespace '%s'", ns),
		F: func(ctx context.Context) error {
			return wait.PollUntilContextTimeout(ctx, pollInterval, pollTimeout, true, func(ctx context.Context) (bool, error) {
				delObj := &corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{Name: ns},
				}
				err := u.kubeConnector.DeleteNamespace(ctx, delObj)
				if err != nil {
					if k8serrors.IsNotFound(err) {
						return true, nil
					}
					return false, err
				}
				return false, nil
			})
		},
	}
}

// helm doesn't delete CRDs by default, so we need to handle this manually.
func (u *Uninstall) newStepDeleteCRDs() steps.Step {
	return steps.Step{
		Desc: "Uninstalling CRDs",
		F: func(ctx context.Context) error {
			return u.deleteEverestCRDs(ctx)
		},
	}
}

func (u *Uninstall) deleteEverestCRDs(ctx context.Context) error {
	// We first attempt to uninstall the everest-crds chart.
	// This chart may be found only if Everest had been upgraded at least once.
	uninstaller, err := helm.NewUninstaller(
		helm.EverestCRDChartName,
		u.kubeConnector.Namespace(),
		u.config.KubeconfigPath,
	)
	if err != nil {
		return fmt.Errorf("failed to create Helm uninstaller (everest-crds): %w", err)
	}
	chartFound, err := uninstaller.Uninstall(false)
	if err != nil {
		return fmt.Errorf("failed to uninstall Helm chart: %w", err)
	}
	// If this chart was not found (i.e, if no upgrade was performed), that means the CRDs
	// were installed via the everest chart. In that case, we will try to uninstall the CRDs explicitly,
	// because Helm does not uninstall CRDs by default.
	if !chartFound {
		u.l.Infof("%s chart was not installed, deleting CRDs explicitly", helm.EverestCRDChartName)
		return u.listAndDeleteEverestCRDs(ctx)
	}
	return nil
}

func (u *Uninstall) listAndDeleteEverestCRDs(ctx context.Context) error {
	crds, err := u.kubeConnector.ListCRDs(ctx, ctrlclient.MatchingLabels{common.PerconaEverestCRDLabel: "true"})
	if err != nil {
		return fmt.Errorf("failed to list CRDs: %w", err)
	}
	for _, crd := range crds.Items {
		if err := u.kubeConnector.DeleteCRD(ctx, &crd); err != nil {
			return fmt.Errorf("failed to delete CRD: %w", err)
		}
		u.l.Infof("Deleted CRD: %s", crd.GetName())
	}
	return nil
}

func (u *Uninstall) uninstallHelmChart(_ context.Context) error {
	// Delete helm chart.
	uninstaller, err := helm.NewUninstaller(u.kubeConnector.Namespace(), u.kubeConnector.Namespace(), u.config.KubeconfigPath)
	if err != nil {
		return fmt.Errorf("failed to create Helm uninstaller: %w", err)
	}
	_, err = uninstaller.Uninstall(false)
	if err != nil {
		return fmt.Errorf("failed to uninstall Helm chart: %w", err)
	}
	return nil
}
