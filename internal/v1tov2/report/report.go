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

// Package report writes the JSON report every phase of everest-v1-to-v2
// leaves in the work directory, as <workdir>/<phase>.json.
//
// A report is an envelope, the same for every phase, around the payload of
// the phase: what it found, did or would do.
package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openeverest/openeverest/v2/pkg/version"
)

// Result is the outcome of a phase.
type Result string

const (
	// Succeeded means that the phase did everything it had to.
	Succeeded Result = "succeeded"
	// Failed means that the phase stopped on an error, recorded in the
	// report. Whatever the phase found until then is in the payload.
	Failed Result = "failed"
	// Blocked means that the phase found what blocks the upgrade, which its
	// payload details.
	Blocked Result = "blocked"
)

// ErrBlocked is the error of a phase that found what blocks the upgrade.
// Phases wrap it, and the error is then the report's Error.
var ErrBlocked = errors.New("the upgrade is blocked")

// The work directory and the reports can hold names, and later the exported
// v1 state, of the installation, so only their owner may read them.
const (
	dirMode  = 0o700
	fileMode = 0o600
)

// Report is the envelope of a phase's report.
type Report struct {
	// Tool is the build of everest-v1-to-v2 that ran the phase.
	Tool version.Info `json:"tool"`
	// Phase is the name of the phase, e.g. assess.
	Phase string `json:"phase"`
	// StartTime and EndTime are when the phase started and ended, in UTC.
	StartTime time.Time `json:"startTime"`
	EndTime   time.Time `json:"endTime"`
	// Result is the outcome of the phase.
	Result Result `json:"result"`
	// Error is why the phase failed, or what blocks the upgrade.
	Error string `json:"error,omitempty"`
	// Payload is what the phase reports, in a shape of its own.
	Payload any `json:"payload,omitempty"`
}

// New starts the report of a phase that tool starts at start.
func New(tool version.Info, phase string, start time.Time) *Report {
	return &Report{Tool: tool, Phase: phase, StartTime: start.UTC()}
}

// Finish records that the phase ended at end, with payload and err, the
// error it returned, if any. An error that wraps ErrBlocked means that the
// phase is blocked rather than failed.
func (r *Report) Finish(end time.Time, payload any, err error) {
	r.EndTime = end.UTC()
	r.Payload = payload
	switch {
	case err == nil:
		r.Result, r.Error = Succeeded, ""
	case errors.Is(err, ErrBlocked):
		r.Result, r.Error = Blocked, err.Error()
	default:
		r.Result, r.Error = Failed, err.Error()
	}
}

// Path returns the path of the report of phase in the work directory dir.
func Path(dir, phase string) string {
	return filepath.Join(dir, phase+".json")
}

// Write writes r to the work directory dir, which it creates if needed, and
// returns the report's path. It replaces the report of an earlier run of the
// phase in one step, so that a report is never left half written.
func Write(dir string, r *Report) (string, error) {
	if r.Phase == "" {
		return "", errors.New("the report has no phase")
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode the %s report: %w", r.Phase, err)
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", fmt.Errorf("create the work directory: %w", err)
	}
	path := Path(dir, r.Phase)
	if err := writeFile(path, append(b, '\n')); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// Read reads the report of phase from the work directory dir, decoding its
// payload into payload, a pointer, unless payload is nil. The error wraps
// fs.ErrNotExist when the phase has no report.
func Read(dir, phase string, payload any) (*Report, error) {
	path := Path(dir, phase)
	b, err := os.ReadFile(path) //nolint:gosec // path is the work directory the user chose.
	if err != nil {
		return nil, fmt.Errorf("read the %s report: %w", phase, err)
	}
	var raw json.RawMessage
	r := &Report{Payload: &raw}
	if err := json.Unmarshal(b, r); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	r.Payload = nil
	if payload != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, payload); err != nil {
			return nil, fmt.Errorf("decode the payload of %s: %w", path, err)
		}
		r.Payload = payload
	}
	return r, nil
}

func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, fileMode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
