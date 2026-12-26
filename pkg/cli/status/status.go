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

// Package status provides the logic for the `status` command.
package status

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/cli"
	cliutils "github.com/openeverest/openeverest/v2/pkg/cli/utils"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/output"
	"github.com/openeverest/openeverest/v2/pkg/version"
)

const (
	controllerDeploymentName = "everest-controller"
	pluginHubDeploymentName  = "everest-plugin-hub"
)

// Config holds the configuration for the `status` command.
type Config struct {
	// KubeconfigPath is the path to the kubeconfig file.
	KubeconfigPath string
	// Pretty if set print the output in pretty mode.
	Pretty bool
	// JSON if set print the output in JSON mode.
	JSON bool
	// YAML if set print the output in YAML mode.
	YAML bool
}

// Status provides the functionality to check Everest health.
type Status struct {
	l          *zap.SugaredLogger
	cfg        Config
	kubeClient kubernetes.KubernetesConnector
}

// ComponentStatus represents the health status of a single component.
type ComponentStatus struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Ready     bool   `json:"ready"`
	Message   string `json:"message,omitempty"`
}

// ProviderStatus represents the health status of an installed provider.
type ProviderStatus struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Ready   bool   `json:"ready"`
	Message string `json:"message,omitempty"`
}

// OverallStatus represents the overall health status of Everest.
type OverallStatus struct {
	EverestVersion string            `json:"everestVersion"`
	Healthy        bool              `json:"healthy"`
	Components     []ComponentStatus `json:"components"`
	Providers      []ProviderStatus  `json:"providers"`
	Namespaces     []string          `json:"namespaces"`
}

// NewStatus returns a new Status struct.
func NewStatus(cfg Config, l *zap.SugaredLogger) (*Status, error) {
	s := &Status{
		l:   l.With("component", "status"),
		cfg: cfg,
	}
	if cfg.Pretty {
		s.l = zap.NewNop().Sugar()
	}

	var err error
	s.kubeClient, err = cliutils.NewKubeConnector(s.l, cfg.KubeconfigPath)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Run executes the status check.
func (s *Status) Run(ctx context.Context) error {
	result, err := s.collect(ctx)
	if err != nil {
		return err
	}

	// Print results.
	if s.cfg.JSON {
		return s.printJSON(result)
	}
	if s.cfg.YAML {
		if err := cli.Encode(os.Stdout, result, true); err != nil {
			return fmt.Errorf("failed to marshal status: %w", err)
		}
		return nil
	}
	s.printPretty(result)
	return nil
}

func (s *Status) collect(ctx context.Context) (*OverallStatus, error) {
	result := &OverallStatus{
		Healthy: true,
	}

	// Get Everest version.
	ev, err := version.EverestVersionFromDeployment(ctx, s.kubeClient, s.kubeClient.Namespace())
	if err != nil {
		if k8serrors.IsNotFound(err) {
			result.EverestVersion = "[NOT INSTALLED]"
			result.Healthy = false
		} else {
			return nil, fmt.Errorf("failed to get Everest version: %w", err)
		}
	} else {
		result.EverestVersion = fmt.Sprintf("v%s", ev.String())
	}

	// Check core v2 components.
	s.checkCoreComponents(ctx, result)

	// Check installed providers.
	s.checkProviders(ctx, result)

	// Get managed namespaces.
	s.getManagedNamespaces(ctx, result)

	return result, nil
}

func (s *Status) checkCoreComponents(ctx context.Context, result *OverallStatus) {
	ns := s.kubeClient.Namespace()
	coreDeployments := []string{
		common.PerconaEverestDeploymentName,
		controllerDeploymentName,
	}

	for _, name := range coreDeployments {
		cs := s.checkDeployment(ctx, name, ns)
		result.Components = append(result.Components, cs)
		if !cs.Ready {
			result.Healthy = false
		}
	}

	// Plugin Hub is optional (omitted when plugins.hub.enabled=false).
	depl, err := s.kubeClient.GetDeployment(ctx, types.NamespacedName{
		Name:      pluginHubDeploymentName,
		Namespace: ns,
	})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return
		}
		result.Components = append(result.Components, ComponentStatus{
			Name:      pluginHubDeploymentName,
			Namespace: ns,
			Message:   fmt.Sprintf("error: %v", err),
		})
		result.Healthy = false
		return
	}

	cs := deploymentComponentStatus(depl, pluginHubDeploymentName, ns)
	result.Components = append(result.Components, cs)
	if !cs.Ready {
		result.Healthy = false
	}
}

