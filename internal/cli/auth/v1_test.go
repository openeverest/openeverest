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

package auth

import (
	"bytes"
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

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// setGlobal sets *p to v until the test ends.
func setGlobal(t *testing.T, p *string, v string) {
	t.Helper()
	orig := *p
	*p = v
	t.Cleanup(func() { *p = orig })
}

// versionServer serves GET /v1/version with serverVersion, or with status
// when it is set, and records the Authorization header it got.
func versionServer(t *testing.T, serverVersion string, status int, auth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/version", r.URL.Path)
		if auth != nil {
			*auth = r.Header.Get("Authorization")
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"projectName":"Everest API Server","version":%q,"fullCommit":"abc"}`, serverVersion)
	}))
	t.Cleanup(srv.Close)
	return srv
}

//nolint:paralleltest // it sets the build's version and range.
func TestCheckServer(t *testing.T) {
	setGlobal(t, &version.Version, "v2.0.0")
	setGlobal(t, &skew.Lowest, "2.0")
	setGlobal(t, &skew.Highest, "2.1")

	tests := []struct {
		name       string
		version    string
		status     int
		wantV1     bool
		wantNotice string
	}{
		{name: "a supported server", version: "v2.1.0"},
		{name: "a server outside the range", version: "v2.3.0", wantNotice: "this server runs 2.3.0"},
		{name: "a 1.x server", version: "v1.17.1", wantV1: true},
		{name: "a server whose version can't be read", status: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := versionServer(t, tt.version, tt.status, nil)
			c, err := client.NewClientWithResponses(cli.NormalizeServerURL(srv.URL))
			require.NoError(t, err)

			var w bytes.Buffer
			err = checkServer(t.Context(), c, srv.URL, &w, zap.NewNop().Sugar())
			if tt.wantV1 {
				v1, ok := errors.AsType[*cli.V1Error](err)
				require.True(t, ok, "a *cli.V1Error, got %v", err)
				assert.Equal(t, &cli.V1Error{Server: srv.URL, Version: tt.version}, v1)
				assert.Empty(t, w.String())
				return
			}
			require.NoError(t, err)
			if tt.wantNotice == "" {
				assert.Empty(t, w.String())
			} else {
				assert.Contains(t, w.String(), tt.wantNotice)
			}
		})
	}
}

func TestLogin_Run_RefusesAServerThatIsNotV2(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantErr func(t *testing.T, err error, server string)
	}{
		{
			name: "no POST /v1/auth/token, as OpenEverest 1.x",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"no matching operation was found"}`))
			},
			wantErr: func(t *testing.T, err error, server string) {
				t.Helper()
				notV2, ok := errors.AsType[*cli.NotV2ServerError](err)
				require.True(t, ok, "a *cli.NotV2ServerError, got %v", err)
				assert.Equal(t, &cli.NotV2ServerError{Server: server, Status: "404 Not Found"}, notV2)
			},
		},
		{
			name: "a 1.x version",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/version" {
					assert.Equal(t, "Bearer new-access-jwt", r.Header.Get("Authorization"), "the version is read with the new token")
					_, _ = w.Write([]byte(`{"projectName":"Everest API Server","version":"v1.17.1","fullCommit":"abc"}`))
					return
				}
				_, _ = w.Write([]byte(`{"access_token":"new-access-jwt","refresh_token":"r","expires_in":900,"token_type":"Bearer"}`))
			},
			wantErr: func(t *testing.T, err error, server string) {
				t.Helper()
				v1, ok := errors.AsType[*cli.V1Error](err)
				require.True(t, ok, "a *cli.V1Error, got %v", err)
				assert.Equal(t, &cli.V1Error{Server: server, Version: "v1.17.1"}, v1)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			err := NewLogin(Config{}, zap.NewNop().Sugar()).Run(t.Context(),
				LoginOptions{Server: srv.URL, Username: "admin", Password: "secret"}, cfgPath)
			tt.wantErr(t, err, srv.URL)

			_, statErr := os.Stat(cfgPath)
			assert.ErrorIs(t, statErr, os.ErrNotExist, "no context is saved")
		})
	}
}
