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

package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

func hasPrefix(name string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// TestWritesStop calls every method of the handler interface: in an
// authorization dry run a write must not reach the next handler, and
// everything else must.
func TestWritesStop(t *testing.T) {
	t.Parallel()

	// Method name prefixes of the handler's writes and reads. A method with
	// neither must be classified before the test passes.
	writePrefixes := []string{"Create", "Update", "Patch", "Delete"}
	readPrefixes := []string{"Get", "List", "Watch"}

	contextType := reflect.TypeFor[context.Context]()
	for method := range reflect.TypeFor[handlers.Handler]().Methods() {
		if method.Name == "SetNext" {
			continue
		}
		write := hasPrefix(method.Name, writePrefixes)
		if !write && !hasPrefix(method.Name, readPrefixes) {
			t.Errorf("%s is neither a read nor a write: add its prefix to one of the lists", method.Name)
			continue
		}
		require.Positive(t, method.Type.NumIn(), method.Name)
		require.Equal(t, contextType, method.Type.In(0), "%s must take the request context first", method.Name)

		tests := []struct {
			name          string
			authorization bool
			wantNext      bool
		}{
			{name: "authorization dry run", authorization: true, wantNext: !write},
			{name: "any other request", wantNext: true},
		}
		for _, tt := range tests {
			t.Run(method.Name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				next := handlers.NewMockHandler(t)
				if tt.wantNext {
					matchers := make([]any, method.Type.NumIn())
					for j := range matchers {
						matchers[j] = mock.Anything
					}
					results := make([]any, method.Type.NumOut())
					next.On(method.Name, matchers...).Return(results...).Once()
				}
				h := New()
				h.SetNext(next)

				ctx := t.Context()
				if tt.authorization {
					ctx = handlers.WithAuthorizationDryRun(ctx)
				}
				args := []reflect.Value{reflect.ValueOf(ctx)}
				for j := 1; j < method.Type.NumIn(); j++ {
					args = append(args, reflect.Zero(method.Type.In(j)))
				}
				// The mock fails the test on a call it doesn't expect, and
				// checks the expected one was made.
				for _, result := range reflect.ValueOf(h).MethodByName(method.Name).Call(args) {
					assert.True(t, result.IsZero(), "%s must return nothing", method.Name)
				}
			})
		}
	}
}
