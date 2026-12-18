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

// Package kube builds the Kubernetes client everest-v1-to-v2 uses, and reads
// objects as unstructured.
//
// v1 and Percona objects are read as unstructured, so that the tool depends
// neither on the v1 operator module nor on any Percona operator's.
package kube

import (
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The tool lists every DatabaseCluster and Percona custom resource of an
// installation, so it allows more requests than client-go's default 5/s.
const (
	clientQPS   = 50
	clientBurst = 100
)

// Options select the cluster to talk to.
type Options struct {
	// Kubeconfig is the path to the kubeconfig file. When empty, the
	// KUBECONFIG environment variable and then ~/.kube/config are used, and
	// failing those the in-cluster configuration.
	Kubeconfig string
	// Context is the kubeconfig context. When empty, the kubeconfig's
	// current context is used.
	Context string
}

func (o Options) clientConfig() clientcmd.ClientConfig { //nolint:ireturn // clientcmd builds only this interface.
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if o.Kubeconfig != "" {
		rules.ExplicitPath = o.Kubeconfig
	}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		rules, &clientcmd.ConfigOverrides{CurrentContext: o.Context},
	)
}

// CurrentContext returns the name of the kubeconfig context o selects: the
// Context option if set, otherwise the kubeconfig's current context. It
// returns "" when there is no kubeconfig.
func CurrentContext(o Options) (string, error) {
	if o.Context != "" {
		return o.Context, nil
	}
	raw, err := o.clientConfig().RawConfig()
	if err != nil {
		return "", fmt.Errorf("load kubeconfig: %w", err)
	}
	return raw.CurrentContext, nil
}

// RESTConfig returns the configuration of the cluster o selects.
func RESTConfig(o Options) (*rest.Config, error) {
	cfg, err := o.clientConfig().ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	cfg.QPS, cfg.Burst = clientQPS, clientBurst
	return cfg, nil
}

// NewScheme returns the scheme of the tool's client: the built-in
// Kubernetes types. Everything else is read as unstructured.
func NewScheme() (*runtime.Scheme, error) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		return nil, fmt.Errorf("add Kubernetes types to scheme: %w", err)
	}
	return s, nil
}

// NewClient returns a client of the cluster o selects.
//
//nolint:ireturn // controller-runtime's clients are client.Client.
func NewClient(o Options) (client.Client, error) {
	cfg, err := RESTConfig(o)
	if err != nil {
		return nil, err
	}
	s, err := NewScheme()
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: s})
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes client: %w", err)
	}
	return c, nil
}
