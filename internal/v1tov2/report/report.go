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

// Package report writes the JSON report every phase of openeverest-v1-to-v2
// leaves in the work directory, as <workdir>/<phase>.json.
//
// A report is an envelope, the same for every phase, around the payload of
// the phase: what it found, did or would do. The envelope says which
// cluster and which v1 installation the phase ran against, so that a later
// phase never acts on the report of another cluster.
package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openeverest/openeverest/v2/internal/version"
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

// SchemaVersion is the version of the report's format this build writes and
// reads. It changes when a report written by another build could be read
// wrong.
const SchemaVersion = 1

var (
	// ErrSchemaVersion is the error of Read when the report is of another
	// SchemaVersion.
	ErrSchemaVersion = errors.New("the report is of another schema version")
	// ErrOtherCluster is the error of Read when the report is of another
	// cluster, or of another v1 installation on the cluster.
	ErrOtherCluster = errors.New("the report is of another cluster or installation")
)

// The work directory and the reports can hold names, and later the exported
// v1 state, of the installation, so only their owner may read them.
const (
	dirMode  = 0o700
	fileMode = 0o600
)

// Cluster is the cluster, and the v1 installation on it, a phase ran
// against.
type Cluster struct {
	// Context is the kubeconfig context, "" when the tool ran in a Pod.
	Context string `json:"context"`
	// Server is the URL of the cluster's API server.
	Server string `json:"server"`
	// UID is the UID of the cluster's kube-system namespace, which tells
	// clusters apart whatever the contexts and URLs that reach them.
	UID string `json:"uid"`
	// Namespace and Release are the namespace and the name of the Helm
	// release of the v1 installation, from --namespace and --release.
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
}

// describe names c in errors.
func (c Cluster) describe() string {
	return fmt.Sprintf("the cluster with kube-system UID %s (context %q, server %s)", c.UID, c.Context, c.Server)
}

// Report is the envelope of a phase's report.
type Report struct {
	// SchemaVersion is the version of the report's format, SchemaVersion
	// when this build wrote it.
	SchemaVersion int `json:"schemaVersion"`
	// Tool is the build of openeverest-v1-to-v2 that ran the phase.
	Tool version.Info `json:"tool"`
	// Phase is the name of the phase, e.g. assess.
	Phase string `json:"phase"`
	// Cluster is the cluster and the v1 installation the phase ran
	// against.
	Cluster Cluster `json:"cluster"`
	// StartTime and EndTime are when the phase started and ended, in UTC.
	StartTime time.Time `json:"startTime"`
	EndTime   time.Time `json:"endTime"`
	// Result is the outcome of the phase.
	Result Result `json:"result"`
	// Error is why the phase failed, or what blocks the upgrade.
	Error string `json:"error,omitempty"`
	// Failure details Error in the terms of the error contract, when the
	// phase failed in a step.
	Failure *Failure `json:"failure,omitempty"`
	// Payload is what the phase reports, in a shape of its own.
	Payload any `json:"payload,omitempty"`
}

// New starts the report of a phase that tool starts at start, against
// cluster.
func New(tool version.Info, phase string, cluster Cluster, start time.Time) *Report {
	return &Report{SchemaVersion: SchemaVersion, Tool: tool, Phase: phase, Cluster: cluster, StartTime: start.UTC()}
}

// Finish records that the phase ended at end, with payload and err, the
// error it returned, if any. An error that wraps ErrBlocked means that the
// phase is blocked rather than failed.
func (r *Report) Finish(end time.Time, payload any, err error) {
	r.EndTime = end.UTC()
	r.Payload = payload
	r.Failure = FailureOf(err)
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
// payload into payload, a pointer, unless payload is nil. The report must be
// of cluster, the cluster and v1 installation the caller runs against, and
// of this build's SchemaVersion. The error wraps fs.ErrNotExist when the
// phase has no report, ErrOtherCluster when the report is of another
// cluster or installation, and ErrSchemaVersion when it is of another
// schema version.
func Read(dir, phase string, cluster Cluster, payload any) (*Report, error) {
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
	if err := r.check(path, cluster); err != nil {
		return nil, err
	}
	if payload != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, payload); err != nil {
			return nil, fmt.Errorf("decode the payload of %s: %w", path, err)
		}
		r.Payload = payload
	}
	return r, nil
}

// check returns an error unless r, read from path, is of cluster and of
// this build's SchemaVersion.
func (r *Report) check(path string, cluster Cluster) error {
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: %s is of schema version %d, and this build of the tool reads version %d. "+
			"Run every phase with the same build of the tool, or start over from assess in a new work directory",
			ErrSchemaVersion, path, r.SchemaVersion, SchemaVersion,
		)
	}
	if r.Cluster.UID != cluster.UID {
		return fmt.Errorf("%w: %s is of %s, not of %s, the cluster the tool runs against. "+
			"Use the work directory of this cluster with --workdir, or select the cluster of the report with --kubeconfig or --context",
			ErrOtherCluster, path, r.Cluster.describe(), cluster.describe(),
		)
	}
	if r.Cluster.Namespace != cluster.Namespace || r.Cluster.Release != cluster.Release {
		return fmt.Errorf("%w: %s is of the v1 installation of Helm release %s in %s, not of release %s in %s. "+
			"Pass the --namespace and --release of the report, or use another work directory with --workdir",
			ErrOtherCluster, path, r.Cluster.Release, r.Cluster.Namespace, cluster.Release, cluster.Namespace,
		)
	}
	return nil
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
