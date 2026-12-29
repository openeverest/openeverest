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
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
)

// engineComponent is the component that --storage-size, --cpu and --memory
// size: every provider names its data-bearing component "engine".
const engineComponent = "engine"

// Paths read under spec.components.<name>.
const (
	storageKey      = "storage"
	sizeKey         = "size"
	storageClassKey = "storageClass"
	storageTypeKey  = "type"
	resourcesKey    = "resources"
	requestsKey     = "requests"
	limitsKey       = "limits"
	cpuKey          = "cpu"
	memoryKey       = "memory"
	replicasKey     = "replicas"
)

// ephemeralStorageType is the storage type that keeps no volume, and so
// takes no size and no storageClass.
const ephemeralStorageType = "Ephemeral"

// validateSizingFlags rejects a --storage-size, --cpu or --memory that is not
// a positive quantity, before anything is sent.
func validateSizingFlags(opts CreateOptions) error {
	for _, f := range []struct{ flag, value string }{
		{"--storage-size", opts.StorageSize},
		{"--cpu", opts.CPU},
		{"--memory", opts.Memory},
	} {
		if f.value == "" {
			continue
		}
		q, err := resource.ParseQuantity(f.value)
		if err != nil {
			return fmt.Errorf("invalid %s %q: %w", f.flag, f.value, err)
		}
		if q.Sign() <= 0 {
			return fmt.Errorf("invalid %s %q: must be greater than zero", f.flag, f.value)
		}
	}
	return nil
}

// sizingOverrides turns --storage-size, --cpu and --memory into spec overrides
// on the engine. CPU and memory set requests and limits alike, so a request
// can never exceed its limit.
func sizingOverrides(opts CreateOptions) map[string]any {
	engine := make(map[string]any)
	if opts.StorageSize != "" {
		engine[storageKey] = map[string]any{sizeKey: opts.StorageSize}
	}
	requests := make(map[string]any)
	limits := make(map[string]any)
	if opts.CPU != "" {
		requests[cpuKey] = opts.CPU
		limits[cpuKey] = opts.CPU
	}
	if opts.Memory != "" {
		requests[memoryKey] = opts.Memory
		limits[memoryKey] = opts.Memory
	}
	if len(limits) > 0 {
		engine[resourcesKey] = map[string]any{requestsKey: requests, limitsKey: limits}
	}
	if len(engine) == 0 {
		return nil
	}
	return map[string]any{componentsKey: map[string]any{engineComponent: engine}}
}

// specifiesSizing reports whether the user sized any component themselves,
// through the sizing flags, -f or --set. Such a create keeps today's
// behaviour: it sends what the user gave and no default preset is applied.
func specifiesSizing(spec map[string]any) bool {
	components, _ := spec[componentsKey].(map[string]any)
	for _, c := range components {
		component, _ := c.(map[string]any)
		if _, ok := component[resourcesKey]; ok {
			return true
		}
		storage, _ := component[storageKey].(map[string]any)
		if _, ok := storage[sizeKey]; ok {
			return true
		}
	}
	return false
}

// dropPresetVolume removes from spec, a preset's spec merged with the
// user's overrides, the size and storageClass the preset gave a component
// whose merged storage type is Ephemeral, as when --set makes it so: the
// CRD refuses both with Ephemeral, and the user, who asked for no volume,
// did not give them. A size or storageClass the overrides set themselves is
// kept, so the server names the conflict the user wrote.
func dropPresetVolume(spec, overrides map[string]any) {
	components, _ := spec[componentsKey].(map[string]any)
	overridden, _ := overrides[componentsKey].(map[string]any)
	for name, c := range components {
		component, _ := c.(map[string]any)
		storage, _ := component[storageKey].(map[string]any)
		if storage[storageTypeKey] != ephemeralStorageType {
			continue
		}
		override, _ := overridden[name].(map[string]any)
		given, _ := override[storageKey].(map[string]any)
		for _, key := range []string{sizeKey, storageClassKey} {
			if _, ok := given[key]; !ok {
				delete(storage, key)
			}
		}
	}
}

// defaultPreset is the ClusterInstancePreset a provider names as the default
// for a topology.
type defaultPreset struct {
	*presetResult

	name string
}

