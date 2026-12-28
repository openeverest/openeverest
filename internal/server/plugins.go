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
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/api/v2/contract"
	pluginv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
)

// pluginProxyPath is the route every request to a plugin's backend goes
// through. It is hand-registered rather than generated because the wildcard
// sub-path spans multiple segments (the generators would collapse {path} into
// echo's single-segment :path). Discovery endpoints (list and context) go
// through the generated OpenAPI + RBAC chain instead.
const pluginProxyPath = "/v1/clusters/:cluster/plugins/:name"

// pluginContextKey carries the Plugin that declaredAssetOr already read to
// authedProxyHandler, so a request does not read it from the API server twice.
const pluginContextKey = "everest.plugin"

// pluginErrorKey is the JSON field the plugin proxy reports its own errors in.
const pluginErrorKey = "error"

var errUnauthenticated = errors.New("unauthenticated")

// pluginProxy handles plugin discovery and reverse-proxying.
// It reads Plugin CRs from the Kubernetes API on every request
// so newly created/deleted CRs take effect immediately.
type pluginProxy struct {
	kubeConnector kubernetes.KubernetesConnector
	authorizer    rbac.Authorizer
	tokens        *plugintoken.Service
}

// registerPluginProxyRoutes wires the plugin proxy. Every method, GET
// included, goes through authMW and needs plugins:use on {cluster}/{name}.
// The one exception is a GET or HEAD for one of the plugin's declared static
// assets (its frontend bundle and icons): the UI loads those with import()
// and <img>, which cannot carry a bearer token, and their contents are public
// by declaration (spec 013 §4.2).
func registerPluginProxyRoutes(e *echo.Echo, pp *pluginProxy, authMW ...echo.MiddlewareFunc) {
	authed := echo.HandlerFunc(pp.authedProxyHandler)
	for _, mw := range slices.Backward(authMW) {
		authed = mw(authed)
	}
	e.Any(pluginProxyPath, servedClusterOnly(canonicalPluginOnly(authed)))
	e.Any(pluginProxyPath+"/*", servedClusterOnly(canonicalPluginOnly(pp.declaredAssetOr(authed))))
}

// canonicalPluginOnly answers 404 for a plugin name that is not canonical
// (spec 003 §7.1). The CRD refuses such names, but one stored before it did
// must not be reached, nor authorised against an RBAC object built from it.
func canonicalPluginOnly(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if !pluginv1alpha1.IsValidPluginName(c.Param("name")) {
			return c.JSON(http.StatusNotFound, map[string]string{
				pluginErrorKey: "plugin not found: " + c.Param("name"),
			})
		}
		return next(c)
	}
}

// servedClusterOnly answers 404 for any cluster but the one this server
// serves. Every plugin request reaches the same backend whatever its
// {cluster}, so a request naming another cluster, or this one spelled
// differently ("%6Dain"), must not be authorised against that cluster's
// policy.
func servedClusterOnly(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if c.Param("cluster") != k8shandler.ServedClusterName {
			return echo.NewHTTPError(http.StatusNotFound, "cluster not found")
		}
		return next(c)
	}
}

// declaredAssetOr serves a GET or HEAD for one of the plugin's declared
// static assets without authentication, and hands every other request to
// authed. A request it cannot match, for a plugin that does not exist
// included, goes to authed and gets 401. It looks the plugin up before
// authenticating, so a public 200 on an asset does show that the plugin is
// installed; its declared assets are public anyway.
func (pp *pluginProxy) declaredAssetOr(authed echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		req := c.Request()
		// The UI requests assets by their plain URLs; an escaped path is
		// never one of them, and comparing it decoded could forward a
		// different path than the one that matched.
		if (req.Method != http.MethodGet && req.Method != http.MethodHead) || req.URL.RawPath != "" {
			return authed(c)
		}
		plugin, err := pp.kubeConnector.GetPlugin(req.Context(), pluginKey(c.Param("name")))
		if err != nil {
			return authed(c)
		}
		c.Set(pluginContextKey, plugin)
		if !plugin.Spec.IsEnabled() || plugin.Spec.Backend == nil {
			return authed(c)
		}
		target, err := pluginBackendURL(plugin.Spec.Backend)
		if err != nil {
			return authed(c)
		}
		if !slices.Contains(declaredAssetURLs(c.Param("cluster"), plugin), req.URL.Path) {
			return authed(c)
		}
		if req.Header.Get("Upgrade") != "" {
			return authed(c)
		}
		// An asset is a fixed file: nothing in the query or a body is meant
		// for the backend, so an unauthenticated caller does not get to send
		// either.
		req.URL.RawQuery = ""
		req.Body = http.NoBody
		req.ContentLength = 0
		return pp.doProxy(c, target, "")
	}
}

