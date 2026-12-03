// everest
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

package instance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"time"

	"github.com/rodaine/table"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/client"
	"github.com/openeverest/openeverest/v2/pkg/cli"
	authcli "github.com/openeverest/openeverest/v2/pkg/cli/auth"
	"github.com/openeverest/openeverest/v2/pkg/instancestatus"
)

// ListOptions holds the inputs for the list command.
type ListOptions struct {
	Namespace     string
	AllNamespaces bool
	Cluster       string
	Context       string
}

// ListRunner lists instances via the Everest API.
type ListRunner struct {
	config Config
	l      *zap.SugaredLogger
}

// NewListRunner creates a new ListRunner.
func NewListRunner(cfg Config, l *zap.SugaredLogger) *ListRunner {
	il := &ListRunner{config: cfg, l: l.With("component", "instance-list")}
	if cfg.Pretty {
		il.l = zap.NewNop().Sugar()
	}
	return il
}

// Run fetches instances and prints them to stdout, either as a table (pretty mode)
// or as raw JSON.
func (il *ListRunner) Run(ctx context.Context, opts ListOptions, cfgPath string) error {
	c, err := authcli.NewAPIClient(authcli.Config{Pretty: il.config.Pretty}, il.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}
	opts.Cluster, err = cli.ResolveCluster(ctx, c, opts.Cluster)
	if err != nil {
		return err
	}

	namespaces := []string{opts.Namespace}
	if opts.AllNamespaces {
		if namespaces, err = il.listNamespaces(ctx, c, opts.Cluster); err != nil {
			return err
		}
	}

	instances := make([]client.Instance, 0, len(namespaces))
	for _, ns := range namespaces {
		items, err := il.listInstances(ctx, c, opts.Cluster, ns)
		if err != nil {
			return err
		}
		instances = append(instances, items...)
	}

	sort.Slice(instances, func(i, j int) bool {
		ni, nj := instanceNamespace(&instances[i]), instanceNamespace(&instances[j])
		if ni != nj {
			return ni < nj
		}
		return instanceName(&instances[i]) < instanceName(&instances[j])
	})

	var buf bytes.Buffer
	il.render(&buf, instances, time.Now())
	fmt.Fprint(os.Stdout, buf.String())
	return nil
}

func (il *ListRunner) listNamespaces(ctx context.Context, c *client.ClientWithResponses, cluster string) ([]string, error) {
	resp, err := c.ListNamespacesWithResponse(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("failed to list namespaces: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf("unexpected response listing namespaces: %s", resp.Status())
	}
	return *resp.JSON200, nil
}

func (il *ListRunner) listInstances(ctx context.Context, c *client.ClientWithResponses, cluster, namespace string) ([]client.Instance, error) {
	resp, err := c.ListInstancesWithResponse(ctx, cluster, namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to list instances in namespace %q: %w", namespace, err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf("unexpected response listing instances in namespace %q: %s", namespace, resp.Status())
	}
	if resp.JSON200.Items == nil {
		return nil, nil
	}
	return *resp.JSON200.Items, nil
}

func (il *ListRunner) render(w io.Writer, instances []client.Instance, now time.Time) {
	if !il.config.Pretty {
		_ = cli.Encode(w, instances, il.config.YAML)
		return
	}
	printInstanceTable(w, instances, now)
}

// printInstanceTable shows an instance's status as two cells that answer two
// questions: STATUS says what is happening, AVAILABLE whether clients can
// connect.
func printInstanceTable(w io.Writer, instances []client.Instance, now time.Time) {
	tbl := table.New("NAME", "NAMESPACE", "PROVIDER", "VERSION", "STATUS", "AVAILABLE", "AGE").WithWriter(w)
	for i := range instances {
		inst := &instances[i]
		shown := instancestatus.Describe(statusInput(inst), now)
		tbl.AddRow(
			instanceName(inst),
			instanceNamespace(inst),
			instanceProvider(inst),
			instanceVersionValue(inst),
			shown.Label,
			availableValue(shown.Available),
			instanceAge(inst, now),
		)
	}
	tbl.Print()
}

func instanceNamespace(inst *client.Instance) string {
	if inst.Metadata == nil || inst.Metadata.Namespace == "" {
		return "-"
	}
	return inst.Metadata.Namespace
}

func instanceProvider(inst *client.Instance) string {
	if inst.Spec.ProviderRef.Name == "" {
		return "-"
	}
	return inst.Spec.ProviderRef.Name
}

func instanceVersionValue(inst *client.Instance) string {
	if inst.Status == nil || inst.Status.Version == nil || *inst.Status.Version == "" {
		return "-"
	}
	return *inst.Status.Version
}

// availableValue is the AVAILABLE cell. When nobody can tell whether clients
// can connect it is a dash, like any other missing value, and not a guess.
func availableValue(available instancestatus.Availability) string {
	if available == instancestatus.AvailableUnknown {
		return "-"
	}
	return string(available)
}

func instanceAge(inst *client.Instance, now time.Time) string {
	if inst.Metadata == nil || inst.Metadata.CreationTimestamp.IsZero() {
		return "-"
	}
	return age(inst.Metadata.CreationTimestamp.Time, now)
}