// getDefaultClusterInstancePreset gets the ClusterInstancePreset that the
// provider names in spec.topologies.<topology>.defaultPreset. When it names
// none, or a preset that does not exist, the topology has no default preset
// and it fails naming the value the user has to give and the presets they
// can pick instead. It refuses a preset of another provider or topology.
func (ic *InstanceCreator) getDefaultClusterInstancePreset(
	ctx context.Context,
	c *client.ClientWithResponses,
	opts CreateOptions,
	prov *client.Provider,
	topology string,
) (*defaultPreset, error) {
	name := topologyDefaultPreset(prov, topology)
	if name == "" {
		reason := fmt.Sprintf("provider %q has no default preset for topology %q (spec.topologies.%s.defaultPreset is not set)",
			opts.Provider, topology, topology,
		)
		return nil, ic.noDefaultPresetError(ctx, c, opts, topology, reason)
	}

	resp, err := c.GetClusterInstancePresetWithResponse(ctx, opts.Cluster, name)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster instance preset %q, the default preset of provider %q for topology %q: %w",
			name, opts.Provider, topology, err,
		)
	}
	if resp.StatusCode() == http.StatusNotFound {
		reason := fmt.Sprintf(
			"provider %q has no default preset for topology %q: it names %q (spec.topologies.%s.defaultPreset), "+
				"but cluster instance preset %q does not exist",
			opts.Provider, topology, name, topology, name,
		)
		return nil, ic.noDefaultPresetError(ctx, c, opts, topology, reason)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf(
			"cannot get cluster instance preset %q, the default preset of provider %q for topology %q: %s\n"+
				"pick a preset with --clusterpreset or --preset, %s",
			name, opts.Provider, topology, resp.Status(), sizingHint(),
		)
	}

	p := resp.JSON200
	var mismatch string
	if got := presetProvider(*p); got != opts.Provider {
		mismatch = fmt.Sprintf("it is a preset for provider %q", got)
	} else if got := presetTopology(*p); got != "" && got != topology {
		mismatch = fmt.Sprintf("it sets topology %q", got)
	}
	if mismatch != "" {
		return nil, fmt.Errorf(
			"provider %q names cluster instance preset %q as its default preset for topology %q, but %s, so it is not used\n"+
				"pick a preset with --clusterpreset or --preset, %s",
			opts.Provider, name, topology, mismatch, sizingHint(),
		)
	}

	pr, err := presetFromCluster(p)
	if err != nil {
		return nil, err
	}
	return &defaultPreset{name: name, presetResult: pr}, nil
}

// topologyDefaultPreset returns the name the provider gives as the default
// preset for topology, or "" if it gives none.
func topologyDefaultPreset(prov *client.Provider, topology string) string {
	if prov.Spec.Topologies == nil {
		return ""
	}
	t, ok := prov.Spec.Topologies[topology]
	if !ok || t.DefaultPreset == "" {
		return ""
	}
	return t.DefaultPreset
}

// noDefaultPresetError says why the topology has no default preset, that
// nothing then sets the required storage size, and the presets and flags
// that would.
func (ic *InstanceCreator) noDefaultPresetError(
	ctx context.Context,
	c *client.ClientWithResponses,
	opts CreateOptions,
	topology, reason string,
) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s, so nothing sets spec.components.%s.storage.size, which is required", reason, engineComponent)
	if presets := ic.presetFlags(ctx, c, opts, topology); len(presets) > 0 {
		b.WriteString("\npick a preset:")
		for _, p := range presets {
			b.WriteString("\n  " + p)
		}
	}
	b.WriteString("\n")
	b.WriteString(sizingHint())
	return errors.New(b.String())
}

func sizingHint() string {
	return fmt.Sprintf("or size the %s yourself, e.g. --storage-size 10Gi, optionally with --cpu 1 --memory 2Gi", engineComponent)
}

// reportDefaultPreset says which preset create applied and the sizing it
// brought, since the user named neither.
func (ic *InstanceCreator) reportDefaultPreset(dp *defaultPreset, provider, topology string) {
	msg := fmt.Sprintf("Using default preset %q for provider %q and topology %q", dp.name, provider, topology)
	if summary := sizingSummary(dp.specMap); summary != "" {
		msg += ": " + summary
	}
	if ic.config.Pretty {
		_, _ = fmt.Fprint(os.Stderr, output.Info("%s", msg))
		return
	}
	ic.l.Info(msg)
}

// sizingSummary lists, per component, the replicas and sizing a spec sets,
// e.g. "engine: replicas=3, storage.size=10Gi, limits.memory=2Gi".
func sizingSummary(spec map[string]any) string {
	components, _ := spec[componentsKey].(map[string]any)
	names := make([]string, 0, len(components))
	for name := range components {
		names = append(names, name)
	}
	sort.Strings(names)

	paths := [][]string{
		{replicasKey},
		{storageKey, sizeKey},
		{resourcesKey, requestsKey, cpuKey},
		{resourcesKey, requestsKey, memoryKey},
		{resourcesKey, limitsKey, cpuKey},
		{resourcesKey, limitsKey, memoryKey},
	}
	var parts []string
	for _, name := range names {
		component, _ := components[name].(map[string]any)
		var values []string
		for _, path := range paths {
			if v, ok := lookup(component, path); ok {
				label := strings.Join(path, ".")
				if path[0] == resourcesKey {
					label = strings.Join(path[1:], ".")
				}
				values = append(values, fmt.Sprintf("%s=%v", label, v))
			}
		}
		if len(values) > 0 {
			parts = append(parts, name+": "+strings.Join(values, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

func lookup(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, key := range path {
		next, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = next[key]; !ok {
			return nil, false
		}
	}
	return cur, cur != nil
}

func presetProvider(p client.ClusterInstancePreset) string {
	return p.Spec.ProviderRef.Name
}

func presetTopology(p client.ClusterInstancePreset) string {
	if p.Spec.Topology == nil || p.Spec.Topology.Type == "" {
		return ""
	}
	return p.Spec.Topology.Type
}
