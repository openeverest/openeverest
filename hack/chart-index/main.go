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

// Command chart-index writes the index.yaml of the Helm repository that this
// repository's Pages site serves, https://openeverest.io/openeverest.
//
//	chart-index -repo openeverest/openeverest -out site/index.yaml
//
// It starts from the live index and adds every chart that a published GitHub
// release of the repository carries and the index lacks, as `helm repo index
// --merge` would with --url https://github.com/<repo>/releases/download/<tag>.
// The Release workflow attaches the charts, named <chart>-<version>.tgz, to
// the release of tag v<version>. Entries of the live index are kept as they
// are, so a deploy never drops one, and every run adds all that are missing,
// not only the release that triggered it: a newer run may replace a pending
// one.
//
// It fails when it cannot read the live index, since the deploy would then
// publish an index without the entries it holds. -bootstrap, for the first
// deploy only, starts from an empty index when the live site has none (404).
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"
)

func main() {
	cfg := config{
		Token:  os.Getenv("GH_TOKEN"),
		Client: &http.Client{Timeout: 5 * time.Minute},
		Log:    os.Stdout,
	}
	if cfg.Token == "" {
		cfg.Token = os.Getenv("GITHUB_TOKEN")
	}
	var out string
	flag.StringVar(&cfg.Repo, "repo", "openeverest/openeverest", "the repository whose releases carry the charts, as owner/name")
	flag.StringVar(&cfg.IndexURL, "index-url", "https://openeverest.io/openeverest/index.yaml", "the live index to start from")
	flag.BoolVar(&cfg.Bootstrap, "bootstrap", false, "first deploy only: start from an empty index when the live index is not found (404)")
	flag.StringVar(&cfg.APIURL, "api-url", "https://api.github.com", "the GitHub REST API")
	flag.StringVar(&cfg.DownloadURL, "download-url", "https://github.com", "the base of the release download URLs the index lists")
	flag.StringVar(&out, "out", "index.yaml", "where to write the index")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, cfg, out)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "chart-index:", err)
		os.Exit(1)
	}
}
