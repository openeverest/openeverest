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

package report

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/pkg/version"
)

type payload struct {
	Databases []string `json:"databases"`
}

func testTool() version.Info {
	return version.Info{ProjectName: "everest-v1-to-v2", Version: "v2.0.0", FullCommit: "abc"}
}

func TestWriteRead(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 14, 18, 0, 0, 0, time.FixedZone("CET", 3600))
	testCases := []struct {
		name       string
		payload    any
		err        error
		wantResult Result
		wantError  string
		wantJSON   string
	}{
		{
			name:       "succeeded",
			payload:    payload{Databases: []string{"everest/mig-pxc"}},
			wantResult: Succeeded,
			wantJSON: `{
				"tool": {"projectName": "everest-v1-to-v2", "version": "v2.0.0", "fullCommit": "abc"},
				"phase": "assess",
				"startTime": "2026-12-14T17:00:00Z",
				"endTime": "2026-12-14T17:00:05Z",
				"result": "succeeded",
				"payload": {"databases": ["everest/mig-pxc"]}
			}`,
		},
		{
			name:       "failed with what it found",
			payload:    payload{Databases: []string{"everest/mig-pxc"}},
			err:        errors.New("list DatabaseCluster in everest-b: forbidden"),
			wantResult: Failed,
			wantError:  "list DatabaseCluster in everest-b: forbidden",
			wantJSON: `{
				"tool": {"projectName": "everest-v1-to-v2", "version": "v2.0.0", "fullCommit": "abc"},
				"phase": "assess",
				"startTime": "2026-12-14T17:00:00Z",
				"endTime": "2026-12-14T17:00:05Z",
				"result": "failed",
				"error": "list DatabaseCluster in everest-b: forbidden",
				"payload": {"databases": ["everest/mig-pxc"]}
			}`,
		},
		{
			name:       "blocked",
			payload:    payload{Databases: []string{"everest/mig-pxc"}},
			err:        fmt.Errorf("%w by 2 blockers", ErrBlocked),
			wantResult: Blocked,
			wantError:  "the upgrade is blocked by 2 blockers",
			wantJSON: `{
				"tool": {"projectName": "everest-v1-to-v2", "version": "v2.0.0", "fullCommit": "abc"},
				"phase": "assess",
				"startTime": "2026-12-14T17:00:00Z",
				"endTime": "2026-12-14T17:00:05Z",
				"result": "blocked",
				"error": "the upgrade is blocked by 2 blockers",
				"payload": {"databases": ["everest/mig-pxc"]}
			}`,
		},
		{
			name:       "failed without a payload",
			err:        errors.New("load kubeconfig"),
			wantResult: Failed,
			wantError:  "load kubeconfig",
			wantJSON: `{
				"tool": {"projectName": "everest-v1-to-v2", "version": "v2.0.0", "fullCommit": "abc"},
				"phase": "assess",
				"startTime": "2026-12-14T17:00:00Z",
				"endTime": "2026-12-14T17:00:05Z",
				"result": "failed",
				"error": "load kubeconfig"
			}`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "workdir")

			r := New(testTool(), "assess", start)
			r.Finish(start.Add(5*time.Second), tc.payload, tc.err)
			path, err := Write(dir, r)
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(dir, "assess.json"), path)
			assert.Equal(t, path, Path(dir, "assess"))

			b, err := os.ReadFile(path) //nolint:gosec // the test's own file.
			require.NoError(t, err)
			assert.JSONEq(t, tc.wantJSON, string(b))
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(fileMode), info.Mode().Perm())
			info, err = os.Stat(dir)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(dirMode), info.Mode().Perm())

			var p payload
			got, err := Read(dir, "assess", &p)
			require.NoError(t, err)
			assert.Equal(t, testTool(), got.Tool)
			assert.Equal(t, "assess", got.Phase)
			assert.Equal(t, start.UTC(), got.StartTime)
			assert.Equal(t, start.Add(5*time.Second).UTC(), got.EndTime)
			assert.Equal(t, tc.wantResult, got.Result)
			assert.Equal(t, tc.wantError, got.Error)
			if tc.payload == nil {
				assert.Nil(t, got.Payload)
				assert.Empty(t, p.Databases)
			} else {
				assert.Equal(t, &p, got.Payload)
				assert.Equal(t, tc.payload, p)
			}
		})
	}
}

func TestWriteReplaces(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, dbs := range [][]string{{"a", "b"}, {"c"}} {
		r := New(testTool(), "plan", time.Now())
		r.Finish(time.Now(), payload{Databases: dbs}, nil)
		_, err := Write(dir, r)
		require.NoError(t, err)
	}

	var p payload
	_, err := Read(dir, "plan", &p)
	require.NoError(t, err)
	assert.Equal(t, []string{"c"}, p.Databases)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary file is left behind")
	assert.Equal(t, "plan.json", entries[0].Name())
}

func TestReadWithoutPayload(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	r := New(testTool(), "plan", time.Now())
	r.Finish(time.Now(), payload{Databases: []string{"a"}}, nil)
	_, err := Write(dir, r)
	require.NoError(t, err)

	got, err := Read(dir, "plan", nil)
	require.NoError(t, err)
	assert.Equal(t, Succeeded, got.Result)
	assert.Nil(t, got.Payload)
}

func TestErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := Read(dir, "switch", nil)
	require.ErrorIs(t, err, fs.ErrNotExist)

	_, err = Write(dir, &Report{})
	require.Error(t, err)

	r := New(testTool(), "plan", time.Now())
	r.Finish(time.Now(), func() {}, nil)
	_, err = Write(dir, r)
	require.Error(t, err, "a payload that isn't JSON")

	require.NoError(t, os.WriteFile(Path(dir, "adopt"), []byte("{"), fileMode))
	_, err = Read(dir, "adopt", nil)
	require.Error(t, err)

	notADir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notADir, nil, fileMode))
	_, err = Write(notADir, New(testTool(), "plan", time.Now()))
	require.Error(t, err)
}
