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
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/pflag"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/apihealth"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
)

// assessOptions are the flags of assess.
type assessOptions struct {
	providers providerOptions
}

func assessPhase() phase {
	o := &assessOptions{}
	return phase{
		name:  "assess",
		short: "Report whether the installation can be upgraded, changing nothing",
		long: `assess reads the v1 installation and reports what blocks its upgrade, and
what to look out for: about the installation, about each engine and its
operators, and about each database. Each finding has a code, a message and
a remedy. assess changes nothing.

It asks the PMM server of each MonitoringConfig in use its version
(GET /v1/version, with the MonitoringConfig's API key), to tell PMM 2,
which v2 doesn't support, from PMM 3; it only reads. A server whose URL
names a Service of the cluster (<name>.<namespace>.svc...) is reached
through a port-forward to the Service, as kubectl port-forward does, which
needs permission to create pods/portforward in its namespace.

It also warns about what of the cluster's API is broken already: API
groups whose discovery fails, APIServices that aren't Available, and
admission webhooks whose Service is missing or has no ready endpoints.
switch works around them, but they are problems of the cluster. It warns
too when it can't check, e.g. for a permission missing.

It chooses the provider release that takes over each engine in use: the
newest in the Plugin Hub index that runs on the OpenEverest this tool
installs, bundles the operator the DB namespaces run, keeps every
database's crVersion in that operator's window, has a bundle for every
engine build in use, and is adoption-ready. It reports the release chosen
for each engine and why, or why none qualifies. --provider pins a
release; --index and --charts read the index and the charts from copies,
for an installation that can't reach them.

It prints tables, or with --json the payload of its report.

--ignore-blocker=<code> has the upgrade proceed despite the blockers of that
code, for those that may be ignored; the outcome of each is reported.

It exits with status 0 when nothing blocks the upgrade, 2 when something
does, and 1 when it can't assess the installation.`,
		flags: func(fs *pflag.FlagSet) {
			o.providers.addFlags(fs)
		},
		run: func(ctx context.Context, env *Env) (any, error) {
			return runAssess(ctx, env.Client, env, o)
		},
	}
}

// assessInput returns what assess.Assess checks inv with, the providers of
// chosen, the PMM servers it asks and the cluster's API it checks with c:
// assess, plan and prepare build their input here, so that their gates
// check the same things.
func (env *Env) assessInput(ctx context.Context, c client.Reader, inv *inventory.Inventory, chosen *providers.Result) *assess.Input {
	return &assess.Input{
		Inventory:   inv,
		ReleaseName: env.Options.Release,
		Providers:   chosen,
		Ignore:      env.IgnoreBlockers,
		PMMServers:  askPMMServers(ctx, c, inv, env.pmmReach(c)),
		APIHealth:   env.apiHealth(ctx, c),
	}
}

// apiHealth returns what of the cluster's API is broken already, read with
// c and discovered with the cluster's configuration. A check that can't be
// made says why in the report's Error.
func (env *Env) apiHealth(ctx context.Context, c client.Reader) *apihealth.Report {
	cfg, err := env.app.restConfig(env.Options.kube())
	if err != nil {
		return &apihealth.Report{Error: err.Error()}
	}
	discover, err := env.app.discover(cfg)
	if err != nil {
		return &apihealth.Report{Error: err.Error()}
	}
	r, err := apihealth.Check(ctx, c, discover)
	if err != nil {
		return &apihealth.Report{Error: err.Error()}
	}
	return r
}

// discover returns what discovers every API group and version of the
// cluster cfg configures, for apihealth.Check.
func discover(cfg *rest.Config) (func() error, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("discover the cluster's API: %w", err)
	}
	return apihealth.Discover(dc), nil
}

// runAssess assesses the installation c reads, and takes the rest from env.
// It takes a client.Reader, as it must not change anything.
func runAssess(ctx context.Context, c client.Reader, env *Env, o *assessOptions) (any, error) {
	opts, out := env.Options, env.Out
	pins, err := providers.ParsePins(o.providers.pins)
	if err != nil {
		return nil, err
	}
	inv, err := inventory.Discover(ctx, c, opts.Namespace, opts.Release)
	if err != nil {
		return nil, err
	}
	var chosen *providers.Result
	if inst := assess.ProviderInstallation(inv); len(inst.Engines) > 0 {
		chosen, _, err = selectProviders(ctx, inst, &o.providers, pins, opts.Workdir, env.Selection)
		if err != nil {
			return nil, err
		}
	}
	a := assess.Assess(env.assessInput(ctx, c, inv, chosen))
	if opts.JSON {
		err = writeJSON(out, a)
	} else {
		err = a.WriteTable(out)
	}
	if err != nil {
		return a, fmt.Errorf("write the assessment: %w", err)
	}
	if a.Blocked {
		return a, fmt.Errorf("%w (%s)", report.ErrBlocked, a.Counts())
	}
	return a, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
