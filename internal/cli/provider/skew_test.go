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

package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// TestProviderList_ServerOutsideRange runs an API command against a server
// in the supported range and against one outside it: outside, the command
// prints the notice on standard error, and its output and result are the
// same.
//
//nolint:paralleltest // it sets os.Stdout, os.Stderr and the build's version and range.
func TestProviderList_ServerOutsideRange(t *testing.T) {
	setGlobal(t, &version.Version, "v2.0.0")
	setGlobal(t, &skew.Lowest, "2.0")
	setGlobal(t, &skew.Highest, "2.1")

	inside, insideErr, err := runProviderList(t, "v2.1.0")
	require.NoError(t, err)
	assert.Empty(t, insideErr)
	assert.True(t, json.Valid([]byte(inside)), inside)

	outside, outsideErr, err := runProviderList(t, "v2.3.0")
	require.NoError(t, err)
	assert.Equal(t, inside, outside)
	assert.Equal(t,
		"openeverest 2.0.0 supports OpenEverest servers 2.0 to 2.1; this server runs 2.3.0. Install an openeverest that supports 2.3: "+skew.InstallURL+"\n",
		outsideErr)
}

// TestProviderList_V1Server runs an API command against an OpenEverest 1.x
// server: it stops before its own request, with a *cli.V1Error.
//
//nolint:paralleltest // it sets os.Stdout and os.Stderr.
func TestProviderList_V1Server(t *testing.T) {
	stdout, stderr, err := runProviderList(t, "v1.17.1")
	v1, ok := errors.AsType[*cli.V1Error](err)
	require.True(t, ok, "a *cli.V1Error, got %v", err)
	assert.Equal(t, "v1.17.1", v1.Version)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
}

// runProviderList runs provider list -o json against a server that runs
// serverVersion, and returns what it printed on standard output and
// standard error.
func runProviderList(t *testing.T, serverVersion string) (string, string, error) {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/version" {
			fmt.Fprintf(w, `{"projectName":"Everest API Server","version":%q,"fullCommit":"abc"}`, serverVersion)
			return
		}
		assert.False(t, skew.IsV1(serverVersion), "no request after a 1.x version")
		// A fixed creation time, so that both runs print the same.
		fmt.Fprint(w, `{"items":[{"metadata":{"name":"postgresql","creationTimestamp":"2026-01-01T00:00:00Z"},"spec":{}}]}`)
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	stdout := captureFile(t, &os.Stdout)
	stderr := captureFile(t, &os.Stderr)
	err := NewListRunner(Config{}, zap.NewNop().Sugar()).Run(t.Context(), ListOptions{Cluster: "main"}, cfgPath)
	return stdout(), stderr(), err
}

// captureFile points *f at a temporary file until the test ends, and
// returns a func that reads what was written to it.
func captureFile(t *testing.T, f **os.File) func() string {
	t.Helper()

	tmp, err := os.CreateTemp(t.TempDir(), "out")
	require.NoError(t, err)
	orig := *f
	*f = tmp
	t.Cleanup(func() {
		*f = orig
		_ = tmp.Close()
	})
	return func() string {
		*f = orig
		b, err := os.ReadFile(tmp.Name())
		require.NoError(t, err)
		return string(b)
	}
}

// setGlobal sets *p to v until the test ends.
func setGlobal(t *testing.T, p *string, v string) {
	t.Helper()

	orig := *p
	*p = v
	t.Cleanup(func() { *p = orig })
}
