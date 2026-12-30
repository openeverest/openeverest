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

// Package kubernetes provides functionality for kubernetes.
package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	olmv1alpha1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	enginefeatureseverestv1alpha1 "github.com/percona/everest-operator/api/enginefeatures.everest/v1alpha1"
	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"go.uber.org/zap"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/flowcontrol"
	"k8s.io/client-go/util/homedir"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	extensionsv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
)

type (
	// ClusterType defines type of cluster.
	ClusterType string
)

const (
	// ClusterTypeUnknown is for unknown type.
	ClusterTypeUnknown ClusterType = "unknown"
	// ClusterTypeMinikube is for minikube.
	ClusterTypeMinikube ClusterType = "minikube"
	// ClusterTypeEKS is for EKS.
	ClusterTypeEKS ClusterType = "eks"
	// ClusterTypeGKE is for GKE.
	ClusterTypeGKE ClusterType = "gke"
	// ClusterTypeOpenShift is for OpenShift.
	ClusterTypeOpenShift ClusterType = "openshift"
	// ClusterTypeGeneric is a generic type.
	ClusterTypeGeneric ClusterType = "generic"

	// OLMNamespace is the namespace where OLM is installed.
	OLMNamespace = "everest-olm"

	pollInterval = 5 * time.Second
	pollTimeout  = 15 * time.Minute

	deploymentRestartAnnotation = "kubectl.kubernetes.io/restartedAt"

	backoffInterval   = 5 * time.Second
	backoffMaxRetries = 5

	defaultQPSLimit   = 100
	defaultBurstLimit = 150
)

// Kubernetes is a client for Kubernetes.
type Kubernetes struct {
	k8sClient   ctrlclient.Client
	watchClient ctrlclient.WithWatch
	l           *zap.SugaredLogger
	restConfig  *rest.Config
	kubeconfig  string
	// namespace is the namespace where OpenEverest is installed.
	namespace string
	// it is required for handling plain runtime.Objects (ApplyManifestFile)
	// WARNING: do not access this field directly, use getDiscoveryClient() instead.
	// This field is lazy initialized because it is not always needed.
	discoveryClient discovery.DiscoveryInterface
	// discoveryOnce guards the lazy initialization of discoveryClient.
	discoveryOnce sync.Once
}

// NewEmpty returns new empty Kubernetes object.
// useful for testing.
func NewEmpty(l *zap.SugaredLogger, namespace string) *Kubernetes {
	return &Kubernetes{
		l:         l.With("component", "kubernetes"),
		namespace: namespace,
	}
}

// Kubeconfig returns the path to the kubeconfig.
// This value is available only if the client was created with New() function.
func (k *Kubernetes) Kubeconfig() string {
	return k.kubeconfig
}

// New returns a new Kubernetes object for the kubeconfig kubeconfigPath
// names, found the way kubectl finds it (KubeconfigLoadingRules).
func New(kubeconfigPath string, l *zap.SugaredLogger, namespace string) (KubernetesConnector, error) {
	rules := KubeconfigLoadingRules(kubeconfigPath)
	restConfig, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{}).ClientConfig()
	if clientcmd.IsEmptyConfig(err) {
		return nil, noClusterError(rules)
	}
	if err != nil {
		return nil, fmt.Errorf("could not load the kubeconfig: %w", err)
	}

	restConfig.QPS = defaultQPSLimit
	restConfig.Burst = defaultBurstLimit
	k8client, err := ctrlclient.New(restConfig, getKubernetesClientOptions(nil))
	if err != nil {
		return nil, err
	}
	watchClient, err := ctrlclient.NewWithWatch(restConfig, getKubernetesClientOptions(nil))
	if err != nil {
		return nil, err
	}

	return &Kubernetes{
		k8sClient:   k8client,
		watchClient: watchClient,
		l:           l.With("component", "kubernetes"),
		restConfig:  restConfig,
		kubeconfig:  rules.GetDefaultFilename(),
		namespace:   namespace,
	}, nil
}

// noClusterError is the error of New when the kubeconfig rules find names
// no cluster: it names every file the rules looked in, and says when the
// kubeconfig has contexts but no current-context. client-go's own error
// names no file, and suggests KUBERNETES_MASTER, which the CLI doesn't read.
func noClusterError(rules *clientcmd.ClientConfigLoadingRules) error {
	files := rules.GetLoadingPrecedence()
	looked := make([]string, 0, len(files))
	for _, f := range files {
		if _, err := os.Stat(f); errors.Is(err, fs.ErrNotExist) {
			f += " (not found)"
		}
		looked = append(looked, f)
	}
	where := "Looked in: " + strings.Join(looked, ", ")
	if cfg, err := rules.Load(); err == nil && cfg.CurrentContext == "" && len(cfg.Contexts) > 0 {
		return fmt.Errorf("the kubeconfig sets no current-context, so there is no cluster to connect to. "+
			"Choose one with 'kubectl config use-context <name>'. %s", where)
	}
	return fmt.Errorf("found no cluster to connect to in the kubeconfig. "+
		"Pass --kubeconfig, or set KUBECONFIG to the kubeconfig files to use. %s", where)
}

// KubeconfigLoadingRules returns the rules kubectl loads a kubeconfig by:
// the file path names when it is set, else the files the KUBECONFIG
// environment variable lists, separated by the OS's list separator (":",
// or ";" on Windows), merged, else .kube/config in the home directory,
// which client-go finds on Windows too, where HOME is usually unset. A
// leading "~" in path, or in a file KUBECONFIG lists, stands for the home
// directory, for a path that a shell did not expand, such as one from an
// env file.
func KubeconfigLoadingRules(path string) *clientcmd.ClientConfigLoadingRules {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = expandHome(path)
	for i, f := range rules.Precedence {
		rules.Precedence[i] = expandHome(f)
	}
	return rules
}

