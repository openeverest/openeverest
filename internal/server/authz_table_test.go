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
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/config"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// TestAuthzDecidedForEveryOperation checks every operation the server
// serves says in the requirements table what it needs, and the table holds
// no operation the server does not serve. There is no exception list: an
// operation that needs no grant is marked public or authenticated.
func TestAuthzDecidedForEveryOperation(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)

	byRoute := make(map[string]rbac.Operation, len(rbac.Operations))
	for _, op := range rbac.Operations {
		byRoute[op.Method+" "+op.Path] = op
	}

	var undecided []string
	served := make(map[string]bool)
	for path, item := range swagger.Paths.Map() {
		for method, op := range item.Operations() {
			route := method + " " + path
			served[route] = true
			entry, ok := byRoute[route]
			if !ok {
				undecided = append(undecided, route+" ("+op.OperationID+")")
				continue
			}
			// The served document's operation IDs are capitalized.
			assert.True(t, strings.EqualFold(entry.ID, op.OperationID), "%s is %s in the table and %s in the spec", route, entry.ID, op.OperationID)

			security := swagger.Security
			if op.Security != nil {
				security = *op.Security
			}
			assert.Equal(t, len(security) == 0, entry.Access == rbac.AccessPublic,
				"%s: public in the table iff its security requires no authentication", entry.ID,
			)
		}
	}
	var stale []string
	for route, op := range byRoute {
		if !served[route] {
			stale = append(stale, route+" ("+op.ID+")")
		}
	}
	slices.Sort(undecided)
	slices.Sort(stale)

	assert.Empty(t, undecided, "operations with no entry in the requirements table: add x-openeverest-authz and run make generate")
	assert.Empty(t, stale, "requirements table entries for operations the server does not serve: run make generate")
}

// TestEveryRouteIsInTheRequirementsTable checks every route the server
// registers, OpenAPI's and those outside it, is in the requirements table.
func TestEveryRouteIsInTheRequirementsTable(t *testing.T) {
	t.Parallel()

	key, err := rsa.GenerateKey(rand.Reader, 2048) //nolint:mnd // test key
	require.NoError(t, err)
	srv := &EverestServer{
		config:     &config.EverestConfig{},
		echo:       echo.New(),
		l:          zap.NewNop().Sugar(),
		sessionMgr: &session.Manager{},
	}
	srv.pluginTokens = plugintoken.NewServiceWithKey(key)
	require.NoError(t, srv.registerRoutes())

	swagger, err := api.GetSpec()
	require.NoError(t, err)
	basePath, err := swagger.Servers.BasePath()
	require.NoError(t, err)

	inTable := func(method, path string) bool {
		for _, route := range rbac.Routes {
			if route.Path == path && (route.Method == "*" || route.Method == method) {
				return true
			}
		}
		rel, ok := strings.CutPrefix(path, basePath)
		if !ok {
			return false
		}
		return slices.ContainsFunc(rbac.Operations, func(op rbac.Operation) bool {
			return op.Method == method && op.Path == rel
		})
	}

	routes := srv.echo.Routes()
	require.NotEmpty(t, routes)
	var missing []string
	for _, r := range routes {
		// A group's not-found handler, which echo registers for its
		// middlewares, answers 404 and serves nothing.
		if r.Method == echo.RouteNotFound {
			continue
		}
		path := openAPIPath(r.Path)
		if !inTable(r.Method, path) {
			missing = append(missing, fmt.Sprintf("%s %s", r.Method, path))
		}
	}
	slices.Sort(missing)
	missing = slices.Compact(missing)
	assert.Empty(t, missing, "routes the server registers that are not in the requirements table: "+
		"declare them in x-openeverest-authz-routes and run make generate")

	// Every route of the table is registered.
	registered := func(route rbac.Operation) bool {
		return slices.ContainsFunc(routes, func(r *echo.Route) bool {
			return openAPIPath(r.Path) == route.Path && (route.Method == "*" || route.Method == r.Method)
		})
	}
	for _, route := range rbac.Routes {
		assert.True(t, registered(route), "%s %s is in the table but not registered", route.Method, route.Path)
	}
}

// openAPIPath writes an echo path's parameters as OpenAPI does: :name as
// {name}.
func openAPIPath(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if name, ok := strings.CutPrefix(part, ":"); ok {
			parts[i] = "{" + name + "}"
		}
	}
	return strings.Join(parts, "/")
}
