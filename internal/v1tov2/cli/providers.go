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

package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/pflag"
	helmcli "helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/registry"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// chartsDir is the directory of the work directory that keeps the provider
// charts pulled. --charts can read it.
const chartsDir = "charts"

// sourceHint tells how to choose provider releases without the network.
const sourceHint = "An installation that can't reach the Plugin Hub index or the chart registry, such as an air-gapped one, " +
	"can use copies of them: pass the index with --index, and a directory of the provider charts, as helm pull saves " +
	"them, with --charts."

// providerOptions are the flags that choose the provider releases, which
// the phases that need them share.
type providerOptions struct {
	pins   []string
	index  string
	charts string
}

func (o *providerOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringArrayVar(&o.pins, "provider", nil,
		"use this release of an engine's provider, as <engine>=<version>, e.g. psmdb=0.6.1; repeatable. "+
			"Engines: pxc, psmdb, postgresql, and pmm for monitoring. Every rule but the adoption-ready floor still applies")
	fs.StringVar(&o.index, "index", "",
		"read the Plugin Hub index from this file or URL instead of "+providers.DefaultIndexURL,
	)
	fs.StringVar(&o.charts, "charts", "",
		"read the provider charts from this directory, <chart>-<version>.tgz as helm pull saves them, instead of their registry",
	)
}

// selectProviders chooses the provider releases for inst, with base as the
// defaults and the --provider pins, and returns the source of the charts
// it read. Without --charts, it keeps the charts it pulls in the work
// directory.
//
//nolint:ireturn // the source is a registry's or a directory's.
func selectProviders(ctx context.Context, inst providers.Installation, o *providerOptions, pins map[providers.Extension]string,
	workdir string, base providers.Options,
) (*providers.Result, providers.ChartSource, error) {
	idx, err := providers.LoadIndex(ctx, o.index, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("%w\n%s", err, sourceHint)
	}
	var charts providers.ChartSource = providers.DirCharts{Dir: o.charts}
	if o.charts == "" {
		oci, err := newOCICharts(workdir)
		if err != nil {
			return nil, nil, err
		}
		charts = oci
	}

	opts := base
	opts.Pins = pins
	res, err := providers.Select(ctx, inst, idx, charts, opts)
	if err != nil {
		return nil, nil, err
	}
	if err := res.Errors(); err != nil {
		return nil, nil, fmt.Errorf("%w\n%s", err, sourceHint)
	}
	return res, charts, nil
}

// newOCICharts returns the source of the charts of a registry, with the
// registry credentials of Helm's configuration, that keeps the charts it
// pulls in the work directory.
func newOCICharts(workdir string) (*providers.OCICharts, error) {
	oci, err := providers.NewOCICharts(registry.ClientOptCredentialsFile(helmcli.New().RegistryConfig))
	if err != nil {
		return nil, err
	}
	oci.CacheDir = filepath.Join(workdir, chartsDir)
	return oci, nil
}
