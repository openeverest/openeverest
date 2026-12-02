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

package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"

	"github.com/casbin/casbin/v2"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/agent"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

const pluginErrorKey = "error"

// pluginProxy handles plugin discovery and reverse-proxying.
// It reads Plugin CRs from the Kubernetes API on every request
// so newly created/deleted CRs take effect immediately.
type pluginProxy struct {
	kubeConnector kubernetes.KubernetesConnector
	enforcer      casbin.IEnforcer
	cluster       func(context.Context, string) (kubernetes.KubernetesConnector, error)
	localCluster  string
}

func newPluginProxy(
	ctx context.Context,
	log *zap.SugaredLogger,
	kc kubernetes.KubernetesConnector,
	cluster func(context.Context, string) (kubernetes.KubernetesConnector, error),
	localCluster string,
) (*pluginProxy, error) {
	enf, err := rbac.NewEnforcerWithRefresh(ctx, kc, log)
	if err != nil {
		return nil, err
	}
	return &pluginProxy{
		kubeConnector: kc,
		enforcer:      enf,
		cluster:       cluster,
		localCluster:  localCluster,
	}, nil
}

// canUsePlugin returns true when the caller has the "use" verb on
// "plugin/<name>". Admins that have "*" on "plugins" are also permitted.
func (pp *pluginProxy) canUsePlugin(c echo.Context, name string) (bool, error) {
	user, err := rbac.GetUser(c.Request().Context())
	if err != nil {
		return false, err
	}
	// The RBAC resource for a plugin is "plugin/<name>".
	resource := "plugin/" + name
	for _, sub := range append([]string{user.Subject}, user.Groups...) {
		// Direct "use" grant on the specific plugin.
		if ok, err := pp.enforcer.Enforce(sub, resource, rbac.ActionUse, "*"); err != nil {
			return false, err
		} else if ok {
			return true, nil
		}
		// Wildcard "use" grant (e.g. "plugin/*" → use).
		if ok, err := pp.enforcer.Enforce(sub, "plugin/*", rbac.ActionUse, "*"); err != nil {
			return false, err
		} else if ok {
			return true, nil
		}
		// Admin shortcut: "*" action on "plugins" resource also grants use.
		if ok, err := pp.enforcer.Enforce(sub, rbac.ResourcePlugins, rbac.ActionAll, rbac.ClusterObjectName(c.Param("cluster"), name)); err != nil {
			return false, err
		} else if ok {
			return true, nil
		}
	}
	return false, nil
}

// proxyHandler reverse-proxies unauthenticated bundle-asset requests to a
// plugin's backend (no RBAC) on the /v1/clusters/:cluster/plugins/:name/*
// route.
func (pp *pluginProxy) proxyHandler(c echo.Context) error {
	return pp.doProxy(c)
}

// authedProxyHandler reverse-proxies requests to a plugin's backend with RBAC:
// the caller must have the "use" verb on "plugin/<name>". Served on the
// JWT-protected /v1/clusters/:cluster/plugins/:name group.
func (pp *pluginProxy) authedProxyHandler(c echo.Context) error {
	name := c.Param("name")
	allowed, err := pp.canUsePlugin(c, name)
	if err != nil {
		return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
	}
	if !allowed {
		return echo.NewHTTPError(http.StatusForbidden, "insufficient permissions")
	}
	return pp.doProxy(c)
}

