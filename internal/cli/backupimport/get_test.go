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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const succeededImport = `{
	"metadata": {"name": "old-cluster", "namespace": "everest"},
	"spec": {"classRef": {"name": "psmdb-backup"}, "storageRef": {"name": "my-s3"}},
	"status": {"state": "Succeeded", "discoveredCount": 3, "createdCount": 2}
}`

func TestGet_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		status    int
		body      string
		wantError string
	}{
		{"not found", http.StatusNotFound, message("backupimports not found"), `backup import "old-cluster" not found in namespace "everest"`},
		{"a missing grant", http.StatusForbidden, message("missing backup-imports:read"), "server error: missing backup-imports:read"},
		{"no message", http.StatusInternalServerError, `{}`, `unexpected response fetching backup import "old-cluster": 500`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mux := http.NewServeMux()
			mux.HandleFunc("GET "+importPath, func(w http.ResponseWriter, _ *http.Request) { respond(w, tc.status, tc.body) })

			err := NewGetRunner(Config{Pretty: true}, zap.NewNop().Sugar()).
				Run(t.Context(), GetOptions{Name: "old-cluster", Namespace: "everest", Cluster: "main"}, newServer(t, mux))

			require.ErrorContains(t, err, tc.wantError)
		})
	}
}

func TestGet_Render(t *testing.T) {
	t.Parallel()

	bi := importFromJSON(t, succeededImport)

	var pretty bytes.Buffer
	require.NoError(t, NewGetRunner(Config{Pretty: true}, zap.NewNop().Sugar()).render(&pretty, bi))
	want := `Backup import: old-cluster
Namespace:     everest
Class:         psmdb-backup
Storage:       my-s3
State:         Succeeded
Discovered:    3
Created:       2
Age:           -
Message:       -
`
	assert.Equal(t, want, pretty.String())

	var asJSON bytes.Buffer
	require.NoError(t, NewGetRunner(Config{}, zap.NewNop().Sugar()).render(&asJSON, bi))
	var got struct {
		Status struct {
			CreatedCount int `json:"createdCount"`
		} `json:"status"`
	}
	require.NoError(t, json.Unmarshal(asJSON.Bytes(), &got))
	assert.Equal(t, 2, got.Status.CreatedCount)

	var asYAML bytes.Buffer
	require.NoError(t, NewGetRunner(Config{YAML: true}, zap.NewNop().Sugar()).render(&asYAML, bi))
	assert.Contains(t, asYAML.String(), "\n  createdCount: 2\n")
}
