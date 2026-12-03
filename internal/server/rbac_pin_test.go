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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	}, pinPolicySnapshot(markingAuthorizer{}),
	)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, pinned, "the handler must see the pinned context")
}
