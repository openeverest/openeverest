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

package backupimport

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli/config"
)

const (
	importsPath = "/v1/clusters/main/namespaces/everest/backup-imports"
	importPath  = importsPath + "/old-cluster"
)

func newConfigPath(t *testing.T, serverURL string) string {
	t.Helper()
	server := strings.TrimPrefix(serverURL, "http://")
	user := "admin@" + server
	cfg := &config.Config{
		APIVersion:     "config.openeverest.io/v1",
		Kind:           "ClientConfig",
		CurrentContext: user,
		Contexts:       []config.NamedContext{{Name: user, Context: config.Context{Server: server, User: user}}},
		Servers:        []config.NamedServer{{Name: server, Server: config.Server{URL: serverURL}}},
		Users: []config.NamedUser{{Name: user, User: config.User{
			AccessToken:  "test-token",
			RefreshToken: "rt-test",
			ExpiresAt:    time.Now().Add(time.Hour),
		}}},
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, cfg.Save(path))
	return path
}

// newServer serves mux and returns the path of a CLI config that points to it.
func newServer(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return newConfigPath(t, srv.URL)
}

func respond(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func message(msg string) string {
	return fmt.Sprintf(`{"message":%q}`, msg)
}

func importFromJSON(t *testing.T, body string) *client.BackupImport {
	t.Helper()
	var bi client.BackupImport
	require.NoError(t, json.Unmarshal([]byte(body), &bi))
	return &bi
}
