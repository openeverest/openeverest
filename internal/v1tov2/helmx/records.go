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

package helmx

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	goversion "github.com/hashicorp/go-version"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// Helm keeps a release as one Secret per revision, named
// sh.helm.release.v1.<release>.v<revision> and labelled with the release's
// name and the revision's number and status, with the revision in its
// "release" key, as base64 of gzipped JSON.
const (
	ownerLabel    = "owner"
	owner         = "helm"
	nameLabel     = "name"
	revisionLabel = "version"
	statusLabel   = "status"
	releaseKey    = "release"
)

// Charts of OpenEverest.
const (
	// CoreChart is the chart of OpenEverest, v1 (1.x) and v2 (2.x) alike.
	CoreChart = "openeverest"
	// LegacyCoreChart is the name of v1's chart before 1.16.
	LegacyCoreChart = "everest"
	// DBNamespaceChart is the chart v1 installs in each DB namespace.
	DBNamespaceChart = "everest-db-namespace"
)

// ErrNoV1Release is the error of DiscoverV1Releases when the system
// namespace has no v1 release.
var ErrNoV1Release = errors.New("no OpenEverest v1 Helm release found")

// RecordName returns the name of the Secret of revision of release.
func RecordName(release string, revision int) string {
	return fmt.Sprintf("sh.helm.release.v1.%s.v%d", release, revision)
}

// Record is a revision of a release, as its Secret has it.
type Record struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Revision  int    `json:"revision"`
	Status    string `json:"status"`
	// Chart and Version are the chart and its version, which Helm needs,
	// AppVersion its app version: the OpenEverest release the chart
	// carries, by which the tool tells v1 from v2.
	Chart      string `json:"chart"`
	Version    string `json:"version"`
	AppVersion string `json:"appVersion,omitempty"`
	// Secret is the Secret of the revision.
	Secret kube.ObjRef `json:"secret"`
}

// Major returns the major version of the OpenEverest release the record's
// chart carries, which is its appVersion, never its chart version: -1 when
// it has none, or it isn't a version.
func (r Record) Major() int {
	v, err := goversion.NewVersion(r.AppVersion)
	if err != nil {
		return -1
	}
	return v.Segments()[0]
}

// IsV1 reports whether r is a release of v1: its main release, or one of
// chart everest-db-namespace. Release names prove nothing: v1 and v2
// everestctl both name the main release after the system namespace.
func (r Record) IsV1() bool {
	return r.IsV1Main() || r.Chart == DBNamespaceChart
}

// IsV1Main reports whether r is the main release of v1: of chart
// openeverest, or everest as the chart was named before 1.16, with
// appVersion 1.x. A release of these charts with no appVersion counts as
// v1's, so that nothing takes it for v2's and changes it;
// DiscoverV1Releases refuses it.
func (r Record) IsV1Main() bool {
	return r.isCoreChart() && (r.Major() == 1 || r.AppVersion == "")
}

// isCoreChart reports whether r is of OpenEverest's chart, openeverest, or
// everest, as the chart was named before 1.16.
func (r Record) isCoreChart() bool {
	return r.Chart == CoreChart || r.Chart == LegacyCoreChart
}

// errNoAppVersion is the error for the record r of a release whose chart
// has no appVersion, by which the tool tells which OpenEverest release a
// chart carries.
func (r Record) errNoAppVersion() error {
	return fmt.Errorf("the Helm release %s/%s, revision %d, is of chart %s %s, which has no appVersion: "+
		"the tool tells the OpenEverest release a chart carries by its appVersion, which every chart of OpenEverest "+
		"from 1.15.2 on has, so it can't tell which release this is", r.Namespace, r.Name, r.Revision, r.Chart, r.Version)
}

// ReleaseFromRecord decodes the release a record Secret holds.
func ReleaseFromRecord(s *corev1.Secret) (*release.Release, error) {
	data, ok := s.Data[releaseKey]
	if !ok {
		return nil, fmt.Errorf("the Secret %s/%s has no %s key", s.Namespace, s.Name, releaseKey)
	}
	b, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		return nil, fmt.Errorf("decode Helm record %s/%s: %w", s.Namespace, s.Name, err)
	}
	// Helm gzips every release it writes, but reads plain JSON too.
	if len(b) > 2 && b[0] == 0x1f && b[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("decompress Helm record %s/%s: %w", s.Namespace, s.Name, err)
		}
		if b, err = io.ReadAll(zr); err != nil {
			return nil, fmt.Errorf("decompress Helm record %s/%s: %w", s.Namespace, s.Name, err)
		}
	}
	rel := &release.Release{}
	if err := json.Unmarshal(b, rel); err != nil {
		return nil, fmt.Errorf("decode Helm record %s/%s: %w", s.Namespace, s.Name, err)
	}
	return rel, nil
}

