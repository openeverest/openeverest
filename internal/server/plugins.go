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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// pluginProxy handles plugin discovery and reverse-proxying.
// It reads Plugin CRs from the Kubernetes API on every request
// so newly created/deleted CRs take effect immediately.
type pluginProxy struct {
	kubeConnector kubernetes.KubernetesConnector
	enforcer      casbin.IEnforcer
	log           *zap.SugaredLogger
}

func newPluginProxy(ctx context.Context, log *zap.SugaredLogger, kc kubernetes.KubernetesConnector) (*pluginProxy, error) {
	enf, err := rbac.NewEnforcerWithRefresh(ctx, kc, log)
	if err != nil {
		return nil, err
	}
	return &pluginProxy{kubeConnector: kc, enforcer: enf, log: log}, nil
}

func (pp *pluginProxy) canUsePlugin(c echo.Context, name string) (bool, error) {
	user, err := rbac.GetUser(c.Request().Context())
	if err != nil {
		return false, err
	}
	for _, sub := range append([]string{user.Subject}, user.Groups...) {
		if ok, err := pp.enforcer.Enforce(sub, rbac.ResourcePlugins, rbac.ActionUse, rbac.ClusterObjectName(c.Param("cluster"), name)); err != nil {
			return false, err
		} else if ok {
			return true, nil
		}
	}
	return false, nil
}

func (pp *pluginProxy) authedProxyHandler(c echo.Context) error {
	name := c.Param("name")
	allowed, err := pp.canUsePlugin(c, name)
	if err != nil {
		pp.log.Errorw("plugin authorization failed", "plugin", name, "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "plugin authorization failed")
	}
	if !allowed {
		return echo.NewHTTPError(http.StatusForbidden, "insufficient permissions")
	}
	return pp.doProxy(c)
}

func (pp *pluginProxy) backend(c echo.Context) (*pluginv1alpha1.Plugin, *url.URL, error) {
	name := c.Param("name")
	plugin, err := pp.kubeConnector.GetPlugin(c.Request().Context(), pluginKey(name))
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return nil, nil, echo.NewHTTPError(http.StatusNotFound, "plugin not found")
		}
		pp.log.Errorw("failed to get plugin", "plugin", name, "error", err)
		return nil, nil, echo.NewHTTPError(http.StatusInternalServerError, "failed to get plugin")
	}
	if !plugin.Spec.Enabled || plugin.Spec.Backend == nil {
		return nil, nil, echo.NewHTTPError(http.StatusNotFound, "plugin backend not available")
	}
	if plugin.Spec.Backend.CredentialsSecretRef != nil {
		pp.log.Errorw("plugin backend credentials are unsupported: InstalledExtension is cluster-scoped", "plugin", name)
		return nil, nil, echo.NewHTTPError(http.StatusServiceUnavailable, "plugin backend credentials are not supported")
	}
	targetURL, err := pp.resolveBackendURL(plugin.Spec.Backend)
	if err != nil {
		pp.log.Errorw("cannot resolve plugin backend", "plugin", name, "error", err)
		return nil, nil, echo.NewHTTPError(http.StatusInternalServerError, "cannot resolve plugin backend")
	}
	target, err := url.Parse(targetURL)
	if err != nil || target.Host == "" || target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
		pp.log.Errorw("invalid plugin backend URL", "plugin", name)
		return nil, nil, echo.NewHTTPError(http.StatusInternalServerError, "invalid plugin backend URL")
	}
	return plugin, target, nil
}

// bundleHandler fetches only the declared bundle, without forwarding the
// browser's request or the backend's response headers.
func (pp *pluginProxy) bundleHandler(c echo.Context) error {
	plugin, target, err := pp.backend(c)
	if err != nil {
		return err
	}
	if plugin.Spec.Frontend == nil {
		return echo.NewHTTPError(http.StatusNotFound, "plugin frontend not available")
	}
	bundlePath := plugin.Spec.Frontend.BundlePath
	if bundlePath == "" {
		bundlePath = "/main.js"
	}
	if !strings.HasPrefix(bundlePath, "/") || path.Clean(bundlePath) != bundlePath || strings.ContainsAny(bundlePath, "?#%\\") {
		pp.log.Errorw("invalid plugin bundle path", "plugin", plugin.Name)
		return echo.NewHTTPError(http.StatusInternalServerError, "invalid plugin bundle path")
	}
	target.Path, target.RawPath, target.RawQuery, target.Fragment = bundlePath, "", "", ""
	req, err := http.NewRequestWithContext(c.Request().Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError, "invalid plugin bundle URL")
	}
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		pp.log.Errorw("failed to fetch plugin bundle", "plugin", plugin.Name, "error", err)
		return echo.NewHTTPError(http.StatusBadGateway, "failed to fetch plugin bundle")
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return echo.NewHTTPError(http.StatusBadGateway, "failed to fetch plugin bundle")
	}
	const maxBundleSize = 32 << 20
	bundle, err := io.ReadAll(io.LimitReader(resp.Body, maxBundleSize+1))
	if err != nil || len(bundle) > maxBundleSize {
		pp.log.Errorw("failed to read plugin bundle", "plugin", plugin.Name, "error", err, "size", len(bundle))
		return echo.NewHTTPError(http.StatusBadGateway, "failed to read plugin bundle")
	}
	c.Response().Header().Set("X-Content-Type-Options", "nosniff")
	return c.Blob(http.StatusOK, "text/javascript; charset=utf-8", bundle)
}

// doProxy performs the actual reverse proxy to a plugin backend.
func (pp *pluginProxy) doProxy(c echo.Context) error {
	_, target, err := pp.backend(c)
	if err != nil {
		return err
	}
	// Strip the prefix /v1/clusters/:cluster/plugins/:name from the request
	// path before proxying.
	prefix := path.Join("/v1/clusters", c.Param("cluster"), "plugins", c.Param("name"))
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			req := pr.Out
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = strings.TrimPrefix(req.URL.Path, prefix)
			if req.URL.Path == "" {
				req.URL.Path = "/"
			}
			req.URL.RawPath = ""
			req.Host = target.Host
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			pr.SetXForwarded()
		},
	}

	proxy.ServeHTTP(c.Response(), c.Request())
	return nil
}

// resolveBackendURL returns the base URL for the plugin backend.
// Priority: ServiceRef > ExternalURL.
func (pp *pluginProxy) resolveBackendURL(backend *pluginv1alpha1.PluginBackend) (string, error) {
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
	return "", errors.New("backend has neither serviceRef nor externalUrl")
}

func pluginKey(name string) ctrlclient.ObjectKey {
	return ctrlclient.ObjectKey{Name: name}
}
