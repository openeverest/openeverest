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

package inventory

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"

	goversion "github.com/hashicorp/go-version"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/gitops"
)

// Helm keeps a release as one Secret per revision, labelled with the
// release's name and the revision's number and status, and with the
// revision in its "release" key, as base64 of gzipped JSON.
const (
	helmOwnerLabel    = "owner"
	helmOwner         = "helm"
	helmNameLabel     = "name"
	helmRevisionLabel = "version"
	helmReleaseKey    = "release"
)

var errNoRelease = errors.New("no Helm release")

// Release is the latest revision of the v1 Helm release.
type Release struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Revision is the number of the release's latest revision.
	Revision int `json:"revision"`
	// Status is the revision's status: deployed, failed, pending-upgrade...
	Status string `json:"status"`
	// Chart is the name of the release's chart.
	Chart string `json:"chart"`
	// ChartVersion is the version of the chart, which Helm needs.
	ChartVersion string `json:"chartVersion"`
	// AppVersion is the chart's appVersion: the v1 version, e.g. 1.17.1.
	// The tool tells which OpenEverest release a chart carries by it,
	// never by ChartVersion.
	AppVersion string `json:"appVersion,omitempty"`
	// GitOps is the GitOps controller that installs the release with Helm,
	// as the marks it leaves on the objects of the manifest show.
	GitOps *gitops.Controller `json:"gitOps,omitempty"`
}

// helmRelease is the part of Helm's release record the tool reads.
type helmRelease struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Version   int    `json:"version"`
	Info      struct {
		Status string `json:"status"`
	} `json:"info"`
	Chart struct {
		Metadata struct {
			Name       string `json:"name"`
			Version    string `json:"version"`
			AppVersion string `json:"appVersion"`
		} `json:"metadata"`
		Values map[string]any `json:"values"`
	} `json:"chart"`
	Config   map[string]any `json:"config"`
	Manifest string         `json:"manifest"`
}

// readRelease returns the latest revision of the Helm release name in
// namespace, read from its Secret. It returns errNoRelease if the release
// has no revision.
func readRelease(ctx context.Context, c client.Reader, namespace, name string) (*Release, error) {
	latest, err := latestRecord(ctx, c, namespace, name)
	if err != nil {
		return nil, err
	}
	return releaseOf(latest)
}

// latestRecord returns the Secret of the latest revision of the Helm
// release name in namespace, or errNoRelease.
func latestRecord(ctx context.Context, c client.Reader, namespace, name string) (*corev1.Secret, error) {
	var l corev1.SecretList
	labels := client.MatchingLabels{helmOwnerLabel: helmOwner, helmNameLabel: name}
	if err := c.List(ctx, &l, client.InNamespace(namespace), labels); err != nil {
		return nil, fmt.Errorf("list the Secrets of Helm release %s: %w", name, err)
	}
	var latest *corev1.Secret
	latestRevision := 0
	for i := range l.Items {
		s := &l.Items[i]
		revision, err := strconv.Atoi(s.Labels[helmRevisionLabel])
		if err != nil {
			return nil, fmt.Errorf("the Secret %s of Helm release %s has no valid revision: %w", s.Name, name, err)
		}
		if revision > latestRevision {
			latest, latestRevision = s, revision
		}
	}
	if latest == nil {
		return nil, errNoRelease
	}
	return latest, nil
}

// releaseOf decodes the revision the Secret s holds. Its namespace is the
// Secret's, where Helm finds it.
func releaseOf(s *corev1.Secret) (*Release, error) {
	rel, err := decodeRelease(s.Data[helmReleaseKey])
	if err != nil {
		return nil, fmt.Errorf("decode Helm release Secret %s: %w", s.Name, err)
	}
	return &Release{
		Name:         rel.Name,
		Namespace:    s.Namespace,
		Revision:     rel.Version,
		Status:       rel.Info.Status,
		Chart:        rel.Chart.Metadata.Name,
		ChartVersion: rel.Chart.Metadata.Version,
		AppVersion:   rel.Chart.Metadata.AppVersion,
		GitOps:       gitops.OfManifest(rel.Manifest),
	}, nil
}

