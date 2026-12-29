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

package providers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/registry"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/netretry"
)

const (
	ociScheme = "oci://"
	// providerSpecFile is where provider-sdk generate writes the Provider
	// spec in a provider chart, the version catalog included.
	providerSpecFile = "generated/provider-spec.yaml"
)

// ChartSource reads the chart of a release.
type ChartSource interface {
	// Chart returns version of the chart at ref, the oci:// reference of a
	// channel in the index. digest, when set, is the digest the index
	// records for the release's OCI manifest.
	Chart(ctx context.Context, ref, version, digest string) (*chart.Chart, error)
}

// OCICharts pulls charts from OCI registries with Helm's registry client. It
// keeps the charts it pulls for the life of the value, so that a chart is
// pulled once per run; callers must not modify them.
type OCICharts struct {
	// CacheDir, when set, keeps the archive of every chart pulled, as
	// <name>-<version>.tgz like helm pull saves it, next to the digest of
	// its manifest. A later pull of the same release reads it from there,
	// and DirCharts can read the directory, such as on an installation that
	// cannot reach the registry.
	CacheDir string
	// Retry bounds the retries of a pull whose connection dropped,
	// netretry.Default when zero. Its Retryable defaults to
	// netretry.Dropped: Helm's registry client retries 5xx, 429 and
	// timeouts itself, a few times.
	Retry netretry.Policy

	client *registry.Client
	mu     sync.Mutex
	pulled map[string]*chart.Chart
}

// NewOCICharts returns an OCICharts whose registry client has opts, such as
// registry.ClientOptCredentialsFile for a registry that needs credentials.
func NewOCICharts(opts ...registry.ClientOption) (*OCICharts, error) {
	opts = append([]registry.ClientOption{registry.ClientOptWriter(io.Discard)}, opts...)
	c, err := registry.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("create the registry client: %w", err)
	}
	return &OCICharts{client: c, pulled: make(map[string]*chart.Chart)}, nil
}

// Chart pulls the chart and checks that its manifest has digest. Helm's
// registry client takes no context, so ctx is only checked between pulls.
func (o *OCICharts) Chart(ctx context.Context, ref, version, digest string) (*chart.Chart, error) {
	if !strings.HasPrefix(ref, ociScheme) {
		return nil, fmt.Errorf("pull %s %s: only %s chart references are supported", ref, version, ociScheme)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("pull %s %s: %w", ref, version, err)
	}
	key := ref + ":" + version + "@" + digest
	o.mu.Lock()
	ch, ok := o.pulled[key]
	o.mu.Unlock()
	if ok {
		return ch, nil
	}

	data, _, err := o.archive(ctx, ref, version, digest)
	if err != nil {
		return nil, err
	}
	ch, err = loader.LoadArchive(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("load %s %s: %w", ref, version, err)
	}
	o.mu.Lock()
	o.pulled[key] = ch
	o.mu.Unlock()
	return ch, nil
}

// Pull returns the archive of the chart at ref, an oci:// reference, of
// version, and the digest of its manifest, which must be digest unless
// digest is "". The archive is kept in CacheDir like Chart keeps it.
func (o *OCICharts) Pull(ctx context.Context, ref, version, digest string) ([]byte, string, error) {
	if !strings.HasPrefix(ref, ociScheme) {
		return nil, "", fmt.Errorf("pull %s %s: only %s chart references are supported", ref, version, ociScheme)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", fmt.Errorf("pull %s %s: %w", ref, version, err)
	}
	return o.archive(ctx, ref, version, digest)
}

// archive returns the archive of a chart and the digest of its manifest:
// from CacheDir when it holds the release with digest, or else pulled from
// the registry, and then kept in CacheDir.
func (o *OCICharts) archive(ctx context.Context, ref, version, digest string) ([]byte, string, error) {
	name := path.Base(ref) + "-" + version + ".tgz"
	if o.CacheDir != "" {
		if data, manifest, ok := readCached(o.CacheDir, name, digest); ok {
			return data, manifest, nil
		}
	}
	var res *registry.PullResult
	retry := o.Retry
	if retry.Retryable == nil {
		retry.Retryable = netretry.Dropped
	}
	err := netretry.Do(ctx, retry, func(context.Context) error {
		var err error
		res, err = o.client.Pull(strings.TrimPrefix(ref, ociScheme) + ":" + version)
		return err
	})
	if err != nil {
		return nil, "", fmt.Errorf("pull %s %s: %w", ref, version, err)
	}
	if digest != "" && res.Manifest.Digest != digest {
		return nil, "", fmt.Errorf("%w: pull %s %s: its digest is %s, but the index records %s",
			ErrDigest, ref, version, res.Manifest.Digest, digest,
		)
	}
	if o.CacheDir != "" {
		if err := writeCached(filepath.Join(o.CacheDir, name), res.Chart.Data, res.Manifest.Digest); err != nil {
			return nil, "", fmt.Errorf("keep %s %s in %s: %w", ref, version, o.CacheDir, err)
		}
	}
	return res.Chart.Data, res.Manifest.Digest, nil
}

// ErrDigest is wrapped by the error of a pull whose manifest isn't the
// digest asked for.
var ErrDigest = errors.New("the chart's digest isn't the one recorded")

const digestSuffix = ".digest"

