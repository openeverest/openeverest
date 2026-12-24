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

package framework

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// V1ChartRepo is the Helm repository of the v1 charts.
	V1ChartRepo = "https://openeverest.github.io/helm-charts/"
	// SystemNamespace is where v1 is installed.
	SystemNamespace = "everest-system"
	// AdminPassword is the password of v1's admin account.
	AdminPassword = "admin-e2e-v1" //nolint:gosec // a test password.
)

// Source is how v1 was installed.
type Source string

const (
	// SourceEverestctl is `everestctl install`, how most v1 users
	// installed it: the main chart as the Helm release everest-system, and
	// each DB namespace as a release of the everest-db-namespace chart
	// named after it.
	SourceEverestctl Source = "everestctl"
	// SourceHelm is `helm install everest openeverest/openeverest`, as v1's
	// docs describe: the release everest renders the first DB namespace
	// itself, and each other DB namespace is a release of the
	// everest-db-namespace chart named after it.
	SourceHelm Source = "helm"
)

// V1Install is a v1 installation the way a v1 user makes one.
type V1Install struct {
	// Source is how v1 is installed.
	Source Source
	// Version is the v1 release, e.g. 1.17.1.
	Version string
	// MainNamespace is the first DB namespace, made with v1.
	MainNamespace string
	// ExtraNamespaces are DB namespaces added afterwards.
	ExtraNamespaces []string
}

// DBNamespaces returns every DB namespace of the installation.
func (v *V1Install) DBNamespaces() []string {
	return append([]string{v.MainNamespace}, v.ExtraNamespaces...)
}

// ReleaseName returns the name of v1's main Helm release.
func (v *V1Install) ReleaseName() string {
	if v.Source == SourceHelm {
		return "everest"
	}
	return SystemNamespace
}

