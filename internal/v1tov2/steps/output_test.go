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

package steps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitFor(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		polls   int
		err     error
		timeout time.Duration
		wantErr string
		wantOut []string
	}{
		{name: "done at once", polls: 0},
		{
			name: "done later", polls: 3, timeout: time.Second,
			wantOut: []string{"  waiting for the operator to go: 1 left (0:00 of 1s)", "  the operator to go: done after"},
		},
		{
			name: "timeout", polls: 1000, timeout: 100 * time.Millisecond,
			wantErr: "timed out after 100ms waiting for the operator to go; last status: 1 left",
		},
		{
			name: "error", polls: 1, err: errors.New("connection refused"), timeout: 100 * time.Millisecond,
			wantErr: "timed out after 100ms waiting for the operator to go; last status: error: connection refused",
		},
		{
			// The last poll, refused for the deadline, isn't a status.
			name: "deadline error", polls: 1000, timeout: 100 * time.Millisecond,
			err:     errors.New("list the pods: client rate limiter Wait returned an error: rate: Wait(n=1) would exceed context deadline"),
			wantErr: "timed out after 100ms waiting for the operator to go; last status: 1 left",
		},
		{
			name: "deadline exceeded", polls: 1000, timeout: 100 * time.Millisecond, err: fmt.Errorf("list the pods: %w", context.DeadlineExceeded),
			wantErr: "timed out after 100ms waiting for the operator to go; last status: 1 left",
		},
		{name: "stop", polls: 1, err: StopWaiting(errors.New("forbidden")), timeout: time.Second, wantErr: "wait for the operator to go: stop waiting: forbidden"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			sc := &Context{Out: NewPrinter(&out, false, nil)}
			polls := 0
			err := WaitFor(t.Context(), sc, "the operator to go", tc.timeout, 5*time.Millisecond,
				func(context.Context) (bool, string, error) {
					polls++
					if polls > 1 && tc.err != nil {
						return false, "", tc.err
					}
					return polls > tc.polls, "1 left", nil
				},
			)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			for _, want := range tc.wantOut {
				assert.Contains(t, out.String(), want)
			}
			if tc.polls == 0 {
				assert.Empty(t, out.String(), "a condition met at once prints nothing")
			}
		})
	}
}

func TestPrinterStatus(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	p := NewPrinter(&out, false, nil)
	p.statusEvery = time.Hour
	p.Statusf(true, "waiting: %d left", 3)
	p.Statusf(false, "waiting: %d left", 2)
	p.Statusf(true, "waiting: %d left", 1)
	assert.Equal(t, "  waiting: 3 left\n  waiting: 1 left\n", out.String(), "without a TTY, at most one status per interval unless forced")

	out.Reset()
	tty := NewPrinter(&out, true, nil)
	tty.Statusf(false, "waiting: 2 left")
	tty.Statusf(false, "waiting: 1 left")
	tty.Printf("done")
	assert.Equal(t, "\r\033[K  waiting: 2 left\r\033[K  waiting: 1 left\ndone\n", out.String(), "a TTY refreshes the status in place")
}

func TestDebugLog(t *testing.T) {
	t.Parallel()

	workdir := t.TempDir()
	log, err := OpenDebugLog(workdir, "adopt/db-a/x", time.Date(2026, 12, 20, 14, 2, 3, 0, time.UTC))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(workdir, "logs", "adopt_db-a_x-20261220T140203Z.log"), log.Path())

	var out bytes.Buffer
	p := NewPrinter(&out, false, log)
	p.Step("switch", 1, 13, "Snapshot the pods")
	log.Printf("GET /api/v1/pods 200 3ms")
	require.NoError(t, log.Close())
	log.Printf("after close: dropped")
	require.NoError(t, log.Close())

	b, err := os.ReadFile(log.Path())
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	require.Len(t, lines, 2)
	assert.True(t, strings.HasSuffix(lines[0], " [switch 1/13] Snapshot the pods"))
	assert.True(t, strings.HasSuffix(lines[1], " GET /api/v1/pods 200 3ms"))
	fi, err := os.Stat(log.Path())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	var nilLog *DebugLog
	nilLog.Printf("ignored")
	assert.Empty(t, nilLog.Path())
	require.NoError(t, nilLog.Close())
}

func TestFormatDuration(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "41s", FormatDuration(41*time.Second+300*time.Millisecond))
	assert.Equal(t, "2m5s", FormatDuration(125*time.Second))
	assert.Equal(t, "14ms", FormatDuration(14*time.Millisecond))
	assert.Equal(t, "0:42", clock(42*time.Second))
	assert.Equal(t, "5:00", clock(5*time.Minute))
}
