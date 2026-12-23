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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/netretry"
)

// Cluster is the Kubernetes cluster the suite runs on: a k3d or kind
// cluster it created or reuses.
type Cluster struct {
	// Name is the cluster's name.
	Name string
	// Context is its kubeconfig context.
	Context string
	// Kubeconfig is the path of a kubeconfig with the cluster alone.
	Kubeconfig string
	// Artifacts is the directory helpers save what they see to, such as
	// the logs of a database's pods during a long outage. Empty saves
	// nothing.
	Artifacts string
	provider  Provider
	// Config is the REST configuration of the cluster.
	Config *rest.Config
	// Client reads and writes the cluster. It knows the built-in types;
	// everything else is unstructured.
	Client client.Client
}

// Provider is the tool that makes the cluster.
type Provider string

const (
	// ProviderK3d makes the cluster with k3d, for local runs.
	ProviderK3d Provider = "k3d"
	// ProviderKind makes the cluster with kind, for CI: the repository's
	// containerized runners run kind but not k3d's networking.
	ProviderKind Provider = "kind"
)

// EnsureCluster creates the cluster cfg names, or reuses it when it exists
// and cfg.ReuseCluster is set.
func EnsureCluster(ctx context.Context, cfg *Config) (*Cluster, error) {
	c := &Cluster{Name: cfg.Cluster, Artifacts: cfg.Artifacts, provider: cfg.ClusterProvider}
	switch c.provider {
	case ProviderK3d:
		c.Context = "k3d-" + cfg.Cluster
	case ProviderKind:
		c.Context = "kind-" + cfg.Cluster
	default:
		return nil, fmt.Errorf("unknown cluster provider %q", c.provider)
	}
	exists := c.exists(ctx)
	switch {
	case exists && cfg.ReuseCluster:
		Logf("reusing %s", c)
	default:
		if exists {
			if err := c.Delete(ctx); err != nil {
				return nil, err
			}
		}
		Logf("creating %s", c)
		if err := c.create(ctx, cfg); err != nil {
			return nil, err
		}
	}
	if err := c.writeKubeconfig(ctx); err != nil {
		return nil, err
	}
	// The suite logs what it does itself; without a logger,
	// controller-runtime prints a stack trace to say it has none.
	ctrllog.SetLogger(logr.Discard())
	rc, err := kube.RESTConfig(kube.Options{Context: c.Context})
	if err != nil {
		return nil, err
	}
	c.Config = rc
	cl, err := kube.NewClientFor(rc)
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
	if c.provider == ProviderKind {
		go c.serveLoadBalancers(ctx)
	}
	return c, nil
}

// kubeconfigDefault returns the kubeconfig kubectl and the tool use by
// default: the first file of $KUBECONFIG, or ~/.kube/config.
func kubeconfigDefault() string {
	if k := os.Getenv("KUBECONFIG"); k != "" {
		return filepath.SplitList(k)[0]
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".kube", "config")
}

// Delete deletes the cluster.
func (c *Cluster) Delete(ctx context.Context) error {
	Logf("deleting %s", c)
	var err error
	if c.provider == ProviderKind {
		_, err = Run(ctx, "kind", "delete", "cluster", "--name", c.Name, "--kubeconfig", kubeconfigDefault())
	} else {
		_, err = Run(ctx, "k3d", "cluster", "delete", c.Name)
	}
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

// Helm runs helm against the cluster. It retries a run that failed to
// fetch a chart, or its repository's index, on something that passes, such
// as GitHub's 504s: helm fetches the chart before it changes anything.
func (c *Cluster) Helm(ctx context.Context, args ...string) (string, error) {
	var out string
	err := netretry.Do(ctx, helmFetchRetry, func(ctx context.Context) error {
		var err error
		out, err = Run(ctx, "helm", append([]string{"--kube-context", c.Context}, args...)...)
		return err
	})
	return out, err
}

//nolint:gochecknoglobals // a constant, which Go can't declare of a struct.
var helmFetchRetry = netretry.Policy{
	Attempts: netretry.Default.Attempts, Wait: 2 * time.Second, MaxWait: 15 * time.Second,
	Retryable: HelmFetchFailed,
}

var (
	// helmFetchStatus matches helm's answer to a chart, or to its
	// repository's index, other than 200: "failed to fetch <url> : <status>".
	helmFetchStatus = regexp.MustCompile(`failed to fetch \S+ : (\d{3}) `)
	// helmFetchBroken matches helm's connection to a chart, or to its
	// repository's index, that failed.
	helmFetchBroken = regexp.MustCompile(`(cannot be reached: |Get "[^"]+(\.tgz|/index\.yaml)": ).*` +
		`(connection reset by peer|connection refused|i/o timeout|TLS handshake timeout|Client\.Timeout exceeded|unexpected EOF|: EOF\b)`)
)

// HelmFetchFailed reports whether err, of helm, is a failure to fetch a
// chart or its repository's index that may pass: an answer
// netretry.TransientStatus, or a connection that failed.
func HelmFetchFailed(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if m := helmFetchStatus.FindStringSubmatch(msg); m != nil {
		code, _ := strconv.Atoi(m[1])
		return netretry.TransientStatus(code)
	}
	return helmFetchBroken.MatchString(msg)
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
	return fmt.Sprintf("%s cluster %s", c.provider, c.Name)
}

func (c *Cluster) exists(ctx context.Context) bool {
	var out string
	var err error
	if c.provider == ProviderKind {
		out, err = Run(ctx, "kind", "get", "clusters")
	} else {
		out, err = Run(ctx, "k3d", "cluster", "list", "--no-headers")
	}
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == c.Name {
			return true
		}
	}
	return false
}

