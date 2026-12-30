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

// Package planfile is the format of what plan writes to the work directory
// and the later phases read: the lockfile, lock.json, which freezes the
// charts the migration installs, and the plan directory, plan/, which
// holds the v2 objects to create and what each phase will do.
package planfile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// Files and directories of the work directory.
const (
	LockFile  = "lock.json"
	ChartsDir = "charts"
	PlanDir   = "plan"
)

// LockSchemaVersion is the version of the lockfile's format.
const LockSchemaVersion = 1

// ErrChartDigest is the error of VerifyChart when an archive doesn't match
// the lockfile.
// It wraps state.ErrDigest.
var ErrChartDigest = fmt.Errorf("the chart archive doesn't match the lockfile: %w", state.ErrDigest)

// Lock freezes what plan chose: the charts the migration installs, and
// the v1 releases it replaces. switch makes no chart network fetches: it
// installs only the archives of charts/ the lockfile names, after checking
// their digests.
type Lock struct {
	SchemaVersion int            `json:"schemaVersion"`
	Cluster       report.Cluster `json:"cluster"`
	Tool          version.Info   `json:"tool"`
	CreatedAt     time.Time      `json:"createdAt"`
	// Core is the openeverest chart, at the tool's version.
	Core ChartLock `json:"core"`
	// Extensions are the provider and monitoring charts the databases
	// need, in install order.
	Extensions []ChartLock `json:"extensions"`
	V1         V1Lock      `json:"v1"`
	// PlanSHA256 is the hash of the plan directory (see HashPlan).
	PlanSHA256 string `json:"planSha256"`
}

// ChartLock is a chart to install.
type ChartLock struct {
	// Extension is the name of the extension, e.g. pxc; "" for core.
	Extension string `json:"extension,omitempty"`
	// Release is the Helm release name to install it as.
	Release string `json:"release"`
	// Chart is the chart's oci:// reference, or file://<path> for
	// --core-chart.
	Chart   string `json:"chart"`
	Version string `json:"version"`
	// IndexDigest is the digest of the chart's OCI manifest: the one the
	// Hub index lists, for an extension, and the one plan pulled, for the
	// core chart. prepare pulls the chart by it. "" for --core-chart.
	IndexDigest string `json:"indexDigest,omitempty"`
	// ArchiveSHA256 is the hash of the archive, File.
	ArchiveSHA256 string `json:"archiveSha256"`
	// File is the archive's path in the work directory, e.g.
	// charts/openeverest-2.0.0.tgz.
	File            string `json:"file"`
	ProviderName    string `json:"providerName,omitempty"`
	OperatorVersion string `json:"operatorVersion,omitempty"`
	ContractVersion string `json:"contractVersion,omitempty"`
}

// V1Lock is the v1 installation plan found.
type V1Lock struct {
	// Version is the v1 version, e.g. 1.18.0.
	Version string `json:"version"`
	// Releases are the v1 Helm releases: the main one first, then one per
	// DB namespace.
	Releases     []V1Release `json:"releases"`
	DBNamespaces []string    `json:"dbNamespaces"`
	// OLMInstalledByV1 is set when v1 installed OLM, so that finalize may
	// remove its CRDs.
	OLMInstalledByV1 bool `json:"olmInstalledByV1"`
}

// V1Release is a v1 Helm release.
type V1Release struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Revision  int    `json:"revision"`
	Chart     string `json:"chart"`
	Version   string `json:"version"`
	// Record is the Secret of the revision.
	Record kube.ObjRef `json:"record"`
}

// Path returns the path of the chart's archive in workdir.
func (c ChartLock) Path(workdir string) string {
	return filepath.Join(workdir, c.File)
}

// ChartFile returns the path, relative to the work directory, of the
// archive of chart name at version.
func ChartFile(name, version string) string {
	return filepath.ToSlash(filepath.Join(ChartsDir, fmt.Sprintf("%s-%s.tgz", name, version)))
}

// Charts returns every chart of l: the core chart, then the extensions.
func (l *Lock) Charts() []ChartLock {
	return append([]ChartLock{l.Core}, l.Extensions...)
}

// CheckCluster returns an error that wraps report.ErrPrecondition unless
// l was planned for cluster c: a work directory of another cluster or
// installation must not drive this one.
func (l *Lock) CheckCluster(c report.Cluster) error {
	return state.CheckSameCluster("the plan of the work directory", l.Cluster, c)
}

// WriteLock writes l to the work directory.
func WriteLock(workdir string, l *Lock) error {
	if l.SchemaVersion == 0 {
		l.SchemaVersion = LockSchemaVersion
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the lockfile: %w", err)
	}
	if err := state.WriteFile(filepath.Join(workdir, LockFile), append(b, '\n')); err != nil {
		return fmt.Errorf("write the lockfile: %w", err)
	}
	return nil
}

// ReadLock reads the lockfile of the work directory and returns it with
// the hash of its bytes, which the progress record keeps. The error wraps
// fs.ErrNotExist when there is none.
func ReadLock(workdir string) (*Lock, string, error) {
	path := filepath.Join(workdir, LockFile)
	b, err := os.ReadFile(path) //nolint:gosec // the work directory the user chose.
	if err != nil {
		return nil, "", fmt.Errorf("read the lockfile: %w", err)
	}
	l := &Lock{}
	if err := json.Unmarshal(b, l); err != nil {
		return nil, "", fmt.Errorf("decode %s: %w", path, err)
	}
	if l.SchemaVersion != LockSchemaVersion {
		return nil, "", fmt.Errorf("%w: %s is of schema version %d, this build reads %d; run plan again",
			report.ErrPrecondition, path, l.SchemaVersion, LockSchemaVersion,
		)
	}
	return l, sha256Hex(b), nil
}

// VerifyChart checks that the archive of c is in the work directory and
// matches its digest. The error wraps ErrChartDigest when it doesn't
// match, and fs.ErrNotExist when it is missing.
func VerifyChart(workdir string, c ChartLock) error {
	sum, err := FileSHA256(c.Path(workdir))
	if err != nil {
		return fmt.Errorf("chart %s %s: %w", c.Chart, c.Version, err)
	}
	if sum != c.ArchiveSHA256 {
		return fmt.Errorf("%w: %s has sha256 %s, the lockfile says %s", ErrChartDigest, c.File, sum, c.ArchiveSHA256)
	}
	return nil
}

// FileSHA256 returns the hex sha256 of the file at path.
func FileSHA256(path string) (string, error) {
	return state.FileSHA256(path)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
