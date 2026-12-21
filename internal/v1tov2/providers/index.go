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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/blang/semver/v4"
)

// DefaultIndexURL is where the Plugin Hub publishes its index
// (openeverest/hub, index/index.json).
const DefaultIndexURL = "https://raw.githubusercontent.com/openeverest/hub/main/index/index.json"

const (
	indexAPIVersion = "hub.openeverest.io/v1"
	indexKind       = "ExtensionIndex"
	// maxIndexSize bounds what the tool reads; the index is about 120 KB.
	maxIndexSize   = 32 << 20
	defaultTimeout = 30 * time.Second
)

// Index is the part of the Plugin Hub index the tool reads.
type Index struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   IndexMetadata    `json:"metadata"`
	Extensions []IndexExtension `json:"extensions"`

	// Source is where the index was read from.
	Source string `json:"-"`
}

// IndexMetadata describes an index.
type IndexMetadata struct {
	CatalogID   string `json:"catalogId"`
	GeneratedAt string `json:"generatedAt"`
}

// IndexExtension is an entry of the index.
type IndexExtension struct {
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Provider  *IndexProvider `json:"provider,omitempty"`
	Artifacts IndexArtifacts `json:"artifacts"`
}

// IndexProvider describes the Provider a provider entry installs.
type IndexProvider struct {
	// ProviderName is the name of the Provider object the chart installs.
	ProviderName string `json:"providerName"`
}

// IndexArtifacts lists the artifacts of an entry.
type IndexArtifacts struct {
	Chart *IndexChart `json:"chart,omitempty"`
}

// IndexChart is the Helm chart of an entry and its channels.
type IndexChart struct {
	DefaultChannel string                  `json:"defaultChannel"`
	Channels       map[string]IndexChannel `json:"channels"`
}

// IndexChannel is a channel of a chart: the OCI repository of the chart and
// its releases.
type IndexChannel struct {
	Ref      string         `json:"ref"`
	Version  string         `json:"version"`
	Releases []IndexRelease `json:"releases"`
}

// IndexRelease is a release of a chart.
type IndexRelease struct {
	Version string `json:"version"`
	// Digest is the digest of the release's OCI manifest.
	Digest string `json:"digest,omitempty"`
	// ContractVersion is the chart's openeverest.io/contract-version
	// annotation, omitted when the chart has none.
	ContractVersion string `json:"contractVersion,omitempty"`
	KubeVersion     string `json:"kubeVersion,omitempty"`
	// Adoption is what the Plugin Hub says about adopting v1 clusters with
	// the release (openeverest/hub#193); nil when it says nothing, which
	// means the release may be used.
	Adoption *Adoption `json:"adoption,omitempty"`
}

// The adoption statuses this version of the tool knows.
const (
	// AdoptionStatusOK is the adoption status of a release that may adopt
	// v1 clusters, as is a release without one.
	AdoptionStatusOK = "ok"
	// AdoptionStatusBroken is the adoption status of a release that must
	// not adopt v1 clusters.
	AdoptionStatusBroken = "broken"
)

// Adoption is the adoption field of a release in the Plugin Hub index:
//
//	adoption:
//	  status: broken
//	  reason: Rolls every mongod pod on adoption
//	  issue: https://github.com/openeverest/provider-percona-server-mongodb/issues/NNN
//
// The status is read in lower case, without surrounding spaces. A release
// without the field, or whose status is ok, may be chosen. A release whose
// status is broken is never chosen, pinned or not. Any other status is for
// later versions of the tool: this one doesn't choose such a release by
// itself, but uses it when pinned, with a warning. Fields the tool doesn't
// know are ignored. Reading the field never fails reading the index. A
// value that isn't an object reads as broken, as does an object without a
// status or with a field that isn't a string, so that a malformed entry
// never lets a release through; true alone reads as no status.
type Adoption struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Issue  string `json:"issue,omitempty"`
	// Malformed is set when the field isn't an object of strings.
	Malformed bool `json:"-"`
}

// UnmarshalJSON reads the field without ever failing: see Adoption.
//
//nolint:unparam // json.Unmarshaler's signature
func (a *Adoption) UnmarshalJSON(data []byte) error {
	*a = Adoption{}
	if string(bytes.TrimSpace(data)) == "null" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		var ok bool
		if json.Unmarshal(data, &ok) == nil && ok {
			return nil
		}
		a.Status, a.Malformed = AdoptionStatusBroken, true
		return nil
	}
	for key, dst := range map[string]*string{"status": &a.Status, "reason": &a.Reason, "issue": &a.Issue} {
		raw, ok := fields[key]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			a.Malformed = true
		}
	}
	a.Status = strings.ToLower(strings.TrimSpace(a.Status))
	if a.Malformed || a.Status == "" {
		a.Status, a.Malformed = AdoptionStatusBroken, true
	}
	return nil
}

// Unknown reports whether the status is one this version of the tool
// doesn't know: the release is used only when pinned.
func (a *Adoption) Unknown() bool {
	return a != nil && a.Status != "" && a.Status != AdoptionStatusOK && a.Status != AdoptionStatusBroken
}

