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
	"encoding/json"
	"errors"
	"net/http"

	"github.com/labstack/echo/v4"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

// CreateSelfAccessReview answers, for each item, whether the caller may
// perform an API operation.
func (e *EverestServer) CreateSelfAccessReview(c echo.Context, _ api.CreateSelfAccessReviewParams) error {
	var review api.SelfAccessReviewRequest
	if err := json.NewDecoder(c.Request().Body).Decode(&review); err != nil {
		return errors.Join(errFailedToReadRequestBody, err)
	}
	result, err := e.handler.CreateSelfAccessReview(c.Request().Context(), &review)
	if err != nil {
		e.l.Errorf("CreateSelfAccessReview failed: %v", err)
		return err
	}
	return c.JSON(http.StatusOK, result)
}

// GetWhoAmI tells the caller who the server takes it to be.
func (e *EverestServer) GetWhoAmI(c echo.Context) error {
	result, err := e.handler.GetWhoAmI(c.Request().Context())
	if err != nil {
		e.l.Errorf("GetWhoAmI failed: %v", err)
		return err
	}
	return c.JSON(http.StatusOK, result)
}
