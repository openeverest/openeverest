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
)

// delegatedUserHeader carries the delegated user token the plugin proxy mints
// for each request it forwards to a plugin backend (spec 003 §10.2).
const delegatedUserHeader = "X-Everest-User"

// delegatedTokenMiddleware admits a delegated user token on the API. It runs
// after the JWT and blocklist middleware, so the token is already verified;
// what it adds is what makes the token a delegation rather than the user's
// own: it must be issued for the API, the plugin acting for the user must
// still exist and be enabled, and the user's groups are unsealed for the
// policy check. The RBAC handler then allows only what both the user's
// policy and the plugin's declared permissions allow. A request without a
// token, or with an ordinary session token, passes through untouched.
func delegatedTokenMiddleware(l *zap.SugaredLogger, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			token, err := common.ExtractToken(c.Request().Context())
			if err != nil {
				return next(c)
			}
			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				return next(c)
			}
			err = admitDelegatedToken(c.Request().Context(), tokens, kc, claims)
			switch {
			case errors.Is(err, errDelegatedTokenRejected):
				l.Infow("delegated user token rejected", "reason", err, "path", c.Request().URL.Path)
				return errInvalidDelegatedToken
			case err != nil:
				l.Errorw("cannot admit delegated user token", "error", err)
				return err
			}
			return next(c)
		}
	}
}

var (
	errInvalidDelegatedToken  = echo.NewHTTPError(http.StatusUnauthorized, "Invalid token")
	errDelegatedTokenRejected = errors.New("delegated user token rejected")
)

// admitDelegatedToken checks the claims of a delegated user token, unseals
// its groups into the plain claim the RBAC handler reads, and replaces its
// permissions with what the plugin declares now, so narrowing a plugin's
// permissions takes effect on tokens already issued. Claims of an ordinary
// session token are left untouched. A rejection wraps
// errDelegatedTokenRejected.
func admitDelegatedToken(ctx context.Context, tokens *plugintoken.Service, kc kubernetes.KubernetesConnector, claims jwt.MapClaims) error {
	if _, hasAct := claims[plugintoken.ActClaim]; !hasAct {
		return nil
	}
	pluginName, isDelegated := plugintoken.DelegatedActor(claims)
	if !isDelegated {
		return fmt.Errorf("%w: actor is not a plugin", errDelegatedTokenRejected)
	}
	if aud, err := claims.GetAudience(); err != nil || !slices.Contains(aud, plugintoken.DelegatedAudience) {
		return fmt.Errorf("%w: not issued for the API", errDelegatedTokenRejected)
	}
	plugin, err := kc.GetPlugin(ctx, pluginKey(pluginName))
	switch {
	case k8serrors.IsNotFound(err):
		return fmt.Errorf("%w: plugin %q not found", errDelegatedTokenRejected, pluginName)
	case err != nil:
		return fmt.Errorf("get plugin %q: %w", pluginName, err)
	case !plugin.Spec.Enabled:
		return fmt.Errorf("%w: plugin %q is disabled", errDelegatedTokenRejected, pluginName)
	}
	groups, err := tokens.UnsealGroups(claims)
	if err != nil {
		return fmt.Errorf("%w: %w", errDelegatedTokenRejected, err)
	}
	// The token is held in memory for this request only; the RBAC handler
	// reads the groups from the plain claim, which the minter never sets.
	if len(groups) > 0 {
		claims[plugintoken.GroupsClaim] = groups
	} else {
		delete(claims, plugintoken.GroupsClaim)
	}
	claims[plugintoken.PermissionsClaim] = declaredPermissions(plugin)
	return nil
}

// declaredPermissions returns the API permissions a plugin declares.
func declaredPermissions(plugin *pluginv1alpha1.Plugin) []plugintoken.Permission {
	permissions := make([]plugintoken.Permission, 0, len(plugin.Spec.Permissions))
	for _, p := range plugin.Spec.Permissions {
		permissions = append(permissions, plugintoken.Permission{Verb: p.Verb, Resource: p.Resource})
	}
	return permissions
}
