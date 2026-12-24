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

// Package helmx installs, upgrades and uninstalls Helm releases with the
// Helm SDK, over the tool's REST configuration, so that its requests go
// through the same transport as the rest of the tool's: logged, and
// counted for fault injection.
//
// It installs only from local chart archives or charts already loaded,
// never from the network, recovers releases an interrupted run left
// pending, and never touches a v1 release but through the record lookup.
package helmx

import (
	"fmt"
	"sync"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/kube"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Client runs Helm actions against the cluster of a REST configuration.
type Client struct {
	cfg  *rest.Config
	log  func(format string, v ...any)
	kube kubernetes.Interface

	once  sync.Once
	dc    discovery.CachedDiscoveryInterface
	dcErr error
}

// New returns a client of the cluster cfg selects. log receives Helm's
// debug log; nil discards it.
func New(cfg *rest.Config, log func(format string, v ...any)) (*Client, error) {
	if log == nil {
		log = func(string, ...any) {}
	}
	kc, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create Kubernetes client: %w", err)
	}
	return &Client{cfg: cfg, log: log, kube: kc}, nil
}

// actionConfig returns Helm's configuration for releases in namespace.
func (c *Client) actionConfig(namespace string) (*action.Configuration, error) {
	cfg := &action.Configuration{}
	getter := &restClientGetter{c: c, namespace: namespace}
	if err := cfg.Init(getter, namespace, "secret", c.log); err != nil {
		return nil, fmt.Errorf("initialize Helm: %w", err)
	}
	if kc, ok := cfg.KubeClient.(*kube.Client); ok {
		kc.Namespace = namespace
	}
	return cfg, nil
}

func (c *Client) discovery() (discovery.CachedDiscoveryInterface, error) { //nolint:ireturn // the interface Helm asks for.
	c.once.Do(func() {
		dc, err := discovery.NewDiscoveryClientForConfig(c.cfg)
		if err != nil {
			c.dcErr = fmt.Errorf("create discovery client: %w", err)
			return
		}
		c.dc = memory.NewMemCacheClient(dc)
	})
	return c.dc, c.dcErr
}

// invalidate drops the discovery cache, so that each action sees the
// kinds the cluster serves now, e.g. CRDs applied since.
func (c *Client) invalidate() {
	if dc, err := c.discovery(); err == nil {
		dc.Invalidate()
	}
}

// restClientGetter is the genericclioptions.RESTClientGetter Helm needs,
// over the client's REST configuration rather than a kubeconfig.
type restClientGetter struct {
	c         *Client
	namespace string
}

var _ genericclioptions.RESTClientGetter = (*restClientGetter)(nil)

func (g *restClientGetter) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(g.c.cfg), nil
}

func (g *restClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) { //nolint:ireturn // the interface Helm asks for.
	return g.c.discovery()
}

func (g *restClientGetter) ToRESTMapper() (meta.RESTMapper, error) { //nolint:ireturn // the interface Helm asks for.
	dc, err := g.c.discovery()
	if err != nil {
		return nil, err
	}
	m := restmapper.NewDeferredDiscoveryRESTMapper(dc)
	return restmapper.NewShortcutExpander(m, dc, nil), nil
}

func (g *restClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig { //nolint:ireturn // the interface Helm asks for.
	return clientcmd.NewDefaultClientConfig(*clientcmdapi.NewConfig(), &clientcmd.ConfigOverrides{
		Context: clientcmdapi.Context{Namespace: g.namespace},
	})
}
