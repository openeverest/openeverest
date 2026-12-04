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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
	valhandler "github.com/openeverest/openeverest/v2/internal/server/handlers/validation"
)

// reviewBody returns a review request with n items, the first expanded of
// which set expand.
func reviewBody(n, expanded int) string {
	items := make([]string, 0, n)
	for i := range n {
		expand := ""
		if i < expanded {
			expand = `, "expand": "namespace"`
		}
		items = append(items, fmt.Sprintf(`{"id": "%d", "operation": "listInstances", "params": {"cluster": "main"}%s}`, i, expand))
	}
	return `{"items": [` + strings.Join(items, ",") + `]}`
}

// TestCreateSelfAccessReview checks the contract this version keeps for a
// review: a malformed request is answered 400, and any other 501, until the
// answers are implemented (openeverest#3813).
func TestCreateSelfAccessReview(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)

	tests := []struct {
		name     string
		body     string
		wantCode int
		// wantError is part of the message of the error.
		wantError string
	}{
		{
			name:      "within the caps",
			body:      reviewBody(256, 4),
			wantCode:  http.StatusNotImplemented,
			wantError: "does not answer self-access reviews yet",
		},
		{
			name:     "an unknown operation is not malformed",
			body:     `{"items": [{"id": "a", "operation": "noSuchOperation", "params": {"anything": "x"}, "expand": "galaxy"}]}`,
			wantCode: http.StatusNotImplemented,
		},
		{
			name:     "more than 256 items",
			body:     reviewBody(257, 0),
			wantCode: http.StatusBadRequest,
		},
		{
			name:      "more than 4 items set expand",
			body:      reviewBody(5, 5),
			wantCode:  http.StatusBadRequest,
			wantError: "5 items set expand, at most 4 may",
		},
		{
			name:      "an ID used twice",
			body:      `{"items": [{"id": "a", "operation": "listInstances"}, {"id": "a", "operation": "listClusters"}]}`,
			wantCode:  http.StatusBadRequest,
			wantError: `id \"a\" is used by an earlier item`,
		},
		{
			name:     "an item without an operation",
			body:     `{"items": [{"id": "a"}]}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "no items",
			body:     `{}`,
			wantCode: http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			log := zap.NewNop().Sugar()
			s := &EverestServer{l: log, handler: newHandlerChain(valhandler.New(log, nil), k8shandler.New(log, nil, ""))}
			e := echo.New()
			e.HTTPErrorHandler = everestErrorHandler(e.DefaultHTTPErrorHandler)
			e.Group("/v1", requestValidator(swagger)).POST("/self-access-reviews", func(c echo.Context) error {
				return s.CreateSelfAccessReview(c, api.CreateSelfAccessReviewParams{})
			})

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/self-access-reviews", strings.NewReader(tt.body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			assert.Equal(t, tt.wantCode, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tt.wantError)
		})
	}
}
