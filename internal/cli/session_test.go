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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/cli/config"
)

// writeSessionConfig writes a config with two contexts, "prod", the
// current one, and "staging", and returns its path.
func writeSessionConfig(t *testing.T) string {
	t.Helper()
	cfg := &config.Config{
		APIVersion:     "config.openeverest.io/v1",
		Kind:           "ClientConfig",
		CurrentContext: "prod",
		Contexts: []config.NamedContext{
			{Name: "prod", Context: config.Context{Server: "prod", User: "admin@prod"}},
			{Name: "staging", Context: config.Context{Server: "staging", User: "admin@staging"}},
		},
		Servers: []config.NamedServer{
			{Name: "prod", Server: config.Server{URL: "https://prod.example.com"}},
			{Name: "staging", Server: config.Server{URL: "https://staging.example.com"}},
		},
		Users: []config.NamedUser{
			{Name: "admin@prod", User: config.User{AccessToken: "prod-token", RefreshToken: "prod-refresh", ExpiresAt: time.Now().Add(time.Hour)}},
			{Name: "admin@staging", User: config.User{AccessToken: "staging-token", RefreshToken: "staging-refresh", ExpiresAt: time.Now().Add(time.Hour)}},
		},
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, cfg.Save(path))
	return path
}

func TestResolveSession(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("file-token\n"), 0o600))
	emptyFile := filepath.Join(t.TempDir(), "empty")
	require.NoError(t, os.WriteFile(emptyFile, nil, 0o600))

	tests := []struct {
		name        string
		noConfig    bool
		contextFlag string
		env         map[string]string

		wantErr     string
		wantCtx     string
		wantURL     string
		wantToken   string
		wantFromEnv bool
	}{
		{
			name:    "current context",
			wantCtx: "prod", wantURL: "https://prod.example.com", wantToken: "prod-token",
		},
		{
			name:    "OPENEVEREST_CONTEXT selects a context",
			env:     map[string]string{"OPENEVEREST_CONTEXT": "staging"},
			wantCtx: "staging", wantURL: "https://staging.example.com", wantToken: "staging-token",
		},
		{
			name:        "the --context flag takes precedence over OPENEVEREST_CONTEXT",
			contextFlag: "prod",
			env:         map[string]string{"OPENEVEREST_CONTEXT": "staging"},
			wantCtx:     "prod", wantURL: "https://prod.example.com", wantToken: "prod-token",
		},
		{
			name:    "OPENEVEREST_CONTEXT names no context",
			env:     map[string]string{"OPENEVEREST_CONTEXT": "missing"},
			wantErr: `context "missing" not found in config`,
		},
		{
			name:     "OPENEVEREST_URL and OPENEVEREST_TOKEN need no config",
			noConfig: true,
			env:      map[string]string{"OPENEVEREST_URL": "https://ci.example.com", "OPENEVEREST_TOKEN": "env-token"},
			wantURL:  "https://ci.example.com", wantToken: "env-token", wantFromEnv: true,
		},
		{
			name:    "OPENEVEREST_TOKEN alone uses the context's server",
			env:     map[string]string{"OPENEVEREST_TOKEN": "env-token", "OPENEVEREST_CONTEXT": "staging"},
			wantURL: "https://staging.example.com", wantToken: "env-token", wantFromEnv: true,
		},
		{
			name:     "OPENEVEREST_TOKEN alone without a config",
			noConfig: true,
			env:      map[string]string{"OPENEVEREST_TOKEN": "env-token"},
			wantErr:  "OPENEVEREST_TOKEN is set without OPENEVEREST_URL",
		},
		{
			name:    "OPENEVEREST_TOKEN_FILE",
			env:     map[string]string{"OPENEVEREST_URL": "https://ci.example.com", "OPENEVEREST_TOKEN_FILE": tokenFile},
			wantURL: "https://ci.example.com", wantToken: "file-token", wantFromEnv: true,
		},
		{
			name:    "an empty OPENEVEREST_TOKEN_FILE",
			env:     map[string]string{"OPENEVEREST_URL": "https://ci.example.com", "OPENEVEREST_TOKEN_FILE": emptyFile},
			wantErr: "OPENEVEREST_TOKEN_FILE names an empty file",
		},
		{
			name:    "a missing OPENEVEREST_TOKEN_FILE",
			env:     map[string]string{"OPENEVEREST_URL": "https://ci.example.com", "OPENEVEREST_TOKEN_FILE": filepath.Join(t.TempDir(), "missing")},
			wantErr: "read OPENEVEREST_TOKEN_FILE",
		},
		{
			name:    "OPENEVEREST_TOKEN and OPENEVEREST_TOKEN_FILE",
			env:     map[string]string{"OPENEVEREST_TOKEN": "env-token", "OPENEVEREST_TOKEN_FILE": tokenFile},
			wantErr: "set OPENEVEREST_TOKEN or OPENEVEREST_TOKEN_FILE, not both",
		},
		{
			name:    "an invalid OPENEVEREST_URL",
			env:     map[string]string{"OPENEVEREST_URL": "ci.example.com", "OPENEVEREST_TOKEN": "env-token"},
			wantErr: "invalid OPENEVEREST_URL",
		},
		{
			name:    "OPENEVEREST_URL of the context's server",
			env:     map[string]string{"OPENEVEREST_URL": "https://prod.example.com/v1/"},
			wantCtx: "prod", wantURL: "https://prod.example.com", wantToken: "prod-token",
		},
		{
			name:    "OPENEVEREST_URL of another server never gets the context's token",
			env:     map[string]string{"OPENEVEREST_URL": "https://other.example.com"},
			wantErr: `OPENEVEREST_URL is https://other.example.com, but context "prod" is for https://prod.example.com`,
		},
		{
			name:        "the --context flag takes precedence over OPENEVEREST_TOKEN and OPENEVEREST_URL",
			contextFlag: "staging",
			env:         map[string]string{"OPENEVEREST_URL": "https://ci.example.com", "OPENEVEREST_TOKEN": "env-token"},
			wantCtx:     "staging", wantURL: "https://staging.example.com", wantToken: "staging-token",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Every variable is set for every case, so the caller's own
			// environment never leaks into a test.
			for _, name := range []string{"OPENEVEREST_URL", "OPENEVEREST_TOKEN", "OPENEVEREST_TOKEN_FILE", "OPENEVEREST_CONTEXT"} {
				t.Setenv(name, tc.env[name])
			}
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			if !tc.noConfig {
				cfgPath = writeSessionConfig(t)
			}

			sess, err := ResolveSession(cfgPath, tc.contextFlag)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantCtx, sess.CtxName)
			assert.Equal(t, tc.wantURL, sess.Server.URL)
			assert.Equal(t, tc.wantToken, sess.User.AccessToken)
			assert.Equal(t, tc.wantFromEnv, sess.FromEnv)
			if tc.wantFromEnv {
				assert.Nil(t, sess.Cfg, "a session from the environment is never written back")
				assert.Empty(t, sess.User.RefreshToken)
			}
		})
	}
}

func TestHasSession(t *testing.T) {
	withContext := writeSessionConfig(t)
	withoutContext := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, (&config.Config{APIVersion: config.APIVersion, Kind: config.Kind}).Save(withoutContext))
	missing := filepath.Join(t.TempDir(), "config.yaml")

	tests := []struct {
		name    string
		cfgPath string
		env     map[string]string
		want    bool
	}{
		{name: "a current context", cfgPath: withContext, want: true},
		{name: "no current context", cfgPath: withoutContext},
		{name: "no config file", cfgPath: missing},
		{name: "a token", cfgPath: missing, env: map[string]string{"OPENEVEREST_TOKEN": "t"}, want: true},
		{name: "a token file", cfgPath: missing, env: map[string]string{"OPENEVEREST_TOKEN_FILE": "/t"}, want: true},
		{name: "a context named", cfgPath: withoutContext, env: map[string]string{"OPENEVEREST_CONTEXT": "prod"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"OPENEVEREST_TOKEN", "OPENEVEREST_TOKEN_FILE", "OPENEVEREST_CONTEXT"} {
				t.Setenv(k, tt.env[k])
			}
			got, err := HasSession(tt.cfgPath)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
