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

package plan

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

// DefaultCoreChart is the OCI repository of OpenEverest's chart, where the
// Release workflow publishes the chart of every core release, signed,
// under the release's version.
const DefaultCoreChart = "oci://ghcr.io/openeverest/charts/" + helmx.CoreChart

// ChartPuller pulls a chart from an OCI registry: providers.OCICharts.
type ChartPuller interface {
	// Pull returns the archive of the chart at ref, an oci:// reference,
	// of version, and the digest of its manifest, which must be digest
	// unless digest is "".
	Pull(ctx context.Context, ref, version, digest string) ([]byte, string, error)
}

// CoreChart is where the OpenEverest chart the migration installs comes
// from.
type CoreChart struct {
	// Path, when set, is a chart archive or directory to use instead of
	// the published one, for development builds and tests.
	Path string
	// Ref is the chart's OCI repository, DefaultCoreChart by default.
	Ref string
	// Version is the chart's version: the tool's.
	Version string
	// Puller pulls it, unless Path is set.
	Puller ChartPuller
}

// coreChart puts the core chart in the work directory, and returns its
// lock.
func coreChart(ctx context.Context, workdir string, src CoreChart) (planfile.ChartLock, error) {
	if src.Path != "" {
		ch, err := loader.Load(src.Path)
		if err != nil {
			return planfile.ChartLock{}, fmt.Errorf("load the chart of --core-chart: %w", err)
		}
		if ch.Name() != helmx.CoreChart || ch.Metadata.Version == "" || ch.Metadata.AppVersion == "" ||
			strings.HasPrefix(ch.Metadata.AppVersion, "1.") {
			return planfile.ChartLock{}, fmt.Errorf("--core-chart %s is chart %s %s with appVersion %q, not %s with appVersion 2.x",
				src.Path, ch.Name(), ch.Metadata.Version, ch.Metadata.AppVersion, helmx.CoreChart,
			)
		}
		lock := planfile.ChartLock{
			Release: "", Chart: "file://" + src.Path, Version: ch.Metadata.Version,
			File: planfile.ChartFile(ch.Name(), ch.Metadata.Version),
		}
		// A development chart changes without a new version: replace the
		// copy of an earlier plan.
		if err := copyChart(src.Path, lock.Path(workdir), ch); err != nil {
			return planfile.ChartLock{}, fmt.Errorf("keep the chart of --core-chart: %w", err)
		}
		lock.ArchiveSHA256, err = planfile.FileSHA256(lock.Path(workdir))
		return lock, err
	}
	version := strings.TrimPrefix(src.Version, "v")
	if version == "" || strings.HasPrefix(version, "0.0.0") {
		return planfile.ChartLock{}, errors.New("this is a development build of the tool, whose OpenEverest chart isn't " +
			"published: pass the chart to install with --core-chart")
	}
	if src.Puller == nil {
		return planfile.ChartLock{}, errors.New("no registry client to pull the OpenEverest chart with")
	}
	ref := src.Ref
	if ref == "" {
		ref = DefaultCoreChart
	}
	lock := planfile.ChartLock{Chart: ref, Version: version, File: planfile.ChartFile(helmx.CoreChart, version)}
	data, digest, err := src.Puller.Pull(ctx, ref, version, "")
	if err != nil {
		return planfile.ChartLock{}, fmt.Errorf("pull the OpenEverest chart: %w", err)
	}
	lock.IndexDigest = digest
	if err := state.WriteFile(lock.Path(workdir), data); err != nil {
		return planfile.ChartLock{}, fmt.Errorf("keep the chart in the work directory: %w", err)
	}
	if err := checkAppVersion(lock.Path(workdir), version); err != nil {
		return planfile.ChartLock{}, err
	}
	lock.ArchiveSHA256, err = planfile.FileSHA256(lock.Path(workdir))
	return lock, err
}

// checkAppVersion checks that the core chart archive at path carries the
// OpenEverest release version, the tool's: the release a chart carries is
// its appVersion, which the core chart keeps equal to its version. The
// tool selects its chart by version, as Helm does, and refuses one whose
// appVersion says another release.
func checkAppVersion(path, version string) error {
	ch, err := loader.Load(path)
	if err != nil {
		return fmt.Errorf("load the chart %s: %w", path, err)
	}
	if ch.Metadata.AppVersion != version {
		return fmt.Errorf("chart %s %s has appVersion %q, not %s: it carries another OpenEverest release than this tool's",
			ch.Name(), ch.Metadata.Version, ch.Metadata.AppVersion, version,
		)
	}
	return nil
}