// doProxy performs the actual reverse proxy to a plugin backend.
func (pp *pluginProxy) doProxy(c echo.Context) error {
	name := c.Param("name")

	kubeConnector, err := pp.cluster(c.Request().Context(), c.Param("cluster"))
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{pluginErrorKey: err.Error()})
	}
	plugin, err := kubeConnector.GetPlugin(c.Request().Context(), pluginKey(name))
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{
			pluginErrorKey: "plugin not found: " + name,
		})
	}

	if !plugin.Spec.Enabled {
		return c.JSON(http.StatusNotFound, map[string]string{
			pluginErrorKey: "plugin is disabled: " + name,
		})
	}

	if plugin.Spec.Backend == nil {
		return c.JSON(http.StatusNotFound, map[string]string{
			pluginErrorKey: "plugin has no backend configured: " + name,
		})
	}

	remote := c.Param("cluster") != pp.localCluster
	if remote && plugin.Spec.Backend.ServiceRef != nil {
		return pp.proxyThroughAgent(c, kubeConnector, plugin.Spec.Backend.ServiceRef)
	}

	targetURL, err := pp.resolveBackendURL(plugin.Spec.Backend)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "cannot resolve plugin backend: " + err.Error(),
		})
	}

	target, err := url.Parse(targetURL)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "invalid plugin backend URL",
		})
	}

	// Strip the prefix /v1/clusters/:cluster/plugins/:name from the request
	// path before proxying.
	prefix := path.Join("/v1/clusters", c.Param("cluster"), "plugins", name)
	proxy := &httputil.ReverseProxy{
		Rewrite: func(proxyReq *httputil.ProxyRequest) {
			req := proxyReq.Out
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = strings.TrimPrefix(req.URL.Path, prefix)
			if req.URL.Path == "" {
				req.URL.Path = "/"
			}
			req.Host = target.Host
		},
	}

	proxy.ServeHTTP(c.Response(), c.Request())
	return nil
}

// proxyThroughAgent reaches a plugin Service in a spoke cluster via the
// spoke's agent, which is the only address of that cluster the hub can reach.
func (pp *pluginProxy) proxyThroughAgent(
	c echo.Context,
	kubeConnector kubernetes.KubernetesConnector,
	ref *pluginv1alpha1.PluginBackendServiceRef,
) error {
	if ref.Namespace == "" || ref.Name == "" || ref.Port == 0 {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "cannot resolve plugin backend: serviceRef is missing namespace, name, or port",
		})
	}
	restConfig := kubeConnector.Config()
	agentURL, err := url.Parse(restConfig.Host)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "invalid agent URL",
		})
	}
	transport, err := rest.TransportFor(restConfig)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "cannot connect to agent: " + err.Error(),
		})
	}

	prefix := path.Join("/v1/clusters", c.Param("cluster"), "plugins", c.Param("name"))
	servicePath := agent.ServicePath(ref.Namespace, ref.Name, ref.Port)
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(proxyReq *httputil.ProxyRequest) {
			req := proxyReq.Out
			req.URL.Scheme = agentURL.Scheme
			req.URL.Host = agentURL.Host
			req.URL.Path = servicePath + strings.TrimPrefix(req.URL.Path, prefix)
			req.URL.RawPath = ""
			req.Host = agentURL.Host
			// The transport authenticates to the agent with its own token only when
			// Authorization is empty, so the user's token travels in a separate header.
			if userAuth := proxyReq.In.Header.Get("Authorization"); userAuth != "" {
				req.Header.Set(agent.UserAuthorizationHeader, userAuth)
			}
			req.Header.Del("Authorization")
		},
	}
	proxy.ServeHTTP(c.Response(), c.Request())
	return nil
}

// resolveBackendURL returns the base URL for the plugin backend.
// Priority: ServiceRef > ExternalURL.
func (pp *pluginProxy) resolveBackendURL(
	backend *pluginv1alpha1.PluginBackend,
) (string, error) {
	if backend.ServiceRef != nil {
		ref := backend.ServiceRef
		if ref.Namespace == "" || ref.Name == "" || ref.Port == 0 {
			return "", fmt.Errorf("serviceRef is missing namespace, name, or port")
		}
		// Standard in-cluster DNS: <name>.<namespace>.svc.cluster.local
		u := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", ref.Name, ref.Namespace, ref.Port)
		return u, nil
	}
	if backend.ExternalURL != "" {
		return backend.ExternalURL, nil
	}
	return "", fmt.Errorf("backend has neither serviceRef nor externalUrl")
}

func pluginKey(name string) ctrlclient.ObjectKey {
	return ctrlclient.ObjectKey{Name: name}
}
