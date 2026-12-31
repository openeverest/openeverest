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

//go:build e2e

package compat_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// coreRelease is an OpenEverest release as its chart describes it: what
// its CRDs carry, and what a release's Chart.yaml records from them.
type coreRelease struct {
	// Version is the release, the openeverest.io/version label of its CRDs
	// and the appVersion of its charts.
	Version string
	// Min and Current are its window, [Min, Current].
	Min, Current string
	// UpgradableFrom lists the releases it upgrades in place from; empty,
	// it needs a fresh install.
	UpgradableFrom []string
}

func (r coreRelease) String() string { return "OpenEverest " + r.Version }

// The directories of the openeverest chart and of the openeverest-crds
// chart, which users install as its own release to upgrade the CRDs, side by
// side in a directory of charts.
const (
	coreChartDir = "openeverest"
	crdsChartDir = "openeverest-crds"
)

// crdsChart is the openeverest-crds chart next to the openeverest chart dir.
func crdsChart(dir string) string { return filepath.Join(filepath.Dir(dir), crdsChartDir) }

// buildChart copies the dev chart src, and the openeverest-crds chart next
// to it, to dst, and stamps them as release r, the way a chart release does
// (prepare-chart, annotate-chart with UPGRADE_CHECK=true): every CRD
// carries r's version and window, and the openeverest and openeverest-crds
// charts r's version and, in their annotations, its window. Only the dev
// charts' metadata changes: the CRD schemas, templates and images stay those
// under test. It returns the copy of the openeverest chart.
//
// It replaces the stamps the dev chart's CRDs carry and fails when one is
// missing, so a chart that stops shipping them fails the suite rather than
// being stamped by it.
func buildChart(src, dst string, r coreRelease) (string, error) {
	// The chart's crds/ links to the openeverest-crds templates next to it;
	// CopyFS keeps the links, so they point to the copy's stamped templates.
	for _, dir := range []struct{ from, to string }{
		{src, coreChartDir},
		{crdsChart(src), crdsChartDir},
	} {
		if err := os.CopyFS(filepath.Join(dst, dir.to), os.DirFS(dir.from)); err != nil {
			return "", fmt.Errorf("copy the dev chart %s: %w", dir.to, err)
		}
	}
	if err := stampCharts(dst, r); err != nil {
		return "", err
	}
	return filepath.Join(dst, coreChartDir), nil
}

// stampCharts stamps the charts in dir as release r, for buildChart.
func stampCharts(dir string, r coreRelease) error {
	chart, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = chart.Close() }()
	crds, err := fs.Glob(chart.FS(), crdsChartDir+"/templates/*.yaml")
	if err != nil {
		return err
	}
	if len(crds) == 0 {
		return fmt.Errorf("no CRDs in %s/templates", crdsChartDir)
	}
	for _, crd := range crds {
		if err := stampCRD(chart, crd, r); err != nil {
			return fmt.Errorf("stamp %s: %w", filepath.Base(crd), err)
		}
	}
	for _, chartYAML := range []string{coreChartDir + "/Chart.yaml", crdsChartDir + "/Chart.yaml"} {
		if err := stampChartYAML(chart, chartYAML, r); err != nil {
			return fmt.Errorf("stamp %s: %w", chartYAML, err)
		}
	}
	return nil
}

// stamps are the keys a release's CRDs and Chart.yaml annotations carry.
func (r coreRelease) stamps() map[string]string {
	return map[string]string{
		contract.CoreVersionKey:           r.Version,
		contract.VersionAnnotation:        r.Current,
		contract.MinVersionAnnotation:     r.Min,
		contract.UpgradableFromAnnotation: strings.Join(r.UpgradableFrom, ","),
	}
}

// stampCRD sets r's version and window on the CRD manifest at path. It
// edits only the lines of metadata, before spec, so the schema stays byte
// for byte what the dev chart ships.
func stampCRD(chart *os.Root, path string, r coreRelease) error {
	b, err := chart.ReadFile(path)
	if err != nil {
		return err
	}
	header, body, found := strings.Cut(string(b), "\nspec:")
	if !found {
		return errors.New("no spec")
	}
	for key, value := range r.stamps() {
		line := regexp.MustCompile(`(?m)^(\s+` + regexp.QuoteMeta(key) + `:)[^\n]*$`)
		if n := len(line.FindAllStringIndex(header, -1)); n != 1 {
			return fmt.Errorf("its metadata has %s %d times, not once", key, n)
		}
		header = line.ReplaceAllString(header, "${1} "+strconv.Quote(value))
	}
	return chart.WriteFile(path, []byte(header+"\nspec:"+body), 0o600)
}

// stampChartYAML sets version and appVersion of the Chart.yaml at path to
// r's version and adds r's stamps to its annotations, as annotate-chart
// does.
func stampChartYAML(chart *os.Root, path string, r coreRelease) error {
	b, err := chart.ReadFile(path)
	if err != nil {
		return err
	}
	var meta map[string]any
	if err := yaml.Unmarshal(b, &meta); err != nil {
		return err
	}
	meta["version"] = r.Version
	meta["appVersion"] = r.Version
	annotations, _ := meta["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
	}
	for k, v := range r.stamps() {
		annotations[k] = v
	}
	meta["annotations"] = annotations
	out, err := yaml.Marshal(meta)
	if err != nil {
		return err
	}
	return chart.WriteFile(path, out, 0o600)
}

// coreCRDs lists the core CRDs the cluster has: those of an openeverest.io
// group carrying the openeverest.io/crd label, which the upgrade check
// reads the installed release from.
func coreCRDs(ctx context.Context) ([]apiextensionsv1.CustomResourceDefinition, error) {
	list := &apiextensionsv1.CustomResourceDefinitionList{}
	if err := k8s.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list CRDs: %w", err)
	}
	var crds []apiextensionsv1.CustomResourceDefinition
	for _, crd := range list.Items {
		if _, core := crd.Labels[contract.CoreCRDLabel]; core && strings.HasSuffix(crd.Spec.Group, ".openeverest.io") {
			crds = append(crds, crd)
		}
	}
	return crds, nil
}

// publishes returns nil when every core CRD in the cluster publishes r,
// with providers.core.openeverest.io among them, and otherwise says which
// does not.
func publishes(ctx context.Context, r coreRelease) error {
	crds, err := coreCRDs(ctx)
	if err != nil {
		return err
	}
	want := r.stamps()
	delete(want, contract.CoreVersionKey)
	providers := false
	for _, crd := range crds {
		providers = providers || crd.Name == providersCRD
		if got := crd.Labels[contract.CoreVersionKey]; got != r.Version {
			return fmt.Errorf("CRD %s is labelled %s=%q, not %q", crd.Name, contract.CoreVersionKey, got, r.Version)
		}
		for k, v := range want {
			if got, ok := crd.Annotations[k]; !ok || got != v {
				return fmt.Errorf("CRD %s has %s=%q, not %q", crd.Name, k, got, v)
			}
		}
	}
	if !providers {
		return fmt.Errorf("no %s among the %d core CRDs", providersCRD, len(crds))
	}
	return nil
}

// providersCRD is the CRD the provider startup gate reads the window from.
const providersCRD = "providers.core.openeverest.io"
