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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// LogsDir is the directory of the debug logs in the work directory.
const LogsDir = "logs"

// DebugLog is the debug log of a phase, always written to the work
// directory: every step event, every request to the API server and Helm's
// log, never a request's or a response's body. A nil *DebugLog discards.
type DebugLog struct {
	mu   sync.Mutex
	f    *os.File
	path string
}

// OpenDebugLog creates the debug log of phase in workdir:
// logs/<phase>-<UTC time>.log, readable only by its owner.
func OpenDebugLog(workdir, phase string, now time.Time) (*DebugLog, error) {
	dir := filepath.Join(workdir, LogsDir)
	if err := os.MkdirAll(dir, state.DirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	name := fmt.Sprintf("%s-%s.log", strings.ReplaceAll(phase, "/", "_"), now.UTC().Format("20060102T150405Z"))
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, state.FileMode) //nolint:gosec // the work directory the user chose.
	if err != nil {
		return nil, fmt.Errorf("create the debug log: %w", err)
	}
	return &DebugLog{f: f, path: path}, nil
}

// Path returns the path of the log, "" for a nil log.
func (l *DebugLog) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Printf writes a line to the log, after the time.
func (l *DebugLog) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	line := strings.TrimRight(fmt.Sprintf(format, args...), "\n")
	_, _ = fmt.Fprintf(l.f, "%s %s\n", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), line)
}

// Close closes the log. Writing to it afterwards does nothing.
func (l *DebugLog) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
