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

package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/migrate"
)

func TestItems(t *testing.T) {
	t.Parallel()
	res := &migrate.Result{
		Problems: []migrate.Problem{{Pos: "main.go:12", Message: "uses pkg/common"}},
		APIChanges: []migrate.Problem{
			{Pos: "a_test.go:204", Message: "ConnectionTLS.Required is ConnectionTLS.Mode"},
			{Pos: "a_test.go:213", Message: "ConnectionTLS.Required is ConnectionTLS.Mode"},
			{Pos: "go.mod", Message: "no line"},
		},
		Blockers: []string{"example.com/dep@v1.0.0"},
	}
	assert.Equal(t, []string{
		"a_test.go: ConnectionTLS.Required is ConnectionTLS.Mode",
		"dependency: example.com/dep@v1.0.0",
		"go.mod: no line",
		"main.go: uses pkg/common",
	}, Items(res))
	assert.Equal(t, map[string]bool{"main.go:12": true, "a_test.go:204": true, "a_test.go:213": true, "go.mod": true}, Positions(res))
}

func TestCompare(t *testing.T) {
	t.Parallel()
	unexpected, stale := Compare([]string{"a", "b"}, []string{"b", "c"})
	assert.Equal(t, []string{"a"}, unexpected)
	assert.Equal(t, []string{"c"}, stale)

	unexpected, stale = Compare(nil, nil)
	assert.Empty(t, unexpected)
	assert.Empty(t, stale)
}

func TestErrorPositions(t *testing.T) {
	t.Parallel()
	out := []byte(`# github.com/example/p/internal/provider
# [github.com/example/p/internal/provider]
vet: internal/provider/monitor_role_test.go:204:25: ep.TLS.Required undefined
./cmd/main.go:7:2: undefined: x
/mod/internal/a.go:3: other
internal/provider/monitor_role_test.go:204:30: again
note: module requires Go 1.28
`)
	assert.Equal(t, []string{
		"internal/provider/monitor_role_test.go:204",
		"cmd/main.go:7",
		"internal/a.go:3",
	}, ErrorPositions(out, "/mod"))
	assert.Empty(t, ErrorPositions([]byte("go: updates to go.mod needed\n"), "/mod"))

	// go test, compiling the tests: every error of the package, under the
	// name of its test variant, among the packages that compile.
	out = []byte(`?   	github.com/example/p/cmd	[no test files]
# github.com/example/p/internal/provider [github.com/example/p/internal/provider.test]
internal/provider/monitoring_test.go:184:56: cannot use requiresMetrics (variable of type bool)
internal/provider/reclaim_test.go:74:26: undefined: controller.IsWaitError
internal/provider/tls_test.go:461:31: undefined: controller.IsWaitError
ok  	github.com/example/p/internal/common	0.003s
FAIL	github.com/example/p/internal/provider [build failed]
FAIL
`)
	assert.Equal(t, []string{
		"internal/provider/monitoring_test.go:184",
		"internal/provider/reclaim_test.go:74",
		"internal/provider/tls_test.go:461",
	}, ErrorPositions(out, "/mod"))
}

// TestList checks that consumers.yaml reads, and names each consumer once.
func TestList(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("consumers.yaml")
	require.NoError(t, err)
	var list List
	require.NoError(t, yaml.UnmarshalStrict(data, &list))
	require.NotEmpty(t, list.Consumers)
	seen := map[string]bool{}
	for _, c := range list.Consumers {
		assert.Regexp(t, `^[\w.-]+/[\w.-]+$`, c.Repository)
		assert.False(t, seen[c.Name()], "%s is listed twice", c.Name())
		seen[c.Name()] = true
	}
}
