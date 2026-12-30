// everest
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

package cli

import (
	"context"
	"fmt"
	"net/http"

	"github.com/openeverest/openeverest/client/v2"
)

// ServerVersion returns the version the server reports in GET /v1/version.
func ServerVersion(ctx context.Context, c client.ClientWithResponsesInterface) (string, error) {
	resp, err := c.VersionInfoWithResponse(ctx)
	if err != nil {
		return "", fmt.Errorf("read the server's version: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return "", fmt.Errorf("read the server's version: unexpected response %s", resp.Status())
	}
	return resp.JSON200.Version, nil
}