// kindNodeImageRe finds the node image dev/kind_config.yaml pins, so that
// the suite runs the Kubernetes the rest of CI runs.
var kindNodeImageRe = regexp.MustCompile(`kindest/node:\S+`)

// maxKindName is the longest kind cluster name whose nodes, named
// <cluster>-control-plane and <cluster>-workerN, are valid node names: DNS
// labels of at most 63 characters.
const maxKindName = 63 - len("-control-plane")

func (c *Cluster) create(ctx context.Context, cfg *Config) error {
	if c.provider == ProviderKind {
		if len(c.Name) > maxKindName {
			return fmt.Errorf("kind cluster name %q is longer than %d characters: its nodes' names wouldn't be valid", c.Name, maxKindName)
		}
		args := []string{
			"create", "cluster", "--name", c.Name, "--wait", "300s", "--kubeconfig", kubeconfigDefault(),
			"--config", filepath.Join(cfg.RepoRoot, "test", "v1tov2", "kind.yaml"),
		}
		if raw, err := os.ReadFile(filepath.Join(cfg.RepoRoot, "dev", "kind_config.yaml")); err == nil {
			if img := kindNodeImageRe.Find(raw); img != nil {
				args = append(args, "--image", string(img))
			}
		}
		_, err := Run(ctx, "kind", append(args, cfg.K3dArgs...)...)
		return err
	}
	args := []string{
		"cluster", "create", c.Name, "--servers", "1", "--agents", "0",
		"--wait", "--timeout", "300s",
		"--kubeconfig-update-default", "--kubeconfig-switch-context=false",
	}
	// Keep k3d usable on a nearly full disk, and leave out Traefik, which v1
	// doesn't use.
	for _, arg := range []string{
		"--disable=traefik",
		"--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%",
		"--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%",
		"--kubelet-arg=image-gc-high-threshold=99",
		"--kubelet-arg=image-gc-low-threshold=98",
	} {
		args = append(args, "--k3s-arg", arg+"@server:0")
	}
	_, err := Run(ctx, "k3d", append(args, cfg.K3dArgs...)...)
	return err
}

// writeKubeconfig makes sure the default kubeconfig has the cluster's
// context, also when reusing a cluster, and writes a kubeconfig of the
// cluster alone, for the tools that only take a kubeconfig, such as
// everestctl v1.
func (c *Cluster) writeKubeconfig(ctx context.Context) error {
	if c.provider == ProviderKind {
		raw, err := Run(ctx, "kind", "get", "kubeconfig", "--name", c.Name)
		if err != nil {
			return err
		}
		if _, err := Run(ctx, "kind", "export", "kubeconfig", "--name", c.Name, "--kubeconfig", kubeconfigDefault()); err != nil {
			return err
		}
		// Not in the artifacts, which CI uploads.
		c.Kubeconfig = filepath.Join(os.TempDir(), "kubeconfig-"+c.Name)
		if err := os.WriteFile(c.Kubeconfig, []byte(raw), 0o600); err != nil {
			return fmt.Errorf("write the kubeconfig: %w", err)
		}
		return nil
	}
	if _, err := Run(ctx, "k3d", "kubeconfig", "merge", c.Name,
		"--kubeconfig-merge-default", "--kubeconfig-switch-context=false",
	); err != nil {
		return err
	}
	out, err := Run(ctx, "k3d", "kubeconfig", "write", c.Name)
	if err != nil {
		return err
	}
	c.Kubeconfig = strings.TrimSpace(out)
	return nil
}

// serveLoadBalancers gives every LoadBalancer Service an address until ctx
// ends, as k3d's service load balancer does: kind has none, and the PSMDB
// operator waits for the address of an exposed replica set. kube-proxy
// routes the address inside the cluster, which is all the suite needs.
func (c *Cluster) serveLoadBalancers(ctx context.Context) {
	next := 1
	for {
		var svcs corev1.ServiceList
		if err := c.Client.List(ctx, &svcs); err == nil {
			for i := range svcs.Items {
				svc := &svcs.Items[i]
				key := types.NamespacedName{Namespace: svc.Namespace, Name: svc.Name}
				if svc.Spec.Type != corev1.ServiceTypeLoadBalancer || len(svc.Status.LoadBalancer.Ingress) > 0 {
					continue
				}
				// 198.18.0.0/15 is for benchmarks (RFC 2544): no network
				// Docker or kind make uses it.
				ip := fmt.Sprintf("198.18.255.%d", next)
				patch := client.MergeFrom(svc.DeepCopy())
				svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: ip}}
				if err := c.Client.Status().Patch(ctx, svc, patch); err != nil {
					Logf("give Service %s a load balancer address: %v", key, err)
					continue
				}
				Logf("gave Service %s the load balancer address %s", key, ip)
				next = next%254 + 1
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
