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

package restore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/client/v2"
)

func newConfigPath(t *testing.T, serverURL string) string {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(serverURL).Save(cfgPath))
	return cfgPath
}

// restoreWithState builds a Restore fixture via JSON (see restoreFromJSON in
// wait_test.go), so it stays valid across Restore schema changes instead of
// hand-spelling the generated anonymous Status struct.
func restoreWithState(t *testing.T, name string, state backupv1.RestoreState) *client.Restore {
	t.Helper()
	statusField := ""
	if state != "" {
		statusField = fmt.Sprintf(`,"status":{"state":%q}`, string(state))
	}
	body := fmt.Sprintf(
		`{"metadata":{"name":%q,"namespace":"everest"},"spec":{"instanceRef":{"name":"my-mongo"},"dataSource":{"type":"Backup","backup":{"backupRef":{"name":"pre-upgrade"}}}}%s}`,
		name, statusField,
	)
	return restoreFromJSON(t, body)
}

func TestRun_HappyPath_GeneratesName(t *testing.T) {
	t.Parallel()

	var gotBody client.Restore
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", ""))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
	}, newConfigPath(t, srv.URL))

	require.NoError(t, err)
	assert.Equal(t, "my-mongo-", gotBody.GenerateName)
	assert.Empty(t, gotBody.Name)
	assert.Equal(t, "my-mongo", gotBody.Spec.InstanceRef.Name)
	assert.Equal(t, backupv1.DataSourceTypeBackup, gotBody.Spec.DataSource.Type)
	require.NotNil(t, gotBody.Spec.DataSource.Backup)
	assert.Equal(t, "pre-upgrade", gotBody.Spec.DataSource.Backup.BackupRef.Name)
}

func TestRun_ExplicitName(t *testing.T) {
	t.Parallel()

	var gotBody client.Restore
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&gotBody))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "restore-from-backup", ""))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Name:      "restore-from-backup",
		Cluster:   "main",
	}, newConfigPath(t, srv.URL))

	require.NoError(t, err)
	assert.Equal(t, "restore-from-backup", gotBody.Name)
}

func TestRun_Conflict_ReturnsFriendlyError(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Name:      "restore-from-backup",
		Cluster:   "main",
	}, newConfigPath(t, srv.URL))

	require.Error(t, err)
	assert.Contains(t, err.Error(), `restore "restore-from-backup" already exists in namespace "everest"`)
}

func TestRun_Forbidden_SaysWhatIsMissing(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"reason": "Forbidden", "message": "insufficient permissions for performing the operation: missing restores:create:main/everest/my-mongo"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Backup:    "my-backup",
		Namespace: "everest",
		Cluster:   "main",
	}, newConfigPath(t, srv.URL))

	require.EqualError(t, err, "server error: insufficient permissions for performing the operation: missing restores:create:main/everest/my-mongo")
}

func TestRun_Wait_SucceedsOnTerminalState(t *testing.T) {
	t.Parallel()

	var getCalls int
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", ""))
	})
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores/my-mongo-abcde", func(w http.ResponseWriter, _ *http.Request) {
		getCalls++
		state := backupv1.RestoreStateRunning
		if getCalls >= 2 {
			state = backupv1.RestoreStateSucceeded
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", state))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
		Wait:      true,
		Timeout:   10 * time.Second,
	}, newConfigPath(t, srv.URL))

	require.NoError(t, err)
	assert.GreaterOrEqual(t, getCalls, 2)
}

func TestRun_Wait_FailsOnFailedState(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", ""))
	})
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores/my-mongo-abcde", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		r := restoreWithState(t, "my-mongo-abcde", backupv1.RestoreStateFailed)
		msg := "target instance rejected the restore payload"
		r.Status.Message = msg
		_ = json.NewEncoder(w).Encode(r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
		Wait:      true,
		Timeout:   10 * time.Second,
	}, newConfigPath(t, srv.URL))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "target instance rejected the restore payload")
}

func TestRun_Wait_RetriesTransientFetchError(t *testing.T) {
	t.Parallel()

	// First poll returns 500 (transient), second returns Succeeded — the wait
	// must retry rather than fail on the transient status.
	var getCalls int
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", ""))
	})
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores/my-mongo-abcde", func(w http.ResponseWriter, _ *http.Request) {
		getCalls++
		if getCalls == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", "Succeeded"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
		Wait:      true,
		Timeout:   10 * time.Second,
	}, newConfigPath(t, srv.URL))

	require.NoError(t, err)
	assert.GreaterOrEqual(t, getCalls, 2)
}

func TestRun_JSONErrorsOnEmptyCreateBody(t *testing.T) {
	t.Parallel()

	// 201 with no parseable body must error rather than emit empty stdout.
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: false}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
	}, newConfigPath(t, srv.URL))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected response creating restore")
}

func TestRun_Wait_TimesOut(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", ""))
	})
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/restores/my-mongo-abcde", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(restoreWithState(t, "my-mongo-abcde", "Running"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cr := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar())
	err := cr.Run(context.Background(), CreateOptions{
		Instance:  "my-mongo",
		Namespace: "everest",
		Backup:    "pre-upgrade",
		Cluster:   "main",
		Wait:      true,
		Timeout:   3 * time.Second,
	}, newConfigPath(t, srv.URL))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
}
