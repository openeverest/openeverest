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
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	// ChartVersion is the version of the chart, which is the v1 version,
	// e.g. 1.17.1.
	ChartVersion string `json:"chartVersion"`
	AppVersion   string `json:"appVersion,omitempty"`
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
	} `json:"chart"`
}

// readRelease returns the latest revision of the Helm release name in
// namespace, read from its Secret. It returns errNoRelease if the release
// has no revision.
func readRelease(ctx context.Context, c client.Reader, namespace, name string) (*Release, error) {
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
	rel, err := decodeRelease(latest.Data[helmReleaseKey])
	if err != nil {
		return nil, fmt.Errorf("decode Helm release Secret %s: %w", latest.Name, err)
	}
	return &Release{
		Name:         rel.Name,
		Namespace:    rel.Namespace,
		Revision:     rel.Version,
		Status:       rel.Info.Status,
		Chart:        rel.Chart.Metadata.Name,
		ChartVersion: rel.Chart.Metadata.Version,
		AppVersion:   rel.Chart.Metadata.AppVersion,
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
