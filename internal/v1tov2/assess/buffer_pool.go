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

package assess

import (
	"fmt"
	"math"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// v1SmallBufferPool is the innodb_buffer_pool_size of the configuration v1
// gives a PXC cluster below 8G of memory (pxcConfigSizeSmall, in
// openeverest-operator's internal/controller/everest/providers/pxc), meant
// for 2G.
const v1SmallBufferPool = 1398838681

const (
	issueRestoreOOMKilled = "provider-percona-xtradb-cluster#97"
	issueBufferPoolFlag   = "provider-percona-xtradb-cluster#122"
	remedyBufferPool      = "Before upgrading, in v1, raise the database's memory limit to at least %s, or lower " +
		"innodb_buffer_pool_size in its MySQL configuration (the DatabaseCluster's spec.engine.config) well below the limit. " +
		"Either restarts its pods."
)

// checkBufferPool reports a PXC database whose MySQL configuration sets an
// innodb_buffer_pool_size its memory doesn't fit, as the PXC provider
// judges it: a restore of it in v2 would be OOMKilled. It blocks when the
// provider release, as for checkResourceMinimums, refuses it at admission,
// by the rules of Input.BufferPoolRules, since adopting it would then fail
// after switch; it warns otherwise.
//
// It reads what the conversion copies into the Instance, and so what the
// provider judges: the configuration and the resources of the
// PerconaXtraDBCluster's spec.pxc, where v1 renders its own configuration
// for the cluster's size, or the one the user set.
func checkBufferPool(in *Input, db *inventory.Database) []Finding {
	if db.Engine != inventory.EnginePXC || db.Percona == nil || db.Percona.Object == nil {
		return nil
	}
	cr := db.Percona.Object.Object
	configuration, _, _ := unstructured.NestedString(cr, "spec", "pxc", "configuration")
	size, ok := providers.BufferPoolSize(configuration)
	if !ok {
		return nil
	}
	memory, what := pxcMemory(cr)
	if memory.IsZero() || size.Cmp(memory) <= 0 {
		return nil
	}

	pool := "innodb_buffer_pool_size in its MySQL configuration is " + byteSize(size)
	if size.Value() == v1SmallBufferPool {
		pool += ", v1's for a PXC cluster below 8G"
	}
	doesntFit := fmt.Sprintf("%s, which doesn't fit its %s.", pool, what)
	restore := fmt.Sprintf("The database runs, as InnoDB fills the buffer pool lazily, but a restore allocates it upfront "+
		"under the same limit: in v2, a restore into this database would be OOMKilled (%s).", issueRestoreOOMKilled,
	)
	remedy := fmt.Sprintf(remedyBufferPool, fittingMemory(size))

	sel, version := admittingRelease(in, db)
	if sel == nil {
		msg := fmt.Sprintf("%s %s The provider is to flag it on the Instance after adoption (%s).", doesntFit, restore, issueBufferPoolFlag)
		return []Finding{warning(BufferPoolExceedsMemory, msg, remedy)}
	}
	release := sel.Name + " " + version
	rules := in.BufferPoolRules
	if rules == nil {
		rules = providers.DefaultBufferPoolRules()
	}
	if rule, refuses := providers.RefusesBufferPool(rules, sel.Extension, version); refuses {
		msg := fmt.Sprintf("%s %s refuses such an engine at admission (%s), so adopt would fail on the database, after "+
			"switch has removed v1. %s",
			doesntFit, release, rule.Issue, restore,
		)
		return []Finding{blocker(NotAdmittedByProvider, msg, remedy+" "+remedyRunAssessAgain)}
	}
	msg := fmt.Sprintf("%s %s %s adopts it as it is; the provider is to flag it on the Instance after adoption (%s).",
		doesntFit, restore, release, issueBufferPoolFlag,
	)
	return []Finding{warning(BufferPoolExceedsMemory, msg, remedy)}
}

// pxcMemory returns the memory the PXC provider holds the buffer pool to:
// the memory limit of spec.pxc of the PerconaXtraDBCluster cr, or its
// request without a limit, and what it is, as "memory limit of 1G". It is
// zero without either.
func pxcMemory(cr map[string]any) (resource.Quantity, string) {
	raw, _, _ := unstructured.NestedMap(cr, "spec", "pxc", "resources")
	rr := corev1.ResourceRequirements{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &rr); err != nil {
		return resource.Quantity{}, ""
	}
	if m, ok := rr.Limits[corev1.ResourceMemory]; ok && !m.IsZero() {
		return m, "memory limit of " + m.String()
	}
	m := rr.Requests[corev1.ResourceMemory]
	return m, fmt.Sprintf("memory request of %s, without a memory limit", m.String())
}

// fittingMemory returns the smallest whole number of gigabytes the buffer
// pool size fits: 2G for v1's 1398838681 bytes.
func fittingMemory(size resource.Quantity) string {
	g := int64(math.Ceil(float64(size.Value()) / 1.0e9))
	return resource.NewScaledQuantity(g, resource.Giga).String()
}

// byteSize writes size, a number of bytes, as such and in GiB or MiB.
func byteSize(size resource.Quantity) string {
	const mi, gi = 1 << 20, 1 << 30
	n := size.Value()
	switch {
	case n >= gi:
		return fmt.Sprintf("%d bytes (%.1fGiB)", n, float64(n)/gi)
	case n >= mi:
		return fmt.Sprintf("%d bytes (%.0fMiB)", n, float64(n)/mi)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
