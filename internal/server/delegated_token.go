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
	"net/http"
	"slices"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/openeverest/openeverest/api/v2/contract"
	pluginv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// delegatedTokenHeader carries the delegated user token the plugin proxy mints
// for each request it forwards to a plugin backend (spec 003 §10.2).
const delegatedTokenHeader = contract.DelegatedTokenHeader

// delegatedTokenMiddleware resolves the authenticated principal. It runs
// after the JWT and blocklist middleware, so the token is already verified.
// A delegated token must be issued for the API and name an existing, enabled
// Plugin with the same UID; its groups are unsealed and the Plugin's current
// delegated permissions are stored in the request context. A workload token
// must be issued for the API and name an existing, enabled Plugin with the
// same UID whose workload still runs as the token's ServiceAccount; that
// Plugin's current workload permissions are stored in the request context.
// Either plugin token may call only the routes of pluginTokenRoutes, never
// account, credential or policy management. User tokens may not use
// reserved non-human subjects or groups.
func delegatedTokenMiddleware(l *zap.SugaredLogger, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector, basePath string) echo.MiddlewareFunc {
	pluginRoutes := pluginTokenRoutes(basePath)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ctx := c.Request().Context()
			token, err := common.ExtractToken(ctx)
			if err != nil {
				return next(c)
			}
			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				return next(c)
			}
			kind, err := plugintoken.PrincipalTypeOf(token)
			if err != nil {
				l.Infow("token principal rejected", "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			}
			if kind != "" && !pluginRoutes[c.Path()] {
				l.Infow("plugin token refused on an endpoint it may not call", "type", kind, "path", c.Request().URL.Path)
				return errPluginTokenNotEligible
			}
			ctx, err = admitPluginToken(ctx, tokens, kc, kind, claims)
			switch {
			case isPluginTokenRejection(err):
				l.Infow("plugin token rejected", "type", kind, "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			case err != nil:
				l.Errorw("cannot admit plugin token", "type", kind, "error", err)
				return err
			}
			c.SetRequest(c.Request().WithContext(ctx))
			if _, err := rbac.GetUser(ctx); err != nil {
				l.Infow("token principal rejected", "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			}
			return next(c)
		}
	}
}

// pluginTokenRoutes returns the routes a plugin token may call: those of the
// resource API, which the RBAC handler authorizes per resource, /version and
// /settings, and those that tell a plugin what its own token may do. /whoami
// is not one of them: it shows a user's groups and roles, which plugins never
// learn. Any other route, such as a future account, credential or policy
// management endpoint, refuses plugin tokens until it is added here.
func pluginTokenRoutes(basePath string) map[string]bool {
	routes := make(map[string]bool)
	for path := range rbac.GetResourcePathMap(basePath) {
		routes[path] = true
	}
	for _, path := range []string{"/version", "/settings", "/self-access-reviews", "/authorization/revision"} {
		routes[basePath+path] = true
	}
	return routes
}

var (
	errInvalidDelegatedToken  = echo.NewHTTPError(http.StatusUnauthorized, "Invalid token")
	errPluginTokenNotEligible = echo.NewHTTPError(http.StatusForbidden, "Plugin tokens may not call this endpoint")
	errDelegatedTokenRejected = errors.New("delegated user token rejected")
)

// admitPluginToken checks a token of kind, a plugintoken principal type,
// against its Plugin as it is now, and returns ctx with what the Plugin
// declares for it. A user token, which has no kind, needs no admission. See
// isPluginTokenRejection for the errors.
func admitPluginToken(ctx context.Context, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector, kind string, claims jwt.MapClaims) (context.Context, error) {
	switch kind {
	case plugintoken.PrincipalTypeDelegated:
		delegation, err := admitDelegatedToken(ctx, tokens, kc, claims)
		if err != nil {
			return ctx, err
		}
		return rbac.WithDelegation(ctx, delegation), nil
	case plugintoken.PrincipalTypePlugin:
		workload, err := admitWorkloadToken(ctx, kc, claims)
		if err != nil {
			return ctx, err
		}
		return rbac.WithWorkload(ctx, workload), nil
	}
	return ctx, nil
}

// isPluginTokenRejection reports whether err says that a plugin token is not
// valid, rather than that it could not be checked.
func isPluginTokenRejection(err error) bool {
	return errors.Is(err, errDelegatedTokenRejected) || errors.Is(err, errWorkloadTokenRejected)
}

// admitDelegatedToken verifies a delegated user token's live Plugin binding
// and returns the groups and permissions the RBAC handler uses. A rejection
// wraps errDelegatedTokenRejected.
func admitDelegatedToken(ctx context.Context, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector, claims jwt.MapClaims) (rbac.Delegation, error) {
	actor, isDelegated := plugintoken.DelegatedActor(claims)
	if !isDelegated {
		return rbac.Delegation{}, fmt.Errorf("%w: invalid actor", errDelegatedTokenRejected)
	}
	if aud, err := claims.GetAudience(); err != nil || !slices.Contains(aud, session.APIAudience) {
		return rbac.Delegation{}, fmt.Errorf("%w: not issued for the API", errDelegatedTokenRejected)
	}
	if actor.Cluster != common.LocalClusterName {
		return rbac.Delegation{}, fmt.Errorf("%w: plugin cluster %q is not served", errDelegatedTokenRejected, actor.Cluster)
	}
	plugin, err := kc.GetPlugin(ctx, pluginKey(actor.Name))
	switch {
	case k8serrors.IsNotFound(err):
		return rbac.Delegation{}, fmt.Errorf("%w: plugin %q not found", errDelegatedTokenRejected, actor.Name)
	case err != nil:
		return rbac.Delegation{}, fmt.Errorf("get plugin %q: %w", actor.Name, err)
	case string(plugin.UID) != actor.UID:
		return rbac.Delegation{}, fmt.Errorf("%w: plugin %q was replaced", errDelegatedTokenRejected, actor.Name)
	case !plugin.Spec.IsEnabled():
		return rbac.Delegation{}, fmt.Errorf("%w: plugin %q is disabled", errDelegatedTokenRejected, actor.Name)
	}
	groups, err := tokens.UnsealGroups(claims)
	if err != nil {
		return rbac.Delegation{}, fmt.Errorf("%w: %w", errDelegatedTokenRejected, err)
	}
	return rbac.Delegation{Groups: groups, Permissions: delegatedPermissions(plugin)}, nil
}

// delegatedPermissions returns the API permissions a plugin declares for
// delegated user tokens.
func delegatedPermissions(plugin *pluginv1alpha1.Plugin) []plugintoken.Permission {
	if plugin.Spec.Access == nil || plugin.Spec.Access.Delegated == nil {
		return nil
	}
	declared := plugin.Spec.Access.Delegated.Permissions
	permissions := make([]plugintoken.Permission, 0, len(declared))
	for _, p := range declared {
		permissions = append(permissions, plugintoken.Permission{Verb: p.Verb, Resource: p.Resource})
	}
	return permissions
}

// admitWorkloadToken checks a plugin workload token against its Plugin as it
// is now, and returns the workload the RBAC handler authorizes: the Plugin
// and its current workload permissions. A rejection wraps
// errWorkloadTokenRejected. The token's pod and ServiceAccount were checked
// when it was issued; replacing them takes a new exchange, and a token
// already issued lasts at most plugintoken.WorkloadTTL.
func admitWorkloadToken(ctx context.Context, kc kubernetes.KubernetesConnector, claims jwt.MapClaims) (rbac.Workload, error) {
	ref, binding, ok := plugintoken.WorkloadPrincipal(claims)
	if !ok {
		return rbac.Workload{}, rejectWorkloadToken("invalid plugin principal")
	}
	if aud, err := claims.GetAudience(); err != nil || !slices.Contains(aud, session.APIAudience) {
		return rbac.Workload{}, rejectWorkloadToken("not issued for the API")
	}
	if ref.Cluster != common.LocalClusterName {
		return rbac.Workload{}, rejectWorkloadToken("plugin cluster %q is not served", ref.Cluster)
	}
	plugin, err := kc.GetPlugin(ctx, pluginKey(ref.Name))
	switch {
	case k8serrors.IsNotFound(err):
		return rbac.Workload{}, rejectWorkloadToken("plugin %q not found", ref.Name)
	case err != nil:
		return rbac.Workload{}, fmt.Errorf("get plugin %q: %w", ref.Name, err)
	case string(plugin.UID) != ref.UID:
		return rbac.Workload{}, rejectWorkloadToken("plugin %q was replaced", ref.Name)
	case !plugin.Spec.IsEnabled():
		return rbac.Workload{}, rejectWorkloadToken("plugin %q is disabled", ref.Name)
	case !plugin.DeletionTimestamp.IsZero():
		return rbac.Workload{}, rejectWorkloadToken("plugin %q is being deleted", ref.Name)
	case !namesServiceAccount(plugin, binding.Namespace, binding.ServiceAccount):
		return rbac.Workload{}, rejectWorkloadToken("plugin %q no longer runs its workload as ServiceAccount %s/%s", ref.Name, binding.Namespace, binding.ServiceAccount)
	}
	return rbac.Workload{Plugin: ref, Permissions: workloadPermissions(plugin)}, nil
}

// workloadPermissions returns the API permissions a plugin declares for its
// workload, never its delegated ones.
func workloadPermissions(plugin *pluginv1alpha1.Plugin) []plugintoken.Permission {
	if plugin.Spec.Access == nil || plugin.Spec.Access.Workload == nil {
		return nil
	}
	declared := plugin.Spec.Access.Workload.Permissions
	permissions := make([]plugintoken.Permission, 0, len(declared))
	for _, p := range declared {
		permissions = append(permissions, plugintoken.Permission{Verb: p.Verb, Resource: p.Resource})
	}
	return permissions
}
