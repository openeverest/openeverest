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

//go:build e2e

// Package compat_test installs, upgrades and rolls back OpenEverest with
// Helm on a real cluster, and runs a provider built from this checkout
// through it, to check what the compatibility window and the upgrade checks
// promise users. README.md lists what it covers and how to run it.
package compat_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/openeverest/openeverest/api/v2/contract"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// config is what the suite reads from the environment; the
// test-compat-e2e make target sets all of it.
type suiteConfig struct {
	// namespace is the namespace the suite installs core into. It never
	// names one itself, so that nothing it checks can depend on one.
	namespace string
	// chart is the directory of the dev chart, as make dev-chart builds it.
	chart string
	// image is the OpenEverest image, repository:tag, already loaded into
	// the cluster: the server, the controller and the upgrade check's Job.
	image string
	// providerImage is the test provider's image, already loaded into the
	// cluster.
	providerImage string
	// previousImage is this checkout's core built to need only contract
	// version previousContract, already loaded into the cluster: the core
	// of the previous release, which starts on its CRDs.
	previousImage    string
	previousContract string
	// controllerImage is this checkout's controller built as release
	// controllerRelease, which needs a fresh install, already loaded into
	// the cluster: only a release's build checks its upgrade path at
	// startup.
	controllerImage   string
	controllerRelease string
	// helm is the Helm binary.
	helm string
}

func configFromEnv() (suiteConfig, error) {
	c := suiteConfig{
		namespace:         os.Getenv("COMPAT_E2E_NAMESPACE"),
		chart:             os.Getenv("COMPAT_E2E_CHART"),
		image:             os.Getenv("COMPAT_E2E_IMAGE"),
		providerImage:     os.Getenv("COMPAT_E2E_PROVIDER_IMAGE"),
		previousImage:     os.Getenv("COMPAT_E2E_PREVIOUS_IMAGE"),
		previousContract:  os.Getenv("COMPAT_E2E_PREVIOUS_CONTRACT"),
		controllerImage:   os.Getenv("COMPAT_E2E_CONTROLLER_IMAGE"),
		controllerRelease: os.Getenv("COMPAT_E2E_CONTROLLER_RELEASE"),
		helm:              os.Getenv("COMPAT_E2E_HELM"),
	}
	if c.helm == "" {
		c.helm = "helm"
	}
	var missing []string
	for name, v := range map[string]string{
		"COMPAT_E2E_NAMESPACE":          c.namespace,
		"COMPAT_E2E_CHART":              c.chart,
		"COMPAT_E2E_IMAGE":              c.image,
		"COMPAT_E2E_PROVIDER_IMAGE":     c.providerImage,
		"COMPAT_E2E_PREVIOUS_IMAGE":     c.previousImage,
		"COMPAT_E2E_PREVIOUS_CONTRACT":  c.previousContract,
		"COMPAT_E2E_CONTROLLER_IMAGE":   c.controllerImage,
		"COMPAT_E2E_CONTROLLER_RELEASE": c.controllerRelease,
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return c, fmt.Errorf("set %s; make test-compat-e2e sets them all", strings.Join(missing, ", "))
	}
	for name, image := range map[string]string{
		"COMPAT_E2E_IMAGE": c.image, "COMPAT_E2E_PREVIOUS_IMAGE": c.previousImage,
		"COMPAT_E2E_CONTROLLER_IMAGE": c.controllerImage,
	} {
		if !strings.Contains(image, ":") {
			return c, fmt.Errorf("%s %q is not repository:tag", name, image)
		}
	}
	return c, nil
}

// imageRepository and imageTag split cfg.image.
func (c suiteConfig) imageRepository() string { return repository(c.image) }
func (c suiteConfig) imageTag() string        { return tag(c.image) }

// repository and tag split an image, repository:tag.
func repository(image string) string { return image[:strings.LastIndex(image, ":")] }
func tag(image string) string        { return image[strings.LastIndex(image, ":")+1:] }

//nolint:gochecknoglobals // TestMain can share them no other way.
var (
	cfg       suiteConfig
	k8s       client.Client
	clientset *kubernetes.Clientset
)

