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

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultPath(t *testing.T) {
	t.Parallel()
	path, err := DefaultPath()
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(path, filepath.Join("openeverest", "config.yaml")))
}

func TestPath(t *testing.T) {
	defaultPath, err := DefaultPath()
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		env  string
		want string
	}{
		"unset": {want: defaultPath},
		"set":   {env: "/etc/openeverest/config.yaml", want: "/etc/openeverest/config.yaml"},
		"empty": {env: "", want: defaultPath},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("OPENEVEREST_CONFIG", tc.env)
			got, err := Path()
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestLoad_FileAbsent(t *testing.T) {
	t.Parallel()
	cfg, err := Load(filepath.Join(t.TempDir(), "config.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "config.openeverest.io/v1", cfg.APIVersion)
	assert.Equal(t, "ClientConfig", cfg.Kind)
	assert.Empty(t, cfg.Contexts)
	assert.Empty(t, cfg.Servers)
	assert.Empty(t, cfg.Users)
}

// setUserConfigDir points os.UserConfigDir at a new temporary directory and
// returns it.
func setUserConfigDir(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	dir, err := os.UserConfigDir()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(dir, home), "os.UserConfigDir must follow the test's environment")
	return dir
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
}

const legacyConfig = "apiVersion: config.openeverest.io/v1alpha1\nkind: ClientConfig\ncurrentContext: admin@old:8080\n"

//nolint:paralleltest // setUserConfigDir sets environment variables.
func TestLoad_LegacyPath(t *testing.T) {
	dir := setUserConfigDir(t)
	newPath := filepath.Join(dir, "openeverest", "config.yaml")
	oldPath := filepath.Join(dir, "everest", "config.yaml")
	writeFile(t, oldPath, legacyConfig)

	path, err := DefaultPath()
	require.NoError(t, err)
	require.Equal(t, newPath, path)

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "admin@old:8080", cfg.CurrentContext, "with no file at the new path, Load reads the old one")
	assert.Equal(t, APIVersion, cfg.APIVersion)

	cfg.CurrentContext = "admin@new:8080"
	require.NoError(t, cfg.Save(path))

	saved, err := os.ReadFile(filepath.Clean(newPath))
	require.NoError(t, err)
	assert.Contains(t, string(saved), "apiVersion: config.openeverest.io/v1\n")
	assert.Contains(t, string(saved), "currentContext: admin@new:8080")
	old, err := os.ReadFile(filepath.Clean(oldPath))
	require.NoError(t, err)
	assert.Equal(t, legacyConfig, string(old), "the old file is left in place, unchanged")

	cfg, err = Load(path)
	require.NoError(t, err)
	assert.Equal(t, "admin@new:8080", cfg.CurrentContext, "once the new file exists, Load reads it")
}

//nolint:paralleltest // setUserConfigDir sets environment variables.
func TestLoad_LegacyPathOnlyForDefaultPath(t *testing.T) {
	dir := setUserConfigDir(t)
	writeFile(t, filepath.Join(dir, "everest", "config.yaml"), legacyConfig)

	cfg, err := Load(filepath.Join(t.TempDir(), "config.yaml"))
	require.NoError(t, err)
	assert.Empty(t, cfg.CurrentContext, "a path OPENEVEREST_CONFIG names has no fallback")
}

func TestLoad_APIVersion(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		data    string
		wantErr string
	}{
		"v1alpha1": {data: legacyConfig},
		"v1":       {data: "apiVersion: config.openeverest.io/v1\nkind: ClientConfig\ncurrentContext: admin@old:8080\n"},
		"unknown apiVersion": {
			data:    "apiVersion: config.openeverest.io/v2\nkind: ClientConfig\n",
			wantErr: `has apiVersion "config.openeverest.io/v2"; this CLI reads config.openeverest.io/v1 and config.openeverest.io/v1alpha1`,
		},
		"no apiVersion": {
			data:    "kind: ClientConfig\n",
			wantErr: `has apiVersion ""`,
		},
		"unknown kind": {
			data:    "apiVersion: config.openeverest.io/v1\nkind: Config\n",
			wantErr: `has kind "Config"; this CLI reads ClientConfig`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, path, tc.data)

			cfg, err := Load(path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.ErrorContains(t, err, path, "the error names the file")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, APIVersion, cfg.APIVersion, "a file an older CLI wrote is read, and saved, as v1")
			assert.Equal(t, "admin@old:8080", cfg.CurrentContext)
		})
	}
}

func TestConfig_Save_APIVersion(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &Config{APIVersion: "config.openeverest.io/v1alpha1", CurrentContext: "admin@local"}
	require.NoError(t, cfg.Save(path))

	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	assert.Equal(t, "apiVersion: config.openeverest.io/v1\nkind: ClientConfig\ncurrentContext: admin@local\n", string(data))
}