// EncodeRecord encodes rel as Helm's Secret driver does, into the release
// key of a record Secret: for tests, and to rebuild a record from an
// export.
func EncodeRecord(rel *release.Release) ([]byte, error) {
	b, err := json.Marshal(rel)
	if err != nil {
		return nil, fmt.Errorf("encode release: %w", err)
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := zw.Write(b); err != nil {
		return nil, fmt.Errorf("compress release: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("compress release: %w", err)
	}
	return []byte(base64.StdEncoding.EncodeToString(buf.Bytes())), nil
}

func recordOf(s *corev1.Secret) (Record, error) {
	rel, err := ReleaseFromRecord(s)
	if err != nil {
		return Record{}, err
	}
	r := Record{
		Name:      rel.Name,
		Namespace: s.Namespace,
		Revision:  rel.Version,
		Secret: kube.ObjRef{
			APIVersion: "v1", Kind: "Secret", Namespace: s.Namespace, Name: s.Name, UID: s.UID,
		},
	}
	if rel.Info != nil {
		r.Status = rel.Info.Status.String()
	}
	if rel.Chart != nil && rel.Chart.Metadata != nil {
		r.Chart, r.Version, r.AppVersion = rel.Chart.Metadata.Name, rel.Chart.Metadata.Version, rel.Chart.Metadata.AppVersion
	}
	return r, nil
}

// Records returns every revision of every release in namespace, or of the
// release name when it isn't "", sorted by release and revision.
func Records(ctx context.Context, c client.Reader, namespace, name string) ([]Record, error) {
	var l corev1.SecretList
	labels := client.MatchingLabels{ownerLabel: owner}
	if name != "" {
		labels[nameLabel] = name
	}
	if err := c.List(ctx, &l, client.InNamespace(namespace), labels); err != nil {
		return nil, fmt.Errorf("list the Helm release records of %s: %w", namespace, err)
	}
	return recordsOf(l.Items)
}

func recordsOf(items []corev1.Secret) ([]Record, error) {
	records := make([]Record, 0, len(items))
	for i := range items {
		s := &items[i]
		if _, err := strconv.Atoi(s.Labels[revisionLabel]); err != nil || s.Type != "helm.sh/release.v1" {
			continue
		}
		r, err := recordOf(s)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b Record) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Revision, b.Revision))
	})
	return records, nil
}

// Latest returns the latest revision of each release of records, which
// Records sorted.
func Latest(records []Record) []Record {
	var latest []Record
	for i, r := range records {
		if i+1 < len(records) && records[i+1].Name == r.Name {
			continue
		}
		latest = append(latest, r)
	}
	return latest
}

// UIDs returns the UIDs of the record Secrets of records.
func UIDs(records []Record) []types.UID {
	uids := make([]types.UID, len(records))
	for i, r := range records {
		uids[i] = r.Secret.UID
	}
	return uids
}

// V1Releases are the Helm releases of a v1 installation.
type V1Releases struct {
	// Main is the release of chart openeverest 1.x in the system
	// namespace.
	Main Record `json:"main"`
	// DBNamespaces are the releases of chart everest-db-namespace in the
	// DB namespaces, one per namespace v1 everestctl added, sorted by
	// namespace. A DB namespace a plain helm install rendered in the main
	// release has none.
	DBNamespaces []Record `json:"dbNamespaces,omitempty"`
}

// All returns the main release, then the DB namespaces'.
func (v V1Releases) All() []Record {
	return append([]Record{v.Main}, v.DBNamespaces...)
}

// DiscoverV1Releases finds the v1 Helm releases: the main release in
// systemNamespace, named name or, when name is "", the only release there
// whose chart is openeverest 1.x (v1 everestctl names it everest-system,
// the docs' helm install everest); then the everest-db-namespace release
// of each of dbNamespaces. The error wraps ErrNoV1Release when there is no
// main release.
func DiscoverV1Releases(ctx context.Context, c client.Reader, systemNamespace, name string, dbNamespaces []string) (*V1Releases, error) {
	records, err := Records(ctx, c, systemNamespace, name)
	if err != nil {
		return nil, err
	}
	main, err := mainRelease(records, systemNamespace, name)
	if err != nil {
		return nil, err
	}
	v := &V1Releases{Main: main}
	for _, ns := range dbNamespaces {
		if ns == systemNamespace {
			continue
		}
		records, err := Records(ctx, c, ns, "")
		if err != nil {
			return nil, err
		}
		for _, r := range Latest(records) {
			if r.Chart == DBNamespaceChart {
				v.DBNamespaces = append(v.DBNamespaces, r)
			}
		}
	}
	return v, nil
}

// mainRelease returns the main v1 release of records, those of
// systemNamespace, or of its release name when name isn't "".
func mainRelease(records []Record, systemNamespace, name string) (Record, error) {
	var mains []Record
	for _, r := range Latest(records) {
		if r.IsV1Main() {
			mains = append(mains, r)
		}
	}
	for _, r := range mains {
		if r.AppVersion == "" {
			return Record{}, r.errNoAppVersion()
		}
	}
	switch {
	case len(mains) == 1:
		return mains[0], nil
	case len(mains) > 1:
		names := make([]string, len(mains))
		for i, r := range mains {
			names[i] = r.Name
		}
		return Record{}, fmt.Errorf("%s has %d releases of chart %s 1.x (%s): pass --release",
			systemNamespace, len(mains), CoreChart, strings.Join(names, ", "),
		)
	case name == "":
		return Record{}, fmt.Errorf("%w in %s", ErrNoV1Release, systemNamespace)
	case len(records) > 0:
		last := records[len(records)-1]
		return Record{}, fmt.Errorf("%w: the release %s in %s is of chart %s with appVersion %q, not %s 1.x",
			ErrNoV1Release, name, systemNamespace, last.Chart, last.AppVersion, CoreChart,
		)
	default:
		return Record{}, fmt.Errorf("%w: no release %s in %s", ErrNoV1Release, name, systemNamespace)
	}
}