// declaredAssetURLs returns the URLs of the static assets a plugin declares,
// exactly as ListPlugins advertises them to the UI: its frontend bundle and
// those of its icons served through the plugin proxy.
func declaredAssetURLs(cluster string, plugin *pluginv1alpha1.Plugin) []string {
	icons := []string{plugin.Spec.Icon}
	if fe := plugin.Spec.Frontend; fe != nil {
		for _, ep := range fe.ExtensionPoints {
			icons = append(icons, ep.Icon)
		}
	}

	proxied := k8shandler.PluginBasePath(cluster, plugin.Name) + "/"
	urls := []string{k8shandler.PluginBundleURL(cluster, plugin)}
	for _, icon := range icons {
		if u := k8shandler.ResolvePluginAssetPath(cluster, plugin.Name, icon); strings.HasPrefix(u, proxied) {
			urls = append(urls, u)
		}
	}
	return urls
}

// authedProxyHandler reverse-proxies a request to a plugin's backend once the
// caller is authenticated and holds plugins:use on {cluster}/{name}. It
// checks the permission before it looks the plugin up itself, so a caller
// without it gets 403 whether or not the plugin exists.
func (pp *pluginProxy) authedProxyHandler(c echo.Context) error {
	allowed, err := pp.canUsePlugin(c)
	if errors.Is(err, errUnauthenticated) {
		return echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
	}
	if err != nil {
		return err
	}
	if !allowed {
		return echo.NewHTTPError(http.StatusForbidden, "insufficient permissions")
	}

	name := c.Param("name")
	plugin, ok := c.Get(pluginContextKey).(*pluginv1alpha1.Plugin)
	if !ok {
		plugin, err = pp.kubeConnector.GetPlugin(c.Request().Context(), pluginKey(name))
		if err != nil {
			return c.JSON(http.StatusNotFound, map[string]string{
				pluginErrorKey: "plugin not found: " + name,
			})
		}
	}
	if !plugin.Spec.IsEnabled() {
		return c.JSON(http.StatusNotFound, map[string]string{
			pluginErrorKey: "plugin is disabled: " + name,
		})
	}
	if plugin.Spec.Backend == nil {
		return c.JSON(http.StatusNotFound, map[string]string{
			pluginErrorKey: "plugin has no backend configured: " + name,
		})
	}
	target, err := pluginBackendURL(plugin.Spec.Backend)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			pluginErrorKey: "cannot resolve plugin backend: " + err.Error(),
		})
	}
	delegatedToken, err := pp.mintDelegatedToken(c, plugin)
	if err != nil {
		return err
	}
	return pp.doProxy(c, target, delegatedToken)
}