// expandHome replaces a leading "~", alone or followed by a path
// separator, with the home directory.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		return path
	}
	return filepath.Join(homedir.HomeDir(), path[1:])
}

// NewInCluster creates a new kubernetes client using incluster authentication.
func NewInCluster(ctx context.Context, l *zap.SugaredLogger, cacheOptions *cache.Options, namespace string) (KubernetesConnector, error) {
	restConfig := ctrl.GetConfigOrDie()
	// restConfig.QPS = defaultQPSLimit
	// restConfig.QPS = -1 // disable QPS limit, because it causes issues with large clusters
	// restConfig.Burst = defaultBurstLimit
	restConfig.RateLimiter = flowcontrol.NewFakeAlwaysRateLimiter()

	var k8sCache cache.Cache
	var err error
	if cacheOptions != nil {
		k8sCache, err = cache.New(restConfig, *cacheOptions)
		if err != nil {
			panic(err)
		}
		go func() {
			l.Info("starting incluster client cache")
			if err := k8sCache.Start(ctx); err != nil {
				l.Errorf("error starting incluster client cache: %s", err)
				os.Exit(1)
			}
		}()
	}

	clientConfig := rest.CopyConfig(restConfig)
	// Next is the warning logger ctrlclient.New installs when the config sets none.
	clientConfig.WarningHandlerWithContext = CollectingWarningHandler{
		Next: ctrllog.NewKubeAPIWarningLogger(ctrllog.KubeAPIWarningLoggerOptions{}),
	}
	k8sclient, err := ctrlclient.NewWithWatch(clientConfig, getKubernetesClientOptions(k8sCache))
	if err != nil {
		return nil, err
	}
	watchClient, err := ctrlclient.NewWithWatch(clientConfig, ctrlclient.Options{Scheme: CreateScheme()})
	if err != nil {
		return nil, err
	}

	return &Kubernetes{
		k8sClient:   withDryRun(k8sclient),
		watchClient: watchClient,
		l:           l.With("component", "kubernetes"),
		restConfig:  restConfig,
		namespace:   namespace,
	}, nil
}

// CreateScheme creates a new runtime.Scheme.
// It registers all necessary types:
// - standard client-go types
// - Everest CRDs
// - OLM CRDs
// - API extensions.
func CreateScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(everestv1alpha1.AddToScheme(scheme))
	utilruntime.Must(enginefeatureseverestv1alpha1.AddToScheme(scheme))
	utilruntime.Must(olmv1alpha1.AddToScheme(scheme))
	utilruntime.Must(apiextv1.AddToScheme(scheme))
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(extensionsv1.AddToScheme(scheme))
	utilruntime.Must(monitoringv1.AddToScheme(scheme))
	utilruntime.Must(backupv1.AddToScheme(scheme))
	return scheme
}

func getKubernetesClientOptions(cache cache.Cache) ctrlclient.Options {
	var cacheOptions *ctrlclient.CacheOptions
	if cache != nil {
		cacheOptions = &ctrlclient.CacheOptions{
			Reader: cache,
		}
	}

	return ctrlclient.Options{
		Scheme: CreateScheme(),
		Cache:  cacheOptions,
	}
}

// Config returns *rest.Config.
func (k *Kubernetes) Config() *rest.Config {
	return k.restConfig
}

// WithKubernetesClient sets the k8s client.
func (k *Kubernetes) WithKubernetesClient(c ctrlclient.Client) *Kubernetes {
	k.k8sClient = c
	return k
}

// Namespace returns the namespace OpenEverest is installed.
func (k *Kubernetes) Namespace() string {
	return k.namespace
}

// GetEverestID returns the ID of the namespace where everest is deployed.
func (k *Kubernetes) GetEverestID(ctx context.Context) (string, error) {
	namespace, err := k.GetNamespace(ctx, types.NamespacedName{Name: k.Namespace()})
	if err != nil {
		return "", errors.Join(err, fmt.Errorf("can't get namespace='%s'", k.Namespace()))
	}

	if namespace == nil {
		return "", fmt.Errorf("can't get namespace='%s'", k.Namespace())
	}
	return string(namespace.UID), nil
}

//nolint:ireturn // lazily initializes and returns the discovery client interface
func (k *Kubernetes) getDiscoveryClient() discovery.DiscoveryInterface {
	k.discoveryOnce.Do(func() {
		httpClient, err := rest.HTTPClientFor(k.restConfig)
		if err != nil {
			panic(err)
		}

		k.discoveryClient, err = discovery.NewDiscoveryClientForConfigAndClient(k.restConfig, httpClient)
		if err != nil {
			panic(err)
		}
	})
	return k.discoveryClient
}

func mergeNamespacesEnvVar(str1, str2 string) string {
	ns1 := strings.Split(str1, ",")
	ns2 := strings.Split(str2, ",")
	nsMap := make(map[string]struct{})

	for _, ns := range ns1 {
		if ns == "" {
			continue
		}
		nsMap[ns] = struct{}{}
	}

	for _, ns := range ns2 {
		if ns == "" {
			continue
		}
		nsMap[ns] = struct{}{}
	}

	namespaces := make([]string, 0, len(nsMap))
	for ns := range nsMap {
		namespaces = append(namespaces, ns)
	}

	sort.Strings(namespaces)

	return strings.Join(namespaces, ",")
}