func TestMain(m *testing.M) {
	if err := setUp(); err != nil {
		fmt.Fprintf(os.Stderr, "compat e2e: %v\n", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func setUp() error {
	var err error
	if cfg, err = configFromEnv(); err != nil {
		return err
	}
	restConfig, err := config.GetConfig()
	if err != nil {
		return fmt.Errorf("read the kubeconfig: %w", err)
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		clientgoscheme.AddToScheme, apiextensionsv1.AddToScheme, oecorev1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			return err
		}
	}
	if k8s, err = client.New(restConfig, client.Options{Scheme: scheme}); err != nil {
		return fmt.Errorf("create the Kubernetes client: %w", err)
	}
	if clientset, err = kubernetes.NewForConfig(restConfig); err != nil {
		return fmt.Errorf("create the Kubernetes clientset: %w", err)
	}
	return requireNoOpenEverest(context.Background())
}

// requireNoOpenEverest refuses a cluster that already has core CRDs. The
// suite installs OpenEverest, replaces its cluster-scoped CRDs and leaves
// them for inspection, so it would break an installation already there.
func requireNoOpenEverest(ctx context.Context) error {
	crds, err := coreCRDs(ctx)
	if err != nil {
		return err
	}
	if len(crds) > 0 {
		return fmt.Errorf("the cluster already has OpenEverest CRDs, such as %s: run the suite on a cluster without "+
			"OpenEverest, for example after make %s-cluster-reset", crds[0].Name, clusterProvider())
	}
	return nil
}

func clusterProvider() string {
	if p := os.Getenv("CLUSTER_PROVIDER"); p != "" {
		return p
	}
	return "k3d"
}

// helm runs Helm and returns what it printed, stdout and stderr together,
// which is where Helm writes why it failed.
func helm(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Logf("$ helm %s", strings.Join(args, " "))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, cfg.helm, args...) //nolint:gosec // the suite's Helm.
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err != nil {
		t.Logf("helm failed: %v\n%s", err, out.String())
	}
	return out.String(), err
}

// mustHelm runs Helm and fails the test when it fails.
func mustHelm(t *testing.T, args ...string) string {
	t.Helper()
	out, err := helm(t, args...)
	if err != nil {
		t.Fatalf("helm %s: %v", args[0], err)
	}
	return out
}

// waitTimeout bounds every wait of eventually. The startup gate reads
// again every 15 seconds, and pods of local images start in seconds.
const waitTimeout = 2 * time.Minute

// eventually calls check until it returns nil, and fails the test with
// its last error when waitTimeout passes first.
func eventually(t *testing.T, what string, check func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
	defer cancel()
	for {
		err := check(ctx)
		if err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s: not within %s: %v", what, waitTimeout, err)
		case <-time.After(2 * time.Second):
		}
	}
}

// errNotYet is what a check of eventually returns while it waits.
var errNotYet = errors.New("not yet")

// dumpDiagnostics logs what explains a failure: the Helm releases, the
// pods, the Events and the provider logs.
func dumpDiagnostics(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := func(name string, args ...string) {
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput() //nolint:gosec // the suite's own commands.
		t.Logf("$ %s %s\n%s%v", name, strings.Join(args, " "), out, errOrEmpty(err))
	}
	run(cfg.helm, "list", "--all", "--namespace", cfg.namespace)
	run(cfg.helm, "history", crdsRelease, "--namespace", cfg.namespace)
	run("kubectl", "get", "crd", "-l", contract.CoreCRDLabel, "-L", contract.CoreVersionKey)
	run("kubectl", "get", "providers", "-o", "custom-columns=NAME:.metadata.name,BUILT-FOR:.metadata.annotations.openeverest\\.io/contract-version,RUNNING:.status.contractVersion,ACKNOWLEDGED:.metadata.annotations.openeverest\\.io/compatibility-acknowledged")
	run("kubectl", "get", "pods,jobs", "--namespace", cfg.namespace, "-o", "wide")
	run("kubectl", "get", "pods", "--namespace", providerNamespace, "-o", "wide")
	run("kubectl", "logs", "--namespace", cfg.namespace, "job/"+crdsRelease+"-upgrade-check", "--tail=50")
	run("kubectl", "logs", "--namespace", providerNamespace, "-l", "app.kubernetes.io/name=compat-e2e-provider", "--prefix", "--tail=50")
	run("kubectl", "get", "events", "--all-namespaces", "--sort-by=.lastTimestamp")
}

func errOrEmpty(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