// readCached returns the chart archive kept as name in dir, and the
// manifest digest kept next to it, when the archive is the one kept, by the
// sha256 kept next to it, and that digest is digest, or digest is empty.
// An archive changed since, or kept without its sha256, is pulled again.
func readCached(dir, name, digest string) ([]byte, string, bool) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", false
	}
	defer root.Close() //nolint:errcheck
	kept, err := root.ReadFile(name + digestSuffix)
	if err != nil {
		return nil, "", false
	}
	manifest, archive, _ := strings.Cut(strings.TrimSpace(string(kept)), "\n")
	manifest = strings.TrimSpace(manifest)
	if manifest == "" || (digest != "" && manifest != digest) {
		return nil, "", false
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, "", false
	}
	sum := sha256.Sum256(data)
	if strings.TrimSpace(archive) != "sha256:"+hex.EncodeToString(sum[:]) {
		return nil, "", false
	}
	return data, manifest, true
}

// writeCached keeps a chart archive in file, and next to it its manifest
// digest and its own sha256. Each is written to a temporary file first, so
// that a reader never sees half of one.
func writeCached(file string, data []byte, digest string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(file, data); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	return writeFileAtomic(file+digestSuffix, []byte(digest+"\nsha256:"+hex.EncodeToString(sum[:])+"\n"))
}

func writeFileAtomic(file string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck
	if _, err := tmp.Write(data); err != nil {
		tmp.Close() //nolint:errcheck,gosec
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// DirCharts reads charts from a directory: <name>-<version>.tgz, as helm
// pull saves them, or a <name>-<version> directory, where <name> is the last
// element of the chart reference. Digests are not checked. It serves
// installations that cannot reach the registry, from charts pulled
// elsewhere or from the CacheDir of an OCICharts.
type DirCharts struct {
	Dir string
}

// Chart loads the chart from the directory.
func (d DirCharts) Chart(_ context.Context, ref, version, _ string) (*chart.Chart, error) {
	base := path.Base(ref) + "-" + version
	for _, p := range []string{filepath.Join(d.Dir, base+".tgz"), filepath.Join(d.Dir, base)} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		ch, err := loader.Load(p)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", p, err)
		}
		return ch, nil
	}
	return nil, fmt.Errorf("no chart %s %s in %s", ref, version, d.Dir)
}

// operatorVersion returns the version of the operator chart named name that
// ch bundles: the tag of the operator image the provider's values set, else
// the one the operator chart's values set, else its appVersion. The
// dependency's version in Chart.yaml is no substitute: it is the version of
// the operator chart, which Percona releases on its own, so that
// psmdb-operator 1.23.2 runs operator 1.23.1.
func operatorVersion(ch *chart.Chart, name string) (string, error) {
	key := name
	declared := false
	for _, d := range ch.Metadata.Dependencies {
		if d.Name == name {
			declared = true
			if d.Alias != "" {
				key = d.Alias
			}
			break
		}
	}
	var sub *chart.Chart
	for _, d := range ch.Dependencies() {
		if d.Name() == name {
			sub = d
			break
		}
	}
	switch {
	case sub == nil && declared:
		return "", fmt.Errorf("the chart declares the %s chart but does not bundle it", name)
	case sub == nil:
		return "", fmt.Errorf("the chart bundles no %s chart", name)
	}
	if values, ok := ch.Values[key].(map[string]any); ok {
		if tag := imageTag(values["image"]); tag != "" {
			return tag, nil
		}
	}
	if tag := imageTag(sub.Values["image"]); tag != "" {
		return tag, nil
	}
	if sub.Metadata.AppVersion == "" {
		return "", fmt.Errorf("the %s chart has no appVersion", name)
	}
	return sub.Metadata.AppVersion, nil
}

// imageTag returns the tag of an image value, either a reference such as
// percona/percona-xtradb-cluster-operator:1.20.0 or a map with a tag.
func imageTag(v any) string {
	switch t := v.(type) {
	case string:
		ref, _, _ := strings.Cut(t, "@")
		i := strings.LastIndex(ref, ":")
		if i < 0 || strings.Contains(ref[i+1:], "/") {
			return ""
		}
		return ref[i+1:]
	case map[string]any:
		tag, _ := t["tag"].(string)
		return tag
	default:
		return ""
	}
}

// engineBuilds returns, for every engine build the version catalog of ch
// has a bundle for, the names of those bundles. component is the component
// a bundle pins to the engine build.
func engineBuilds(ch *chart.Chart, component string) (map[string][]string, error) {
	i := slices.IndexFunc(ch.Files, func(f *chart.File) bool { return f.Name == providerSpecFile })
	if i < 0 {
		return nil, fmt.Errorf("the chart ships no version catalog (%s)", providerSpecFile)
	}
	var doc struct {
		Spec struct {
			Versions []struct {
				Name       string            `json:"name"`
				Components map[string]string `json:"components"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(ch.Files[i].Data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", providerSpecFile, err)
	}
	builds := make(map[string][]string)
	for _, b := range doc.Spec.Versions {
		v := b.Components[component]
		if v != "" && !slices.Contains(builds[v], b.Name) {
			builds[v] = append(builds[v], b.Name)
		}
	}
	if len(builds) == 0 {
		return nil, errors.New("the version catalog has no bundles")
	}
	return builds, nil
}