// Install installs v1 and its DB namespaces and waits for their operators.
// It is idempotent: what is installed already is left alone.
func (v *V1Install) Install(ctx context.Context, c *Cluster) error {
	var err error
	switch v.Source {
	case SourceEverestctl:
		err = v.installWithEverestctl(ctx, c)
	case SourceHelm:
		err = v.installWithHelm(ctx, c)
	default:
		err = fmt.Errorf("unknown v1 source %q", v.Source)
	}
	if err != nil {
		return err
	}
	for _, ns := range v.DBNamespaces() {
		err := operatorsInstalled(ctx, c, ns)
		if err != nil && v.Source == SourceHelm {
			// The chart installed, but OLM left an operator out (#4039):
			// clear OLM's state in ns, install the chart again and wait
			// once more.
			Logf("the operators of %s aren't installed, installing again once: %v\n%s", ns, err, HookDiagnostics(ctx, c, ns))
			if clearErr := clearStuckOLM(ctx, c, ns); clearErr != nil {
				return errors.Join(err, fmt.Errorf("clear OLM's state in %s: %w", ns, clearErr))
			}
			if installErr := v.helmInstallNamespace(ctx, c, ns); installErr != nil {
				return errors.Join(err, installErr)
			}
			if err = operatorsInstalled(ctx, c, ns); err != nil {
				Logf("the operators of %s still aren't installed:\n%s", ns, HookDiagnostics(ctx, c, ns))
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// operatorsInstalled waits until v1 reports every engine of ns installed.
func operatorsInstalled(ctx context.Context, c *Cluster, ns string) error {
	return Eventually(ctx, 10*time.Minute, 5*time.Second, "operators in "+ns, func() error {
		return enginesInstalled(ctx, c.Client, ns)
	})
}

func (v *V1Install) installWithEverestctl(ctx context.Context, c *Cluster) error {
	everestctl, err := Everestctl(ctx, v.Version)
	if err != nil {
		return err
	}
	if !helmReleaseExists(ctx, c, SystemNamespace, v.ReleaseName()) {
		Logf("installing OpenEverest v1 %s with everestctl", v.Version)
		if _, err := Run(ctx, everestctl, "install", "--kubeconfig", c.Kubeconfig,
			"--version", v.Version, "--namespaces", v.MainNamespace,
			"--skip-wizard", "--disable-telemetry",
			"--helm.set", "server.initialAdminPassword="+AdminPassword,
		); err != nil {
			return err
		}
	}
	for _, ns := range v.ExtraNamespaces {
		if helmReleaseExists(ctx, c, ns, ns) {
			continue
		}
		Logf("adding DB namespace %s with everestctl", ns)
		if err := addNamespaceV1(ctx, c, everestctl, ns); err != nil {
			return err
		}
	}
	return nil
}

func (v *V1Install) installWithHelm(ctx context.Context, c *Cluster) error {
	Logf("installing OpenEverest v1 %s with Helm", v.Version)
	for _, ns := range v.DBNamespaces() {
		if err := v.helmInstallNamespace(ctx, c, ns); err != nil {
			return err
		}
	}
	return nil
}

func helmReleaseExists(ctx context.Context, c *Cluster, ns, name string) bool {
	_, err := c.Helm(ctx, "status", name, "--namespace", ns)
	return err == nil
}

// enginesInstalled checks that every DatabaseEngine of ns is installed.
func enginesInstalled(ctx context.Context, c client.Reader, ns string) error {
	engines, err := List(ctx, c, DatabaseEngineGVK, ns)
	if err != nil {
		return err
	}
	if len(engines) < 3 {
		return fmt.Errorf("%d DatabaseEngines in %s", len(engines), ns)
	}
	var waiting []string
	for _, e := range engines {
		if s, _, _ := unstructured.NestedString(e.Object, "status", "status"); s != "installed" {
			waiting = append(waiting, fmt.Sprintf("%s is %q", e.GetName(), s))
		}
	}
	if len(waiting) > 0 {
		return fmt.Errorf("%s", strings.Join(waiting, ", "))
	}
	return nil
}

// The kinds of v1 and of the Percona operators the suite reads.
//
//nolint:gochecknoglobals // constants, which Go can't declare of a struct type.
var (
	DatabaseClusterGVK       = v1GVK("DatabaseCluster")
	DatabaseClusterBackupGVK = v1GVK("DatabaseClusterBackup")
	DatabaseEngineGVK        = v1GVK("DatabaseEngine")
	BackupStorageGVK         = v1GVK("BackupStorage")
	MonitoringConfigGVK      = v1GVK("MonitoringConfig")
	PXCGVK                   = schema.GroupVersionKind{Group: "pxc.percona.com", Version: "v1", Kind: "PerconaXtraDBCluster"}
	PSMDBGVK                 = schema.GroupVersionKind{Group: "psmdb.percona.com", Version: "v1", Kind: "PerconaServerMongoDB"}
	PGGVK                    = schema.GroupVersionKind{Group: "pgv2.percona.com", Version: "v2", Kind: "PerconaPGCluster"}
)

func v1GVK(kind string) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: kind}
}

// List lists the objects of a kind in a namespace, all namespaces when ns
// is empty.
func List(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, ns string) ([]unstructured.Unstructured, error) {
	l := &unstructured.UnstructuredList{}
	l.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
	if err := c.List(ctx, l, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list %s in %q: %w", gvk.Kind, ns, err)
	}
	return l.Items, nil
}

// Get gets an object of a kind.
func Get(ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, ns, name string) (*unstructured.Unstructured, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u); err != nil {
		return nil, fmt.Errorf("get %s %s/%s: %w", gvk.Kind, ns, name, err)
	}
	return u, nil
}

// Upgrade upgrades v1 to version as its documentation says to for how it was
// installed: everestctl upgrade for everestctl, and for Helm the CRDs, the
// core release and each DB namespace's release, since everestctl only knows
// DB namespaces that are releases of their own. It returns what the commands
// printed.
func (v *V1Install) Upgrade(ctx context.Context, c *Cluster, version string) (string, error) {
	if v.Source != SourceHelm {
		everestctl, err := Everestctl(ctx, version)
		if err != nil {
			return "", err
		}
		return Run(ctx, everestctl, "upgrade", "--kubeconfig", c.Kubeconfig, "--version", version, "--disable-telemetry")
	}
	// release, chart, namespace, and how the release takes the chart: the
	// CRDs come in the core chart's crds/, which Helm never upgrades.
	upgrades := [][4]string{
		{"everest-crds", "everest-crds", SystemNamespace, "--take-ownership"},
		{v.ReleaseName(), "openeverest", SystemNamespace, "--reset-then-reuse-values"},
	}
	for _, ns := range v.ExtraNamespaces {
		upgrades = append(upgrades, [4]string{ns, "everest-db-namespace", ns, "--reset-then-reuse-values"})
	}
	var out strings.Builder
	for _, u := range upgrades {
		args := []string{
			"upgrade", "--install", u[0], u[1], "--namespace", u[2], u[3],
			"--repo", V1ChartRepo, "--version", version, wait, "--timeout", "15m",
		}
		o, err := c.Helm(ctx, args...)
		fmt.Fprintf(&out, "$ helm %s\n%s\n", strings.Join(args, " "), o)
		if err != nil {
			return out.String(), err
		}
	}
	return out.String(), nil
}

// helmInstallNamespace installs the chart of v1 that installs the operators
// of the DB namespace ns: v1's own for its main DB namespace, the DB
// namespace chart for another.
func (v *V1Install) helmInstallNamespace(ctx context.Context, c *Cluster, ns string) error {
	if ns == v.MainNamespace {
		return helmInstallV1(ctx, c, ns, "upgrade", "--install", v.ReleaseName(), "openeverest",
			"--repo", V1ChartRepo, "--version", v.Version,
			"--namespace", SystemNamespace, "--create-namespace",
			"--set", "server.initialAdminPassword="+AdminPassword,
			"--set", "telemetry=false",
			"--set", "dbNamespace.namespaceOverride="+v.MainNamespace,
		)
	}
	Logf("adding DB namespace %s with Helm", ns)
	return helmInstallV1(ctx, c, ns, "upgrade", "--install", ns, "everest-db-namespace",
		"--repo", V1ChartRepo, "--version", v.Version,
		"--namespace", ns, "--create-namespace",
	)
}
