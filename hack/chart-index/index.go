// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/provenance"
	"helm.sh/helm/v3/pkg/repo"
)

// config says where chart-index reads from.
type config struct {
	// Repo is the repository whose releases carry the charts, as owner/name.
	Repo string
	// IndexURL is the live index.
	IndexURL string
	// Bootstrap starts from an empty index when IndexURL is not found.
	Bootstrap bool
	// APIURL is the GitHub REST API.
	APIURL string
	// DownloadURL is the base of the URLs the index lists:
	// <DownloadURL>/<Repo>/releases/download/<tag>/<asset>.
	DownloadURL string
	// Token authenticates the API requests, when set.
	Token string
	// PerPage is the page size of the release list, 100 by default.
	PerPage int
	Client  *http.Client
	Log     io.Writer
}

// maxSize bounds an index or a chart.
const maxSize = 64 << 20

// releaseTag is the tag of a core release, v<version>.
var releaseTag = regexp.MustCompile(`^v([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)$`)

// release is the part of a GitHub release that chart-index reads, with the
// field names of the GitHub API.
//
//nolint:tagliatelle
type release struct {
	TagName string  `json:"tag_name"`
	Draft   bool    `json:"draft"`
	Assets  []asset `json:"assets"`
}

//nolint:tagliatelle // the field names of the GitHub API.
type asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// run writes to out the live index with every chart of a published release
// that it lacks.
func run(ctx context.Context, cfg config, out string) error {
	idx, err := reconcile(ctx, cfg)
	if err != nil {
		return err
	}
	if err := idx.WriteFile(out, 0o644); err != nil { //nolint:mnd // a file the site serves.
		return fmt.Errorf("write the index: %w", err)
	}
	fmt.Fprintf(cfg.Log, "Wrote %s: %d chart versions.\n", out, count(idx))
	return nil
}

// reconcile returns the live index with every chart of a published release
// that it lacks.
func reconcile(ctx context.Context, cfg config) (*repo.IndexFile, error) {
	idx, err := liveIndex(ctx, cfg)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(cfg.Log, "The live index lists %d chart versions.\n", count(idx))

	releases, err := listReleases(ctx, cfg)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "chart-index-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) //nolint:errcheck

	for _, r := range releases {
		m := releaseTag.FindStringSubmatch(r.TagName)
		if r.Draft || m == nil {
			continue
		}
		version := m[1]
		for _, a := range r.Assets {
			name, ok := strings.CutSuffix(a.Name, "-"+version+".tgz")
			if !ok || name == "" {
				continue
			}
			if has(idx, name, version) {
				continue
			}
			if err := add(ctx, cfg, idx, dir, r.TagName, version, name, a); err != nil {
				return nil, err
			}
			fmt.Fprintf(cfg.Log, "Added %s %s from release %s.\n", name, version, r.TagName)
		}
	}
	idx.Generated = time.Now()
	idx.SortEntries()
	return idx, nil
}

// liveIndex reads the live index. Only with Bootstrap does a missing one
// give an empty index; any other failure is an error.
func liveIndex(ctx context.Context, cfg config) (*repo.IndexFile, error) {
	data, status, err := get(ctx, cfg.Client, cfg.IndexURL, nil)
	switch {
	case err != nil:
		return nil, fmt.Errorf("read the live index %s: %w", cfg.IndexURL, err)
	case status == http.StatusNotFound && cfg.Bootstrap:
		fmt.Fprintf(cfg.Log, "%s is not found: starting from an empty index, as -bootstrap allows.\n", cfg.IndexURL)
		return repo.NewIndexFile(), nil
	case status == http.StatusNotFound:
		return nil, fmt.Errorf("the live index %s is not found (404). If this is the first deploy of the Helm repository, "+
			"run with -bootstrap; otherwise the deploy would drop every chart it lists", cfg.IndexURL)
	case status != http.StatusOK:
		return nil, fmt.Errorf("read the live index %s: %s", cfg.IndexURL, http.StatusText(status))
	}
	if cfg.Bootstrap {
		fmt.Fprintf(cfg.Log, "%s exists: starting from it, though -bootstrap is set.\n", cfg.IndexURL)
	}
	// repo.LoadIndexFile reads a file, as `helm repo index --merge` does.
	f, err := os.CreateTemp("", "live-index-*.yaml")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name()) //nolint:errcheck
	if _, err := f.Write(data); err != nil {
		f.Close() //nolint:errcheck,gosec
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	idx, err := repo.LoadIndexFile(f.Name())
	if err != nil {
		return nil, fmt.Errorf("decode the live index %s: %w", cfg.IndexURL, err)
	}
	return idx, nil
}

