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

	pluginv1alpha1 "github.com/openeverest/openeverest/v2/api/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// delegatedUserHeader carries the delegated user token the plugin proxy mints
// for each request it forwards to a plugin backend (spec 003 §10.2).
const delegatedUserHeader = "X-Everest-User"

// delegatedTokenMiddleware resolves the authenticated principal. It runs
// after the JWT and blocklist middleware, so the token is already verified.
// A delegated token must be issued for the API and name an existing, enabled
// Plugin with the same UID; its groups are unsealed and the Plugin's current
// delegated permissions are stored in the request context. User tokens may
// not use reserved non-human subjects or groups.
func delegatedTokenMiddleware(l *zap.SugaredLogger, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector) echo.MiddlewareFunc {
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
			kind, err := plugintoken.PrincipalType(claims)
			if err != nil {
				l.Infow("token principal rejected", "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			}
			if kind == plugintoken.PrincipalTypeDelegated {
				delegation, err := admitDelegatedToken(ctx, tokens, kc, claims)
				switch {
				case errors.Is(err, errDelegatedTokenRejected):
					l.Infow("delegated user token rejected", "reason", err, "path", c.Request().URL.Path)
					return errInvalidDelegatedToken
				case err != nil:
					l.Errorw("cannot admit delegated user token", "error", err)
					return err
				}
				ctx = rbac.WithDelegation(ctx, delegation)
				c.SetRequest(c.Request().WithContext(ctx))
			} else if kind != "" {
				l.Infow("unsupported token principal", "type", kind, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			}
			if _, err := rbac.GetUser(ctx); err != nil {
				l.Infow("token principal rejected", "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			}
			return next(c)
		}
	}
}

var (
	errInvalidDelegatedToken  = echo.NewHTTPError(http.StatusUnauthorized, "Invalid token")
	errDelegatedTokenRejected = errors.New("delegated user token rejected")
)

// admitDelegatedToken verifies a delegated user token's live Plugin binding
// and returns the groups and permissions the RBAC handler uses. A rejection
// wraps errDelegatedTokenRejected.
func admitDelegatedToken(ctx context.Context, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector, claims jwt.MapClaims) (rbac.Delegation, error) {
	actor, isDelegated := plugintoken.DelegatedActor(claims)
	if !isDelegated {
		return rbac.Delegation{}, fmt.Errorf("%w: invalid actor", errDelegatedTokenRejected)
	}
	if aud, err := claims.GetAudience(); err != nil || !slices.Contains(aud, plugintoken.DelegatedAudience) {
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
	case !plugin.Spec.Enabled:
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