func decodeRelease(data []byte) (*helmRelease, error) {
	b, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		return nil, fmt.Errorf("decode base64: %w", err)
	}
	// Helm gzips every release it writes, but reads plain JSON too.
	if len(b) > 2 && b[0] == 0x1f && b[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("decompress: %w", err)
		}
		if b, err = io.ReadAll(zr); err != nil {
			return nil, fmt.Errorf("decompress: %w", err)
		}
	}
	var rel helmRelease
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, fmt.Errorf("decode JSON: %w", err)
	}
	return &rel, nil
}

// Charts of v1's releases.
const (
	// coreChart is the chart of v1's main release, since 1.16.
	coreChart = "openeverest"
	// legacyCoreChart is its name before 1.16.
	legacyCoreChart = "everest"
	// dbNamespaceChart is the chart of the release v1 everestctl installs
	// in each DB namespace it adds.
	dbNamespaceChart = "everest-db-namespace"
)

// isV1Main reports whether r is a release of v1's chart, with appVersion
// 1.x. A release of that chart with no appVersion counts too, so that
// assess finds it and refuses it (V1VersionUnknown) rather than report no
// v1 at all.
func (r *Release) isV1Main() bool {
	if r.Chart != coreChart && r.Chart != legacyCoreChart {
		return false
	}
	if r.AppVersion == "" {
		return true
	}
	v, err := goversion.NewVersion(r.AppVersion)
	return err == nil && v.Segments()[0] == 1
}

// latestReleases returns the latest revision of each Helm release of
// namespace, sorted by name.
func latestReleases(ctx context.Context, c client.Reader, namespace string) ([]*Release, error) {
	var l corev1.SecretList
	if err := c.List(ctx, &l, client.InNamespace(namespace), client.MatchingLabels{helmOwnerLabel: helmOwner}); err != nil {
		return nil, fmt.Errorf("list the Helm releases of %s: %w", namespace, err)
	}
	latest := make(map[string]*corev1.Secret)
	for i := range l.Items {
		s := &l.Items[i]
		revision, err := strconv.Atoi(s.Labels[helmRevisionLabel])
		if err != nil {
			continue // not a release Secret Helm wrote
		}
		name := s.Labels[helmNameLabel]
		if prev, ok := latest[name]; ok {
			if prevRevision, _ := strconv.Atoi(prev.Labels[helmRevisionLabel]); prevRevision >= revision {
				continue
			}
		}
		latest[name] = s
	}
	names := slices.Sorted(maps.Keys(latest))
	out := make([]*Release, 0, len(names))
	for _, name := range names {
		rel, err := releaseOf(latest[name])
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	return out, nil
}

// FindRelease returns the v1 Helm release of namespace when its name isn't
// given: the only release there whose chart is openeverest 1.x, or everest
// 1.x as it was named before 1.16. v1 everestctl names it everest-system,
// helm install as the docs say everest. Release names prove nothing, as v2
// everestctl names its release everest-system too. When there are several,
// it returns their names, and when there is none, errNoRelease.
func FindRelease(ctx context.Context, c client.Reader, namespace string) (*Release, []string, error) {
	releases, err := latestReleases(ctx, c, namespace)
	if err != nil {
		return nil, nil, err
	}
	var found []*Release
	for _, r := range releases {
		if r.isV1Main() {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil, errNoRelease
	case 1:
		return found[0], nil, nil
	default:
		names := make([]string, len(found))
		for i, r := range found {
			names[i] = r.Name
		}
		return nil, names, errNoRelease
	}
}

// dbNamespaceReleases returns the releases of chart everest-db-namespace of
// the DB namespaces but systemNamespace.
func dbNamespaceReleases(ctx context.Context, c client.Reader, systemNamespace string, namespaces []string) ([]Release, error) {
	out := []Release{}
	for _, ns := range namespaces {
		if ns == systemNamespace {
			continue
		}
		releases, err := latestReleases(ctx, c, ns)
		if err != nil {
			return nil, err
		}
		for _, r := range releases {
			if r.Chart == dbNamespaceChart {
				out = append(out, *r)
			}
		}
	}
	return out, nil
}