func TestLoad_RoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	expiry := time.Now().UTC().Truncate(time.Second)

	original := &Config{
		APIVersion:     APIVersion,
		Kind:           "ClientConfig",
		CurrentContext: "admin@localhost:8080",
		Contexts: []NamedContext{
			{Name: "admin@localhost:8080", Context: Context{Server: "localhost:8080", User: "admin@localhost:8080"}},
		},
		Servers: []NamedServer{
			{Name: "localhost:8080", Server: Server{URL: "http://localhost:8080"}},
		},
		Users: []NamedUser{
			{Name: "admin@localhost:8080", User: User{
				AccessToken:  "access-jwt",
				RefreshToken: "openeverest_rt_abc",
				ExpiresAt:    expiry,
			}},
		},
	}
	require.NoError(t, original.Save(path))

	loaded, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, original.CurrentContext, loaded.CurrentContext)
	require.Len(t, loaded.Contexts, 1)
	require.Len(t, loaded.Servers, 1)
	require.Len(t, loaded.Users, 1)
	assert.Equal(t, "localhost:8080", loaded.Contexts[0].Context.Server)
	assert.Equal(t, "admin@localhost:8080", loaded.Contexts[0].Context.User)
	assert.Equal(t, "http://localhost:8080", loaded.Servers[0].Server.URL)
	u := loaded.Users[0].User
	assert.Equal(t, "access-jwt", u.AccessToken)
	assert.Equal(t, "openeverest_rt_abc", u.RefreshToken)
	assert.Equal(t, expiry, u.ExpiresAt.UTC().Truncate(time.Second))
}

func TestConfig_Save_Permissions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	cfg := &Config{APIVersion: APIVersion, Kind: "ClientConfig"}
	require.NoError(t, cfg.Save(path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	// Windows has no permission bits: Stat reports 0666 for any file
	// that isn't read-only.
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestConfig_UpsertContext_Insert(t *testing.T) {
	t.Parallel()
	cfg := &Config{}
	cfg.UpsertContext("admin@local", Context{Server: "local", User: "admin@local"})
	require.Len(t, cfg.Contexts, 1)
	assert.Equal(t, "admin@local", cfg.Contexts[0].Name)
	assert.Equal(t, "local", cfg.Contexts[0].Context.Server)
	assert.Equal(t, "admin@local", cfg.Contexts[0].Context.User)
}

func TestConfig_UpsertContext_Update(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Contexts: []NamedContext{{Name: "admin@local", Context: Context{Server: "old", User: "old"}}},
	}
	cfg.UpsertContext("admin@local", Context{Server: "new", User: "new"})
	require.Len(t, cfg.Contexts, 1)
	assert.Equal(t, "new", cfg.Contexts[0].Context.Server)
}

func TestConfig_UpsertServer_Insert(t *testing.T) {
	t.Parallel()
	cfg := &Config{}
	cfg.UpsertServer("local", Server{URL: "http://localhost:8080"})
	require.Len(t, cfg.Servers, 1)
	assert.Equal(t, "local", cfg.Servers[0].Name)
	assert.Equal(t, "http://localhost:8080", cfg.Servers[0].Server.URL)
}

func TestConfig_UpsertServer_Update(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Servers: []NamedServer{{Name: "local", Server: Server{URL: "http://old"}}},
	}
	cfg.UpsertServer("local", Server{URL: "http://new"})
	require.Len(t, cfg.Servers, 1)
	assert.Equal(t, "http://new", cfg.Servers[0].Server.URL)
}

func TestConfig_UpsertUser_Insert(t *testing.T) {
	t.Parallel()
	cfg := &Config{}
	cfg.UpsertUser("admin@local", User{AccessToken: "tok"})
	require.Len(t, cfg.Users, 1)
	assert.Equal(t, "admin@local", cfg.Users[0].Name)
	assert.Equal(t, "tok", cfg.Users[0].User.AccessToken)
}

func TestConfig_UpsertUser_Update(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Users: []NamedUser{{Name: "admin@local", User: User{AccessToken: "old"}}},
	}
	cfg.UpsertUser("admin@local", User{AccessToken: "new"})
	require.Len(t, cfg.Users, 1)
	assert.Equal(t, "new", cfg.Users[0].User.AccessToken)
}

func TestConfig_GetCurrentContext(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		CurrentContext: "admin@local",
		Contexts: []NamedContext{
			{Name: "admin@local", Context: Context{Server: "local", User: "admin@local"}},
		},
	}
	ctx, ok := cfg.GetCurrentContext()
	require.True(t, ok)
	assert.Equal(t, "local", ctx.Server)

	cfg.CurrentContext = "missing"
	_, ok = cfg.GetCurrentContext()
	assert.False(t, ok)
}

func TestConfig_GetServer(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Servers: []NamedServer{{Name: "local", Server: Server{URL: "http://localhost:8080"}}},
	}
	srv, ok := cfg.GetServer("local")
	require.True(t, ok)
	assert.Equal(t, "http://localhost:8080", srv.URL)

	_, ok = cfg.GetServer("missing")
	assert.False(t, ok)
}

func TestConfig_GetUser(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Users: []NamedUser{{Name: "admin@local", User: User{AccessToken: "tok"}}},
	}
	usr, ok := cfg.GetUser("admin@local")
	require.True(t, ok)
	assert.Equal(t, "tok", usr.AccessToken)

	_, ok = cfg.GetUser("missing")
	assert.False(t, ok)
}
