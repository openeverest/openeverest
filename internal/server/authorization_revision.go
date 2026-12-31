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
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

const (
	headerETag = "ETag"
	// authzRevisionCacheControl lets no shared cache store a revision, and
	// makes a private one revalidate it before every use.
	authzRevisionCacheControl = "private, no-cache"
)

// GetAuthorizationRevision answers with the caller's authorization
// revision, or 304 when If-None-Match names it (spec 013 §4.10).
//
// The OpenEverest-Authz-Revision header is set from the body, so the two
// always agree: both are from the policy snapshot the request pins.
func (e *EverestServer) GetAuthorizationRevision(c echo.Context, params api.GetAuthorizationRevisionParams) error {
	result, err := e.handler.GetAuthorizationRevision(c.Request().Context())
	if err != nil {
		e.l.Errorf("GetAuthorizationRevision failed: %v", err)
		return err
	}

	header := c.Response().Header()
	header.Del(authzRevisionHeader)
	etag := ""
	if result.Revision != nil && *result.Revision != "" {
		etag = `"` + *result.Revision + `"`
		header.Set(authzRevisionHeader, *result.Revision)
		header.Set(headerETag, etag)
	}
	header.Set(echo.HeaderCacheControl, authzRevisionCacheControl)
	header.Add(echo.HeaderVary, echo.HeaderAuthorization)

	if params.IfNoneMatch != nil && noneMatch(*params.IfNoneMatch, etag) {
		return c.NoContent(http.StatusNotModified)
	}
	return c.JSON(http.StatusOK, result)
}

// noneMatch reports whether an If-None-Match field value matches the
// current representation, whose entity tag is etag, or "" when it has
// none. It compares weakly, as RFC 9110 §13.1.2 says: "*" matches any
// representation, and W/"x" matches "x". A value it cannot parse matches
// nothing, so the representation is sent.
func noneMatch(field, etag string) bool {
	field = strings.TrimSpace(field)
	if field == "*" {
		return true
	}
	if etag == "" {
		return false
	}
	opaque := strings.TrimPrefix(etag, "W/")
	for {
		field = strings.TrimLeft(field, " \t,")
		if field == "" {
			return false
		}
		field = strings.TrimPrefix(field, "W/")
		if !strings.HasPrefix(field, `"`) {
			return false
		}
		end := strings.IndexByte(field[1:], '"')
		if end < 0 {
			return false
		}
		if field[:end+2] == opaque {
			return true
		}
		field = field[end+2:]
	}
}