// copyChart writes the chart ch, read from src, an archive or a
// directory, to the archive dst.
func copyChart(src, dst string, ch *chart.Chart) error {
	if info, err := os.Stat(src); err == nil && !info.IsDir() {
		data, err := os.ReadFile(src) //nolint:gosec // the chart the user chose.
		if err != nil {
			return err
		}
		return state.WriteFile(dst, data)
	}
	return writeChart(dst, ch)
}

// saveChart keeps ch in the work directory as lock.File, unless it is
// there already, as the provider selection keeps the charts it pulls, and
// sets lock.ArchiveSHA256.
func saveChart(workdir string, lock *planfile.ChartLock, ch *chart.Chart) error {
	p := lock.Path(workdir)
	_, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		err = writeChart(p, ch)
	}
	if err != nil {
		return fmt.Errorf("keep chart %s: %w", ch.Name(), err)
	}
	sum, err := planfile.FileSHA256(p)
	if err != nil {
		return err
	}
	lock.ArchiveSHA256 = sum
	return nil
}

// writeChart writes the archive of ch to p.
func writeChart(p string, ch *chart.Chart) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, state.DirMode); err != nil {
		return err
	}
	saved, err := chartutil.Save(ch, dir)
	if err != nil {
		return err
	}
	if saved != p {
		return os.Rename(saved, p)
	}
	return nil
}

// classes are what a provider or monitoring chart installs that the
// conversion reads: its Provider, BackupClasses and MonitoringClasses.
type classes struct {
	Provider          *oecorev1.Provider
	BackupClasses     []*backupv1.BackupClass
	MonitoringClasses []*monitoringv1.MonitoringClass
}

// renderClasses renders ch with its default values, as release in
// namespace, and returns the classes it installs. Rendering reads nothing
// from the cluster.
func renderClasses(ch *chart.Chart, release, namespace string) (*classes, error) {
	// As helm install does: drop the disabled dependencies, and name the
	// others by their aliases, which templates read in .Chart.Dependencies.
	// It changes ch, which is loaded for this render only.
	if err := chartutil.ProcessDependenciesWithMerge(ch, ch.Values); err != nil {
		return nil, fmt.Errorf("process the dependencies of chart %s %s: %w", ch.Name(), ch.Metadata.Version, err)
	}
	opts := chartutil.ReleaseOptions{Name: release, Namespace: namespace, Revision: 1, IsInstall: true}
	vals, err := chartutil.ToRenderValues(ch, ch.Values, opts, chartutil.DefaultCapabilities)
	if err != nil {
		return nil, fmt.Errorf("render chart %s %s: %w", ch.Name(), ch.Metadata.Version, err)
	}
	rendered, err := engine.Render(ch, vals)
	if err != nil {
		return nil, fmt.Errorf("render chart %s %s: %w", ch.Name(), ch.Metadata.Version, err)
	}
	out := &classes{}
	for name, manifest := range rendered {
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		objs, err := helmx.DecodeManifest(manifest)
		if err != nil {
			return nil, fmt.Errorf("chart %s %s, %s: %w", ch.Name(), ch.Metadata.Version, name, err)
		}
		for _, o := range objs {
			if err := out.add(o); err != nil {
				return nil, fmt.Errorf("chart %s %s: %w", ch.Name(), ch.Metadata.Version, err)
			}
		}
	}
	return out, nil
}

// add adds o to the classes if it is one.
func (c *classes) add(o *unstructured.Unstructured) error {
	gvk := o.GroupVersionKind()
	var into any
	switch {
	case gvk.Group == oecorev1.GroupVersion.Group && gvk.Kind == "Provider":
		c.Provider = &oecorev1.Provider{}
		into = c.Provider
	case gvk.Group == backupv1.GroupVersion.Group && gvk.Kind == "BackupClass":
		bc := &backupv1.BackupClass{}
		c.BackupClasses = append(c.BackupClasses, bc)
		into = bc
	case gvk.Group == monitoringv1.GroupVersion.Group && gvk.Kind == "MonitoringClass":
		mc := &monitoringv1.MonitoringClass{}
		c.MonitoringClasses = append(c.MonitoringClasses, mc)
		into = mc
	default:
		return nil
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, into); err != nil {
		return fmt.Errorf("decode %s %s: %w", gvk.Kind, o.GetName(), err)
	}
	return nil
}
