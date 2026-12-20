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
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// Cluster is the Kubernetes cluster the suite runs on: a k3d cluster it
// created or reuses.
type Cluster struct {
	// Name is the k3d cluster's name.
	Name string
	// Context is its kubeconfig context.
	Context string
	// Kubeconfig is the path of a kubeconfig with the cluster alone.
	Kubeconfig string
	// Client reads and writes the cluster. It knows the built-in types;
	// everything else is unstructured.
	Client client.Client
}

// EnsureCluster creates the k3d cluster cfg names, or reuses it when it
// exists and cfg.ReuseCluster is set.
func EnsureCluster(ctx context.Context, cfg *Config) (*Cluster, error) {
	c := &Cluster{Name: cfg.Cluster, Context: "k3d-" + cfg.Cluster}
	exists := clusterExists(ctx, cfg.Cluster)
	switch {
	case exists && cfg.ReuseCluster:
		Logf("reusing k3d cluster %s", cfg.Cluster)
	default:
		if exists {
			Logf("deleting k3d cluster %s", cfg.Cluster)
			if _, err := Run(ctx, "k3d", "cluster", "delete", cfg.Cluster); err != nil {
				return nil, err
			}
		}
		Logf("creating k3d cluster %s", cfg.Cluster)
		args := []string{
			"cluster", "create", cfg.Cluster, "--servers", "1", "--agents", "0",
			"--wait", "--timeout", "300s",
			"--kubeconfig-update-default", "--kubeconfig-switch-context=false",
		}
		// Keep k3d usable on a nearly full disk, and leave out Traefik,
		// which v1 doesn't use.
		for _, arg := range []string{
			"--disable=traefik",
			"--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%",
			"--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%",
			"--kubelet-arg=image-gc-high-threshold=99",
			"--kubelet-arg=image-gc-low-threshold=98",
		} {
			args = append(args, "--k3s-arg", arg+"@server:0")
		}
		args = append(args, cfg.K3dArgs...)
		if _, err := Run(ctx, "k3d", args...); err != nil {
			return nil, err
		}
	}
	// Make sure the default kubeconfig has the context, also when reusing a
	// cluster, and write a kubeconfig of the cluster alone, for the tools
	// that only take a kubeconfig, such as everestctl v1.
	if _, err := Run(ctx, "k3d", "kubeconfig", "merge", cfg.Cluster,
		"--kubeconfig-merge-default", "--kubeconfig-switch-context=false",
	); err != nil {
		return nil, err
	}
	out, err := Run(ctx, "k3d", "kubeconfig", "write", cfg.Cluster)
	if err != nil {
		return nil, err
	}
	c.Kubeconfig = strings.TrimSpace(out)
	cl, err := kube.NewClient(kube.Options{Context: c.Context})
	if err != nil {
		return nil, err
	}
	c.Client = cl
	if err := Eventually(ctx, 3*time.Minute, 5*time.Second, "the cluster's API", func() error {
		_, err := c.Kubectl(ctx, "get", "--raw", "/readyz")
		return err
	}); err != nil {
		return nil, err
	}
	return c, nil
}

func clusterExists(ctx context.Context, name string) bool {
	out, err := Run(ctx, "k3d", "cluster", "list", "--no-headers")
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == name {
			return true
		}
	}
	return false
}

// Delete deletes the k3d cluster.
func (c *Cluster) Delete(ctx context.Context) error {
	Logf("deleting k3d cluster %s", c.Name)
	_, err := Run(ctx, "k3d", "cluster", "delete", c.Name)
	return err
}

// Kubectl runs kubectl against the cluster.
func (c *Cluster) Kubectl(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "kubectl", append([]string{"--context", c.Context}, args...)...)
}

// Apply applies manifests with kubectl, server-side, as v1 users would with
// kubectl apply.
func (c *Cluster) Apply(ctx context.Context, manifests string) error {
	_, err := RunStdin(ctx, strings.NewReader(manifests),
		"kubectl", "--context", c.Context, "apply", "-f", "-",
	)
	return err
}

// Helm runs helm against the cluster.
func (c *Cluster) Helm(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, "helm", append([]string{"--kube-context", c.Context}, args...)...)
}

// Exec runs a command in a container of a pod.
func (c *Cluster) Exec(ctx context.Context, namespace, pod, container string, command ...string) (string, error) {
	args := []string{"-n", namespace, "exec", pod}
	if container != "" {
		args = append(args, "-c", container)
	}
	args = append(args, "--")
	return c.Kubectl(ctx, append(args, command...)...)
}

// String returns the cluster's name.
func (c *Cluster) String() string {
	return fmt.Sprintf("k3d cluster %s", c.Name)
}
