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
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli/wait"
)

const createdImport = `{"metadata":{"name":"old-cluster"}}`

func createOptions() CreateOptions {
	return CreateOptions{
		Namespace:     "everest",
		Name:          "old-cluster",
		BackupClass:   "psmdb-backup",
		BackupStorage: "my-s3",
		Cluster:       "main",
	}
}

func TestCreate_RequestBody(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		importName       string
		wantName         string
		wantGenerateName string
	}{
		{name: "explicit name", importName: "old-cluster", wantName: "old-cluster"},
		{name: "name generated from the storage", wantGenerateName: "my-s3-"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var got client.BackupImport
			mux := http.NewServeMux()
			mux.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
				respond(w, http.StatusCreated, createdImport)
			})
			opts := createOptions()
			opts.Name = tc.importName

			err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).Run(t.Context(), opts, newServer(t, mux))

			require.NoError(t, err)
			assert.Equal(t, tc.wantName, got.Name)
			assert.Equal(t, tc.wantGenerateName, got.GenerateName)
			assert.Equal(t, "psmdb-backup", got.Spec.ClassRef.Name)
			assert.Equal(t, "my-s3", got.Spec.StorageRef.Name)
		})
	}
}

func TestCreate_ServerErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		status    int
		body      string
		unnamed   bool
		wantError string
	}{
		{
			name:      "the name is taken",
			status:    http.StatusConflict,
			body:      message("already exists"),
			wantError: `backup import "old-cluster" already exists in namespace "everest"`,
		},
		{
			name:      "a conflict on a generated name",
			status:    http.StatusConflict,
			body:      message("try again"),
			unnamed:   true,
			wantError: "server error: try again",
		},
		{
			name:      "a missing grant",
			status:    http.StatusForbidden,
			body:      message("missing backup-storages:read"),
			wantError: "server error: missing backup-storages:read",
		},
		{
			name:      "a class that does not support imports",
			status:    http.StatusUnprocessableEntity,
			body:      message("does not support backup import"),
			wantError: "server error: does not support backup import",
		},
		{
			name:      "an unknown namespace",
			status:    http.StatusNotFound,
			body:      message("namespace not found"),
			wantError: "server error: namespace not found",
		},
		{
			name:      "no message",
			status:    http.StatusInternalServerError,
			body:      `{}`,
			wantError: "unexpected response creating backup import: 500",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mux := http.NewServeMux()
			mux.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, _ *http.Request) {
				respond(w, tc.status, tc.body)
			})
			opts := createOptions()
			if tc.unnamed {
				opts.Name = ""
			}

			err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).Run(t.Context(), opts, newServer(t, mux))

			require.ErrorContains(t, err, tc.wantError)
		})
	}
}

// waitServer accepts a create and answers each poll with the next of
// statuses, repeating the last one.
func waitServer(t *testing.T, statuses ...string) string {
	t.Helper()
	var polls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusCreated, createdImport)
	})
	mux.HandleFunc("GET "+importPath, func(w http.ResponseWriter, _ *http.Request) {
		i := min(int(polls.Add(1)), len(statuses)) - 1
		respond(w, http.StatusOK, `{"metadata":{"name":"old-cluster"},"status":`+statuses[i]+`}`)
	})
	return newServer(t, mux)
}

// TestCreate_Wait_ErrorIsRetried covers a storage that cannot be read at
// first: the wait goes on, and says why, until the retry succeeds.
func TestCreate_Wait_ErrorIsRetried(t *testing.T) {
	t.Parallel()

	cfgPath := waitServer(
		t,
		`{"state":"Error","message":"failed to import backups: access denied"}`,
		`{"state":"Succeeded","discoveredCount":3,"createdCount":2}`,
	)
	core, logs := observer.New(zapcore.InfoLevel)
	opts := createOptions()
	opts.Wait, opts.Timeout = true, 30*time.Second

	require.NoError(t, NewCreateRunner(Config{}, zap.New(core).Sugar()).Run(t.Context(), opts, cfgPath))
	assert.Equal(t, 1, logs.FilterMessageSnippet("Error: failed to import backups: access denied").Len())
}

func TestCreate_Wait_Failed(t *testing.T) {
	t.Parallel()

	opts := createOptions()
	opts.Wait, opts.Timeout = true, 30*time.Second

	err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).
		Run(t.Context(), opts, waitServer(t, `{"state":"Failed","message":"no such bucket"}`))

	var failed *wait.FailedError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, "backup import entered the Failed state: no such bucket", failed.Message)
}

func TestCreate_Wait_Timeout(t *testing.T) {
	t.Parallel()

	opts := createOptions()
	opts.Wait, opts.Timeout = true, time.Second

	err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).
		Run(t.Context(), opts, waitServer(t, `{"state":"Pending","message":"backup storage my-s3 not found"}`))

	require.ErrorIs(t, err, wait.ErrTimeout)
}

func TestCreate_Wait_Cancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusCreated, createdImport)
	})
	mux.HandleFunc("GET "+importPath, func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		respond(w, http.StatusOK, `{"status":{"state":"Running"}}`)
	})
	opts := createOptions()
	opts.Wait, opts.Timeout = true, 30*time.Second

	err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).Run(ctx, opts, newServer(t, mux))

	require.ErrorIs(t, err, context.Canceled)
}

func TestCreate_Wait_DeletedMeanwhile(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+importsPath, func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusCreated, createdImport)
	})
	opts := createOptions()
	opts.Wait, opts.Timeout = true, 30*time.Second

	err := NewCreateRunner(Config{Pretty: true}, zap.NewNop().Sugar()).Run(t.Context(), opts, newServer(t, mux))

	require.ErrorContains(t, err, `backup import "old-cluster" no longer exists`)
}

func TestBackupImportCondition(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		body        string
		wantOutcome wait.Outcome
		wantMessage string
	}{
		{"no status yet", `{}`, wait.Pending, "-"},
		{"pending", `{"status":{"state":"Pending","message":"backup class pbm not found"}}`, wait.Pending, "Pending: backup class pbm not found"},
		{"running", `{"status":{"state":"Running"}}`, wait.Pending, "Running"},
		{"error is retried", `{"status":{"state":"Error","message":"timeout"}}`, wait.Pending, "Error: timeout"},
		{"succeeded", `{"status":{"state":"Succeeded"}}`, wait.Succeeded, "Succeeded"},
		{"failed without a message", `{"status":{"state":"Failed"}}`, wait.Failed, "backup import entered the Failed state"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outcome, msg := backupImportCondition(importFromJSON(t, tc.body))
			assert.Equal(t, tc.wantOutcome, outcome)
			assert.Equal(t, tc.wantMessage, msg)
		})
	}
}
