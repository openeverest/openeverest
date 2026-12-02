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

package rbac

import (
	"encoding/json"
	"fmt"

	"github.com/golang-jwt/jwt/v5"

	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
)

// ActorAllows reports whether a delegated user token's acting plugin
// declared the action on the resource. A "*" verb or resource matches
// anything; a plugin that declared nothing is allowed nothing.
func ActorAllows(declared []plugintoken.Permission, resource, action string) bool {
	for _, p := range declared {
		if (p.Resource == ActionAll || p.Resource == resource) && (p.Verb == ActionAll || p.Verb == action) {
			return true
		}
	}
	return false
}

func delegatedPermissions(claims jwt.MapClaims) ([]plugintoken.Permission, error) {
	raw, ok := claims[plugintoken.PermissionsClaim]
	if !ok {
		return nil, nil
	}
	// Claims decode into generic JSON values; round-trip them into the type.
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode delegated permissions: %w", err)
	}
	var perms []plugintoken.Permission
	if err := json.Unmarshal(b, &perms); err != nil {
		return nil, fmt.Errorf("decode delegated permissions: %w", err)
	}
	return perms, nil
}
