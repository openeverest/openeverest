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
	"github.com/labstack/echo/v4"

	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// pinPolicySnapshot pins the authorizer's current policy snapshot in the
// request's context, so every RBAC check of the request answers from the
// same policy even if it is reloaded meanwhile.
func pinPolicySnapshot(authorizer rbac.Authorizer) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			c.SetRequest(req.WithContext(authorizer.Pin(req.Context())))
			return next(c)
		}
	}
}
