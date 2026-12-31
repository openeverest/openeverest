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
	"errors"
	"fmt"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
)

// shortHash is how much of a UID or a hash the output shows.
const shortHash = 4

// Header writes what a phase that changes the cluster works on: the
// cluster, v1 as it is now, and, with lock, the v2 charts it pins.
func (e *Env) Header(ctx context.Context, lock *planfile.Lock, lockSHA256 string) error {
	cluster := e.Cluster.Server
	if e.Cluster.Context != "" {
		cluster = fmt.Sprintf("%s (%s)", e.Cluster.Context, e.Cluster.Server)
	}
	e.Printer.Printf("Cluster   %s, kube-system %s", cluster, short(e.Cluster.UID))
	v1, err := e.v1Summary(ctx)
	if err != nil {
		return err
	}
	e.Printer.Printf("v1        %s", v1)
	if lock != nil {
		e.Printer.Printf("Providers %s (lock.json %s)", chartsSummary(lock), short(lockSHA256))
	}
	if e.Lease != nil {
		e.Printer.Printf("Lock      held by this run, %s", e.Lease.Holder())
	}
	return nil
}

// v1Summary says which v1 is installed, e.g. "1.18.0: release
// everest-system + 2 DB namespace releases, 7 databases".
func (e *Env) v1Summary(ctx context.Context) (string, error) {
	namespaces, err := inventory.DBNamespaces(ctx, e.Client)
	if err != nil {
		return "", err
	}
	databases := 0
	for _, ns := range namespaces {
		dcs, err := kube.List(ctx, e.Client, inventory.DatabaseClusterGVK(), ns)
		if err != nil {
			return "", err
		}
		databases += len(dcs)
	}
	rels, err := helmx.DiscoverV1Releases(ctx, e.Client, e.Options.Namespace, e.Options.Release, namespaces)
	if errors.Is(err, helmx.ErrNoV1Release) {
		return fmt.Sprintf("no v1 release in %s, %s", e.Options.Namespace, plural(databases, "database")), nil
	}
	if err != nil {
		return "", err
	}
	s := fmt.Sprintf("%s: release %s", rels.Main.AppVersion, rels.Main.Name)
	if n := len(rels.DBNamespaces); n > 0 {
		s += fmt.Sprintf(" + %s", plural(n, "DB namespace release"))
	}
	return s + ", " + plural(databases, "database"), nil
}

func chartsSummary(lock *planfile.Lock) string {
	parts := make([]string, 0, len(lock.Extensions)+1)
	parts = append(parts, "core "+lock.Core.Version)
	for _, c := range lock.Extensions {
		parts = append(parts, c.Extension+" "+c.Version)
	}
	return strings.Join(parts, ", ")
}

// short returns the start of a UID or a hash, e.g. 3f2a….
func short(s string) string {
	if len(s) <= shortHash {
		return s
	}
	return s[:shortHash] + "…"
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