// canUsePlugin reports whether the caller, or one of its groups, holds
// plugins:use on {cluster}/{name}.
func (pp *pluginProxy) canUsePlugin(c echo.Context) (bool, error) {
	token, err := common.ExtractToken(c.Request().Context())
	if err != nil {
		return false, errors.Join(errUnauthenticated, err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return false, errUnauthenticated
	}
	// Plugin credentials are for API calls, never for reaching another
	// plugin through the proxy (spec 005 §4.12).
	kind, err := plugintoken.PrincipalType(claims)
	if err != nil {
		return false, errors.Join(errUnauthenticated, err)
	}
	if kind != "" {
		return false, nil
	}
	user, err := rbac.GetUser(c.Request().Context())
	if err != nil {
		return false, errors.Join(errUnauthenticated, err)
	}

	d, err := pp.authorizer.Decide(c.Request().Context(), user, rbac.Request{
		Resource: rbac.ResourcePlugins,
		Action:   rbac.ActionUse,
		Object:   rbac.ClusterObjectName(c.Param("cluster"), c.Param("name")),
	})
	if err != nil {
		return false, fmt.Errorf("enforce error: %w", err)
	}
	return d.Allowed, nil
}

// doProxy reverse-proxies the request to the plugin's backend. The caller's
// Authorization header and cookies never reach the backend: they are
// credentials for Everest, not for the plugin, and an externalUrl backend sits
// outside the cluster (spec 013 §4.8). Nor do the forwarding headers the
// caller sent (Forwarded, X-Forwarded-*, X-Real-IP): the backend gets the
// client address and scheme Everest resolved through its trusted proxies, not
// ones the caller claims. The backend cannot set cookies either: its
// responses are served from the Everest origin, where a cookie would reach
// every Everest endpoint. Nor can it send any header reserved to core
// (contract.IsReservedHeader), such as OpenEverest-Authz-Revision: a plugin
// must not make clients revalidate their access decisions, and a proxied
// response carries none of the server's either (spec 013 §4.10).
//
// The backend path is the part of the request path after the plugin's base,
// exactly as the caller escaped it, joined to the backend URL's own path.
//
// The user's identity travels in OpenEverest-Delegated-Token as the delegated
// user token, when there is one (spec 003 §10.2). Every reserved header the
// caller sent is always dropped first, under its OpenEverest name or a
// former Everest one such as X-Everest-User, so a backend that still reads
// an old name never trusts a value the proxy did not mint.
func (pp *pluginProxy) doProxy(c echo.Context, target *url.URL, delegatedToken string) error {
	rawSub := "/" + c.Param("*")
	sub, err := url.PathUnescape(rawSub)
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid path")
	}
	clientIP := c.RealIP()
	scheme := c.Scheme()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Path = sub
			out.URL.RawPath = rawSub
			pr.SetURL(target)
			for name := range out.Header {
				if strings.HasPrefix(name, "X-Forwarded-") {
					out.Header.Del(name)
				}
			}
			out.Header.Del("X-Real-IP")
			out.Header.Del("Authorization")
			out.Header.Del("Cookie")
			deleteReservedHeaders(out.Header)
			if delegatedToken != "" {
				out.Header.Set(delegatedTokenHeader, delegatedToken) //nolint:canonicalheader // the contract spells it OpenEverest-; Set canonicalizes it
			}
			pr.SetXForwarded()
			// SetXForwarded names the immediate peer and its scheme, which
			// behind an ingress are the load balancer's. Echo resolves the
			// client's through the trusted-proxy configuration instead.
			out.Header.Set("X-Forwarded-For", clientIP)
			out.Header.Set("X-Forwarded-Proto", scheme)
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			deleteReservedHeaders(resp.Header)
			return nil
		},
	}

	c.Response().Header().Del(authzRevisionHeader)
	proxy.ServeHTTP(c.Response(), c.Request())
	return nil
}

// deleteReservedHeaders deletes from h every header reserved to core, in any
// case: those only the proxy or the server may set.
func deleteReservedHeaders(h http.Header) {
	for name := range h {
		if contract.IsReservedHeader(name) {
			delete(h, name)
		}
	}
}

// mintDelegatedToken mints the delegated user token for the authenticated
// caller of c and the Plugin named by the route.
func (pp *pluginProxy) mintDelegatedToken(c echo.Context, plugin *pluginv1alpha1.Plugin) (string, error) {
	token, err := common.ExtractToken(c.Request().Context())
	if err != nil {
		return "", echo.NewHTTPError(http.StatusUnauthorized, "unauthorized")
	}
	delegated, err := pp.tokens.MintDelegated(token, plugintoken.PluginRef{
		Cluster: common.LocalClusterName,
		Name:    plugin.Name,
		UID:     string(plugin.UID),
	})
	if err != nil {
		return "", fmt.Errorf("mint delegated user token: %w", err)
	}
	return delegated, nil
}

// pluginBackendURL returns the base URL of the plugin's backend. The CRD
// admits exactly one of ServiceRef and ExternalURL, and only an https
// ExternalURL; a Plugin stored before it did may set both, and ServiceRef
// wins.
func pluginBackendURL(backend *pluginv1alpha1.PluginBackend) (*url.URL, error) {
	var raw string
	switch {
	case backend.ServiceRef != nil:
		ref := backend.ServiceRef
		if ref.Namespace == "" || ref.Name == "" || ref.Port == 0 {
			return nil, errors.New("serviceRef is missing namespace, name, or port")
		}
		// Standard in-cluster DNS: <name>.<namespace>.svc.cluster.local
		raw = fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", ref.Name, ref.Namespace, ref.Port)
	case backend.ExternalURL != "":
		raw = backend.ExternalURL
	default:
		return nil, errors.New("backend has neither serviceRef nor externalUrl")
	}

	target, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid backend URL")
	}
	if target.Scheme != "http" && target.Scheme != "https" {
		return nil, errors.New("backend URL scheme must be http or https")
	}
	if target.Host == "" {
		return nil, errors.New("backend URL has no host")
	}
	if target.User != nil {
		return nil, errors.New("backend URL must not carry user info")
	}
	return target, nil
}

func pluginKey(name string) ctrlclient.ObjectKey {
	return ctrlclient.ObjectKey{Name: name}
}