// listReleases lists every release of the repository, drafts included when
// the token can see them.
func listReleases(ctx context.Context, cfg config) ([]release, error) {
	perPage := cfg.PerPage
	if perPage == 0 {
		perPage = 100
	}
	header := http.Header{
		"Accept":               {"application/vnd.github+json"},
		"X-Github-Api-Version": {"2022-11-28"},
	}
	if cfg.Token != "" {
		header.Set("Authorization", "Bearer "+cfg.Token)
	}
	var all []release
	for page := 1; ; page++ {
		u := fmt.Sprintf("%s/repos/%s/releases?per_page=%d&page=%d", strings.TrimSuffix(cfg.APIURL, "/"), cfg.Repo, perPage, page)
		data, status, err := get(ctx, cfg.Client, u, header)
		if err != nil {
			return nil, fmt.Errorf("list the releases of %s: %w", cfg.Repo, err)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("list the releases of %s: %s", cfg.Repo, http.StatusText(status))
		}
		var releases []release
		if err := json.Unmarshal(data, &releases); err != nil {
			return nil, fmt.Errorf("decode the releases of %s: %w", cfg.Repo, err)
		}
		all = append(all, releases...)
		if len(releases) < perPage {
			return all, nil
		}
	}
}

// add downloads the chart a, which the release tag carries, and adds it to
// idx with the URL of the asset.
func add(ctx context.Context, cfg config, idx *repo.IndexFile, dir, tag, version, name string, a asset) error {
	data, status, err := get(ctx, cfg.Client, a.BrowserDownloadURL, nil)
	if err != nil {
		return fmt.Errorf("download %s of release %s: %w", a.Name, tag, err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("download %s of release %s: %s", a.Name, tag, http.StatusText(status))
	}
	path := filepath.Join(dir, a.Name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	ch, err := loader.Load(path)
	if err != nil {
		return fmt.Errorf("%s of release %s is not a chart: %w", a.Name, tag, err)
	}
	if ch.Name() != name || ch.Metadata.Version != version {
		return fmt.Errorf("%s of release %s holds chart %s %s, not %s %s", a.Name, tag, ch.Name(), ch.Metadata.Version, name, version)
	}
	digest, err := provenance.DigestFile(path)
	if err != nil {
		return err
	}
	// tag matched releaseTag, so it needs no escaping.
	base := strings.TrimSuffix(cfg.DownloadURL, "/") + "/" + cfg.Repo + "/releases/download/" + tag
	if err := idx.MustAdd(ch.Metadata, a.Name, base, digest); err != nil {
		return fmt.Errorf("add %s of release %s to the index: %w", a.Name, tag, err)
	}
	return nil
}

// has says whether idx lists version of the chart name.
func has(idx *repo.IndexFile, name, version string) bool {
	for _, cv := range idx.Entries[name] {
		if cv.Version == version {
			return true
		}
	}
	return false
}

func count(idx *repo.IndexFile) int {
	n := 0
	for _, versions := range idx.Entries {
		n += len(versions)
	}
	return n
}

// get fetches u, and returns the body of a 200 response and the status.
func get(ctx context.Context, c *http.Client, u string, header http.Header) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	maps.Copy(req.Header, header)
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, 0, err
	}
	if len(data) > maxSize {
		return nil, 0, errors.New("the response is larger than 64 MiB")
	}
	return data, resp.StatusCode, nil
}