func (s *Status) checkProviders(ctx context.Context, result *OverallStatus) {
	providers, err := s.kubeClient.ListProviders(ctx)
	if err != nil {
		s.l.Debugf("Failed to list providers: %v", err)
		result.Providers = append(result.Providers, ProviderStatus{
			Name:    "providers",
			Ready:   false,
			Message: fmt.Sprintf("error: %v", err),
		})
		result.Healthy = false
		return
	}

	slices.SortFunc(providers.Items, func(a, b corev1alpha1.Provider) int {
		return strings.Compare(a.Name, b.Name)
	})

	for _, p := range providers.Items {
		ps := ProviderStatus{
			Name:  p.Name,
			Ready: true,
		}
		if p.Spec.Release != nil && p.Spec.Release.Version != "" {
			ps.Version = p.Spec.Release.Version
		}
		if ready := meta.FindStatusCondition(p.Status.Conditions, "Ready"); ready != nil {
			ps.Ready = ready.Status == metav1.ConditionTrue
			if !ps.Ready {
				if ready.Message != "" {
					ps.Message = ready.Message
				} else {
					ps.Message = ready.Reason
				}
				result.Healthy = false
			}
		}
		result.Providers = append(result.Providers, ps)
	}
}

func (s *Status) getManagedNamespaces(ctx context.Context, result *OverallStatus) {
	nsList, err := s.kubeClient.GetDBNamespaces(ctx)
	if err != nil {
		s.l.Debugf("Failed to get managed namespaces: %v", err)
		return
	}

	for _, ns := range nsList.Items {
		result.Namespaces = append(result.Namespaces, ns.GetName())
	}
}

func (s *Status) checkDeployment(ctx context.Context, name, namespace string) ComponentStatus {
	depl, err := s.kubeClient.GetDeployment(ctx, types.NamespacedName{
		Name:      name,
		Namespace: namespace,
	})
	if err != nil {
		cs := ComponentStatus{
			Name:      name,
			Namespace: namespace,
		}
		if k8serrors.IsNotFound(err) {
			cs.Message = "not found"
		} else {
			cs.Message = fmt.Sprintf("error: %v", err)
		}
		return cs
	}

	return deploymentComponentStatus(depl, name, namespace)
}

func deploymentComponentStatus(depl *appsv1.Deployment, name, namespace string) ComponentStatus {
	cs := ComponentStatus{
		Name:      name,
		Namespace: namespace,
		Ready:     isDeploymentReady(depl),
	}
	if !cs.Ready {
		cs.Message = fmt.Sprintf(
			"%d/%d ready",
			depl.Status.ReadyReplicas,
			depl.Status.Replicas,
		)
	}
	return cs
}

func isDeploymentReady(depl *appsv1.Deployment) bool {
	return depl.Status.ReadyReplicas == depl.Status.Replicas &&
		depl.Status.Replicas == depl.Status.UpdatedReplicas &&
		depl.Status.UnavailableReplicas == 0 &&
		depl.GetGeneration() == depl.Status.ObservedGeneration
}

func (s *Status) printJSON(result *OverallStatus) error {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal status: %w", err)
	}
	_, _ = fmt.Fprintln(os.Stdout, string(data))
	return nil
}

func (s *Status) printPretty(result *OverallStatus) {
	var out io.Writer = os.Stdout

	// Header
	if result.Healthy {
		_, _ = fmt.Fprint(out, output.Success("Everest %s is healthy", result.EverestVersion))
	} else {
		_, _ = fmt.Fprint(out, output.Failure("Everest %s has issues", result.EverestVersion))
	}

	// Components
	_, _ = fmt.Fprintln(out, "\nComponents:")
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "  NAME\tNAMESPACE\tSTATUS\tMESSAGE")
	for _, c := range result.Components {
		status := "✅ Ready"
		if !c.Ready {
			status = "❌ Not Ready"
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", c.Name, c.Namespace, status, c.Message)
	}
	_ = w.Flush()

	// Namespaces
	if len(result.Namespaces) > 0 {
		_, _ = fmt.Fprintf(out, "\nManaged Namespaces: %s\n", strings.Join(result.Namespaces, ", "))
	}

	// Providers
	if len(result.Providers) > 0 {
		_, _ = fmt.Fprintln(out, "\nProviders:")
		w = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "  NAME\tVERSION\tSTATUS\tMESSAGE")
		for _, p := range result.Providers {
			status := "✅ Ready"
			if !p.Ready {
				status = "❌ Not Ready"
			}
			_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", p.Name, p.Version, status, p.Message)
		}
		_ = w.Flush()
	}
}
