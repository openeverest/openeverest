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
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

	rbachandler "github.com/openeverest/openeverest/v2/internal/server/handlers/rbac"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

type pinnedKey struct{}

// markingAuthorizer is an Authorizer whose Pin marks the context.
type markingAuthorizer struct {
	rbac.Authorizer
}

func (markingAuthorizer) Pin(ctx context.Context) context.Context {
	return context.WithValue(ctx, pinnedKey{}, true)
}

func TestPinPolicySnapshot(t *testing.T) {
	t.Parallel()

	e := echo.New()
	pinned := false
	e.GET("/", func(c echo.Context) error {
		pinned, _ = c.Request().Context().Value(pinnedKey{}).(bool)
		return c.NoContent(http.StatusOK)
	}, pinPolicySnapshot(markingAuthorizer{}, zap.NewNop().Sugar()),
	)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, pinned, "the handler must see the pinned context")
}

type pinnedPolicyKey struct{}

// revisionAuthorizer is an Authorizer whose policies are numbered. Pin pins
// the current one, and a user's revision is the subject and the number of
// the policy pinned, or of the current one when none is.
type revisionAuthorizer struct {
	rbac.Authorizer

	policy atomic.Int64
	// err, when set, is what Revision answers.
	err error
	// asked, when set, is signalled once Revision has read the policy it
	// answers from, so a test can change the policy only after a check.
	// A signal its buffer has no room for is dropped.
	asked chan struct{}
}

func (a *revisionAuthorizer) Pin(ctx context.Context) context.Context {
	return context.WithValue(ctx, pinnedPolicyKey{}, a.policy.Load())
}

func (a *revisionAuthorizer) Revision(ctx context.Context, user rbac.User) (rbac.Revision, error) {
	if a.err != nil {
		return "", a.err
	}
	policy, ok := ctx.Value(pinnedPolicyKey{}).(int64)
	if !ok {
		policy = a.policy.Load()
	}
	if a.asked != nil {
		select {
		case a.asked <- struct{}{}:
		default:
		}
	}
	return rbac.Revision(fmt.Sprintf("%s@%d", user.Subject, policy)), nil
}

// reload swaps in a new policy.
func (a *revisionAuthorizer) reload() {
	a.policy.Add(1)
}

// newRevisionTestServer returns a server whose GET / answers with handler
// behind the API's authentication, policy pinning and error handler: the
// bearer token is the subject, and a request without one is
// unauthenticated. GET /public answers 200 without authentication.
func newRevisionTestServer(authorizer rbac.Authorizer, handler echo.HandlerFunc) *echo.Echo {
	e := echo.New()
	e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
	pin := pinPolicySnapshot(authorizer, zap.NewNop().Sugar())
	e.GET("/", handler, fakeJWT, pin)
	e.GET("/public", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	}, pin,
	)
	return e
}

func serveRevisionTest(t *testing.T, e *echo.Echo, target, subject string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if subject != "" {
		req.Header.Set(echo.HeaderAuthorization, "Bearer "+subject)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestAuthzRevisionHeader(t *testing.T) {
	t.Parallel()

	invalid := k8serrors.NewInvalid(
		schema.GroupKind{Group: "core.openeverest.io", Kind: "Instance"}, "db1",
		field.ErrorList{field.Required(field.NewPath("spec"), "")},
	)
	for name, tc := range map[string]struct {
		handler echo.HandlerFunc
		code    int
	}{
		"ok": {
			handler: func(c echo.Context) error { return c.JSON(http.StatusOK, struct{}{}) },
			code:    http.StatusOK,
		},
		"forbidden": {
			handler: func(echo.Context) error {
				return fmt.Errorf("get instance: %w", rbachandler.ErrInsufficientPermissions)
			},
			code: http.StatusForbidden,
		},
		"not found": {
			handler: func(echo.Context) error {
				return k8serrors.NewNotFound(schema.GroupResource{Group: "core.openeverest.io", Resource: "instances"}, "db1")
			},
			code: http.StatusNotFound,
		},
		"invalid": {
			handler: func(echo.Context) error { return invalid },
			code:    http.StatusUnprocessableEntity,
		},
		"bad request": {
			handler: func(echo.Context) error { return echo.NewHTTPError(http.StatusBadRequest, "bad") },
			code:    http.StatusBadRequest,
		},
		"internal error": {
			handler: func(echo.Context) error { return errors.New("boom") },
			code:    http.StatusInternalServerError,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("carries the caller's revision", func(t *testing.T) {
				t.Parallel()
				e := newRevisionTestServer(&revisionAuthorizer{}, tc.handler)
				rec := serveRevisionTest(t, e, "/", "alice")
				require.Equal(t, tc.code, rec.Code, rec.Body.String())
				assert.Equal(t, []string{"alice@0"}, rec.Header().Values(authzRevisionHeader))
			})

			t.Run("carries none while revisions are unavailable", func(t *testing.T) {
				t.Parallel()
				e := newRevisionTestServer(&revisionAuthorizer{err: rbac.ErrRevisionUnavailable}, tc.handler)
				rec := serveRevisionTest(t, e, "/", "alice")
				require.Equal(t, tc.code, rec.Code, rec.Body.String())
				assert.Empty(t, rec.Header().Values(authzRevisionHeader))
			})

			t.Run("carries none when the revision fails", func(t *testing.T) {
				t.Parallel()
				e := newRevisionTestServer(&revisionAuthorizer{err: errors.New("boom")}, tc.handler)
				rec := serveRevisionTest(t, e, "/", "alice")
				require.Equal(t, tc.code, rec.Code, rec.Body.String())
				assert.Empty(t, rec.Header().Values(authzRevisionHeader))
			})
		})
	}
}

func TestAuthzRevisionHeaderIsNotOnUnauthenticatedResponses(t *testing.T) {
	t.Parallel()

	e := newRevisionTestServer(&revisionAuthorizer{}, func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})

	t.Run("rejected by authentication", func(t *testing.T) {
		t.Parallel()
		rec := serveRevisionTest(t, e, "/", "")
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Empty(t, rec.Header().Values(authzRevisionHeader))
	})

	t.Run("public endpoint", func(t *testing.T) {
		t.Parallel()
		rec := serveRevisionTest(t, e, "/public", "")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Values(authzRevisionHeader))
	})
}

// A policy reload while a request is served doesn't change the revision its
// response carries: it is the one of the policy its checks answered from.
func TestAuthzRevisionHeaderIsFromThePinnedPolicy(t *testing.T) {
	t.Parallel()

	for name, respond := range map[string]func(echo.Context) error{
		"success": func(c echo.Context) error { return c.NoContent(http.StatusOK) },
		"error": func(echo.Context) error {
			return fmt.Errorf("delete instance: %w", rbachandler.ErrInsufficientPermissions)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			authorizer := &revisionAuthorizer{}
			e := newRevisionTestServer(authorizer, func(c echo.Context) error {
				authorizer.reload()
				return respond(c)
			})

			rec := serveRevisionTest(t, e, "/", "alice")
			assert.Equal(t, "alice@0", rec.Header().Get(authzRevisionHeader))

			rec = serveRevisionTest(t, e, "/", "alice")
			assert.Equal(t, "alice@1", rec.Header().Get(authzRevisionHeader), "the next request pins the reloaded policy")
		})
	}
}
