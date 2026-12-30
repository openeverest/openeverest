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
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/client/v2"
)

func TestList_ServerErrorMessage(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+importsPath, func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusNotFound, message("namespace everest not found"))
	})

	err := NewListRunner(Config{Pretty: true}, zap.NewNop().Sugar()).
		Run(t.Context(), ListOptions{Namespace: "everest", Cluster: "main"}, newServer(t, mux))

	require.EqualError(t, err, "server error: namespace everest not found")
}

func TestList_Render(t *testing.T) {
	t.Parallel()

	imports := []client.BackupImport{
		*importFromJSON(t, succeededImport),
		*importFromJSON(t, `{"metadata":{"name":"new"}}`),
	}

	var pretty bytes.Buffer
	require.NoError(t, NewListRunner(Config{Pretty: true}, zap.NewNop().Sugar()).render(&pretty, imports))
	lines := strings.Split(strings.TrimSpace(pretty.String()), "\n")
	require.Len(t, lines, 3)
	assert.Equal(t, []string{"NAME", "NAMESPACE", "CLASS", "STORAGE", "STATE", "DISCOVERED", "CREATED", "AGE", "MESSAGE"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"old-cluster", "everest", "psmdb-backup", "my-s3", "Succeeded", "3", "2", "-", "-"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"new", "-", "-", "-", "-", "0", "0", "-", "-"}, strings.Fields(lines[2]))

	var asJSON bytes.Buffer
	require.NoError(t, NewListRunner(Config{}, zap.NewNop().Sugar()).render(&asJSON, imports))
	var got []client.BackupImport
	require.NoError(t, json.Unmarshal(asJSON.Bytes(), &got))
	assert.Len(t, got, 2)
}

func TestShortMessage(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "access denied: check the credentials", shortMessage("access denied:\n  check the credentials\n"))
	assert.Equal(t, strings.Repeat("é", maxListMessageLen), shortMessage(strings.Repeat("é", maxListMessageLen)))
	assert.Equal(t, strings.Repeat("é", maxListMessageLen-3)+"...", shortMessage(strings.Repeat("é", maxListMessageLen+1)))
}
