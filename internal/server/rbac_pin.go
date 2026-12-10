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

	"github.com/labstack/echo/v4"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// authzRevisionHeader carries the caller's authorization revision on every
// authenticated response (spec 013 §4.10): a value that changes when, and
// only when, the caller's effective access changes, so a client keeps its
// cached access decisions until it does.
const authzRevisionHeader = "Everest-Authz-Revision"

// pinPolicySnapshot pins the authorizer's current policy snapshot in the
// request's context, so every RBAC check of the request answers from the
// same policy even if it is reloaded meanwhile. When the request is
// authenticated, it sets the caller's revision in that snapshot as the
// Everest-Authz-Revision header before the handler runs, so the response
// carries it whether the handler or the error handler writes it.
func pinPolicySnapshot(authorizer rbac.Authorizer, l *zap.SugaredLogger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ctx := authorizer.Pin(c.Request().Context())
			c.SetRequest(c.Request().WithContext(ctx))
			if revision := authzRevision(ctx, authorizer, l); revision != "" {
				c.Response().Header().Set(authzRevisionHeader, string(revision))
			}
			return next(c)
		}
	}
}

// authzRevision returns the authorization revision of the caller of ctx,
// from the snapshot ctx pins. It returns "" when there is none to send:
// the request is not authenticated, or the authorizer does not compute
// revisions.
func authzRevision(ctx context.Context, authorizer rbac.Authorizer, l *zap.SugaredLogger) rbac.Revision {
	user, err := rbac.GetUser(ctx)
	if err != nil {
		return ""
	}
	return userAuthzRevision(ctx, authorizer, l, user)
}

// userAuthzRevision returns user's authorization revision from the
// snapshot ctx pins, or "" when the authorizer does not compute revisions.
func userAuthzRevision(ctx context.Context, authorizer rbac.Authorizer, l *zap.SugaredLogger, user rbac.User) rbac.Revision {
	revision, err := authorizer.Revision(ctx, user)
	if errors.Is(err, rbac.ErrRevisionUnavailable) {
		return ""
	}
	if err != nil {
		l.Errorf("failed to compute the authorization revision: %v", err)
		return ""
	}
	return revision
}