// Broken reports whether the release must not adopt v1 clusters.
func (a *Adoption) Broken() bool {
	return a != nil && a.Status == AdoptionStatusBroken
}

// String says why the release must not adopt v1 clusters, or, for a status
// the tool doesn't know, why it isn't chosen unless pinned.
func (a *Adoption) String() string {
	if a.Unknown() {
		s := fmt.Sprintf("the Plugin Hub index gives it the adoption status %q, which this version of the tool doesn't know, "+
			"so the tool uses it only when pinned", a.Status,
		)
		if a.Reason != "" {
			s += ": " + a.Reason
		}
		if a.Issue != "" {
			s += " (" + a.Issue + ")"
		}
		return s
	}
	if a.Malformed {
		return "the Plugin Hub index marks it for adoption in a form this tool can't read, so the tool doesn't use it"
	}
	s := "the Plugin Hub index marks it broken for adoption"
	if a.Reason != "" {
		s += ": " + a.Reason
	}
	if a.Issue != "" {
		s += " (" + a.Issue + ")"
	}
	return s
}

// ParseIndex parses an index read from source.
func ParseIndex(data []byte, source string) (*Index, error) {
	idx := &Index{}
	if err := json.Unmarshal(data, idx); err != nil {
		return nil, fmt.Errorf("parse the index from %s: %w", source, err)
	}
	if idx.APIVersion != indexAPIVersion || idx.Kind != indexKind {
		return nil, fmt.Errorf("%s is a %s %s, not a %s %s",
			source, idx.APIVersion, idx.Kind, indexAPIVersion, indexKind,
		)
	}
	idx.Source = source
	return idx, nil
}

// entry returns the entry named name.
func (idx *Index) entry(name string) (IndexExtension, bool) {
	for _, e := range idx.Extensions {
		if e.Name == name {
			return e, true
		}
	}
	return IndexExtension{}, false
}

// release is a release of a chart channel with its parsed version.
type release struct {
	IndexRelease

	ref     string
	channel string
	version semver.Version
}

// releases returns the releases of e's chart, newest first: those of the
// default channel, or of every channel when all is set. Releases whose
// version is not SemVer are left out.
func (e IndexExtension) releases(all bool) []release {
	chart := e.Artifacts.Chart
	if chart == nil {
		return nil
	}
	var out []release
	for name, ch := range chart.Channels {
		if !all && name != chart.DefaultChannel {
			continue
		}
		for _, r := range ch.Releases {
			v, err := semver.Parse(r.Version)
			if err != nil {
				continue
			}
			out = append(out, release{IndexRelease: r, ref: ch.Ref, channel: name, version: v})
		}
	}
	// Newest first; of the same version in several channels, the default
	// channel's first, then by channel name so the order is stable.
	sort.Slice(out, func(i, j int) bool {
		if c := out[i].version.Compare(out[j].version); c != 0 {
			return c > 0
		}
		if (out[i].channel == chart.DefaultChannel) != (out[j].channel == chart.DefaultChannel) {
			return out[i].channel == chart.DefaultChannel
		}
		return out[i].channel < out[j].channel
	})
	return out
}

// IndexSource reads an index.
type IndexSource interface {
	Index(ctx context.Context) (*Index, error)
}

// HTTPIndex reads the index from a URL.
type HTTPIndex struct {
	URL string
	// Client defaults to an http.Client with a timeout of 30 seconds.
	Client *http.Client
}

// Index fetches and parses the index.
func (h HTTPIndex) Index(ctx context.Context) (*Index, error) {
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("read the index from %s: %w", h.URL, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read the index from %s: %w", h.URL, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read the index from %s: %s", h.URL, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIndexSize+1))
	if err != nil {
		return nil, fmt.Errorf("read the index from %s: %w", h.URL, err)
	}
	if len(data) > maxIndexSize {
		return nil, fmt.Errorf("read the index from %s: larger than %d bytes", h.URL, maxIndexSize)
	}
	return ParseIndex(data, h.URL)
}

// FileIndex reads the index from a file.
type FileIndex struct {
	Path string
}

// Index reads and parses the index.
func (f FileIndex) Index(_ context.Context) (*Index, error) {
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, fmt.Errorf("read the index: %w", err)
	}
	return ParseIndex(data, f.Path)
}

// LoadIndex reads the index from location, the value of --index: an http or
// https URL, or a file path. An empty location reads DefaultIndexURL.
func LoadIndex(ctx context.Context, location string, client *http.Client) (*Index, error) {
	switch {
	case location == "":
		return HTTPIndex{URL: DefaultIndexURL, Client: client}.Index(ctx)
	case strings.HasPrefix(location, "http://"), strings.HasPrefix(location, "https://"):
		return HTTPIndex{URL: location, Client: client}.Index(ctx)
	default:
		return FileIndex{Path: location}.Index(ctx)
	}
}
