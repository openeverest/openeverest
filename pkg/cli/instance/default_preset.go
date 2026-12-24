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

	"github.com/openeverest/openeverest/v2/client"
	"github.com/openeverest/openeverest/v2/pkg/output"
)

// defaultPresetLabel marks, with the value "true", the ClusterInstancePreset
// that is the default for its provider and topology.
//
// TODO(#4094): use v1alpha1.DefaultPresetLabel once #4094 adds it to the API
// package.
const defaultPresetLabel = "openeverest.io/default-preset"

// engineComponent is the component that --storage-size, --cpu and --memory
// size: every provider names its data-bearing component "engine".
const engineComponent = "engine"

// Paths read under spec.components.<name>.
const (
	storageKey   = "storage"
	sizeKey      = "size"
	resourcesKey = "resources"
	requestsKey  = "requests"
	limitsKey    = "limits"
	cpuKey       = "cpu"
	memoryKey    = "memory"
	replicasKey  = "replicas"
)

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

// defaultPreset is the ClusterInstancePreset labelled as the default for a
// provider and topology.
type defaultPreset struct {
	*presetResult

	name string
}

// getDefaultClusterInstancePreset finds the ClusterInstancePreset labelled as
// the default for the provider and topology. With none, it fails naming the
// value the user has to give and the presets they can pick instead.
func (ic *InstanceCreator) getDefaultClusterInstancePreset(
	ctx context.Context,
	c *client.ClientWithResponses,
	cluster, provider, topology string,
) (*defaultPreset, error) {
	resp, err := c.ListClusterInstancePresetsWithResponse(ctx, cluster, &client.ListClusterInstancePresetsParams{Provider: &provider})
	if err != nil {
		return nil, fmt.Errorf("failed to list cluster instance presets for provider %q: %w", provider, err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf(
			"cannot look up the default preset for provider %q: listing cluster instance presets returned %s\n"+
				"pick a preset with --clusterpreset or --preset, %s",
			provider, resp.Status(), sizingHint(),
		)
	}

	var items []client.ClusterInstancePreset
	if resp.JSON200.Items != nil {
		items = *resp.JSON200.Items
	}
	sort.Slice(items, func(i, j int) bool { return presetName(items[i]) < presetName(items[j]) })

	var defaults []client.ClusterInstancePreset
	for _, p := range items {
		if presetProvider(p) == provider && presetTopology(p) == topology && isDefaultPreset(p) {
			defaults = append(defaults, p)
		}
	}

	switch len(defaults) {
	case 0:
		return nil, noDefaultPresetError(provider, topology, items)
	case 1:
		pr, err := presetFromCluster(&defaults[0])
		if err != nil {
			return nil, err
		}
		return &defaultPreset{name: presetName(defaults[0]), presetResult: pr}, nil
	default:
		names := make([]string, 0, len(defaults))
		for _, p := range defaults {
			names = append(names, presetName(p))
		}
		return nil, fmt.Errorf(
			"%d cluster instance presets are labelled %s=true for provider %q and topology %q: %s\npick one with --clusterpreset",
			len(defaults), defaultPresetLabel, provider, topology, strings.Join(names, ", "),
		)
	}
}

func noDefaultPresetError(provider, topology string, available []client.ClusterInstancePreset) error {
	var b strings.Builder
	fmt.Fprintf(&b,
		"provider %q has no default preset for topology %q (a ClusterInstancePreset labelled %s=true), "+
			"so nothing sets spec.components.%s.storage.size, which is required",
		provider, topology, defaultPresetLabel, engineComponent,
	)
	if len(available) > 0 {
		names := make([]string, 0, len(available))
		for _, p := range available {
			name := presetName(p)
			if t := presetTopology(p); t != "" {
				name = fmt.Sprintf("%s (%s)", name, t)
			}
			names = append(names, name)
		}
		fmt.Fprintf(&b, "\navailable cluster instance presets for provider %q: %s; pick one with --clusterpreset",
			provider, strings.Join(names, ", "),
		)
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

func isDefaultPreset(p client.ClusterInstancePreset) bool {
	return p.Metadata != nil && p.Metadata.Labels[defaultPresetLabel] == "true"
}

func presetName(p client.ClusterInstancePreset) string {
	if p.Metadata == nil {
		return ""
	}
	return p.Metadata.Name
}

func presetProvider(p client.ClusterInstancePreset) string {
	return p.Spec.ProviderRef.Name
}

func presetTopology(p client.ClusterInstancePreset) string {
	if p.Spec.Topology == nil || p.Spec.Topology.Type == nil {
		return ""
	}
	return *p.Spec.Topology.Type
}
