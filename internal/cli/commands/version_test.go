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

package commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apiclient "github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/version"
)

func TestVersionInfo(t *testing.T) {
	t.Parallel()

	server := "v2.1.0"
	v := versionInfo{
		Info:             version.Info{ProjectName: "openeverest", Version: "v2.0.0", FullCommit: "abc", ServerVersion: &server},
		SupportedServers: &skew.Range{Lowest: skew.Release{Major: 2}, Highest: skew.Release{Major: 2, Minor: 1}},
	}
	assert.Equal(t, `ProjectName: openeverest
Version: v2.0.0
FullCommit: abc
Supported servers: 2.0 to 2.1
ServerVersion: v2.1.0`, v.String())

	// Read over the API, the server's URL comes before its version.
	v.ServerURL = "https://everest.example"
	assert.Contains(t, v.String(), "Server: https://everest.example\nServerVersion: v2.1.0")
	b, err := json.Marshal(v)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"server":"https://everest.example"`)
	v.ServerURL = ""

	b, err = json.Marshal(v)
	require.NoError(t, err)
	assert.JSONEq(t, `{"projectName":"openeverest","version":"v2.0.0","fullCommit":"abc","serverVersion":"v2.1.0",
		"supportedServers":{"lowest":"2.0","highest":"2.1"}}`, string(b))

	// A development build has no range.
	v.SupportedServers = nil
	assert.NotContains(t, v.String(), "Supported servers")
}

//nolint:paralleltest // it sets the build's version and range.
func TestServerVersionOverAPI(t *testing.T) {
	setVersionGlobals(t)

	tests := []struct {
		name       string
		version    string
		wantNotice string
	}{
		{name: "a supported server", version: "v2.1.0"},
		{name: "a server outside the range", version: "v2.3.0", wantNotice: "this server runs 2.3.0"},
		{name: "a 1.x server", version: "v1.17.1", wantNotice: "runs OpenEverest 1.17.1, which openeverest doesn't manage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"projectName":"Everest API Server","version":%q,"fullCommit":"abc"}`, tt.version)
			}))
			defer srv.Close()
			c, err := apiclient.NewClientWithResponses(cli.NormalizeServerURL(srv.URL))
			require.NoError(t, err)

			r, err := serverVersionOverAPI(t.Context(), c, srv.URL)
			require.NoError(t, err)
			assert.Equal(t, tt.version, r.version)
			assert.Equal(t, srv.URL, r.url)
			if tt.wantNotice == "" {
				assert.Empty(t, r.notice)
			} else {
				assert.Contains(t, r.notice, tt.wantNotice)
			}
		})
	}
}

// setVersionGlobals sets the build's version to 2.0.0 and its range to 2.0
// to 2.1 until the test ends.
func setVersionGlobals(t *testing.T) {
	t.Helper()
	for p, v := range map[*string]string{&version.Version: "v2.0.0", &skew.Lowest: "2.0", &skew.Highest: "2.1"} {
		orig := *p
		*p = v
		t.Cleanup(func() { *p = orig })
	}
}
