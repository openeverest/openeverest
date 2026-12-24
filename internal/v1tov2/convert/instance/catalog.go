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
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// Topologies of the Percona providers.
const (
	topologyCluster    = "cluster"
	topologyReplicaSet = "replicaSet"
	topologySharded    = "sharded"
)

// selectBundle returns the first version bundle of p whose engine is build,
// the engine version the cluster runs.
func selectBundle(p *corev1alpha1.Provider, build string) (corev1alpha1.VersionBundle, error) {
	for _, b := range p.Spec.Versions {
		if b.Components[componentEngine] == build {
			return b, nil
		}
	}
	return corev1alpha1.VersionBundle{}, fmt.Errorf("provider %s has no version bundle with engine %s", p.Name, build)
}

// componentType returns the type of a component of the Instance: its own, or
// the one the Provider declares.
func (c *converter) componentType(component string) string {
	if t := c.spec.Components[component].Type; t != "" {
		return t
	}
	return c.provider.Spec.Components[component].Type
}

// bundleImage returns the image the provider runs a component with when the
// Instance sets none: the image of the version the bundle gives the
// component, else the default of its type.
func (c *converter) bundleImage(component string) string {
	ct := c.provider.Spec.ComponentTypes[c.componentType(component)]
	if version, ok := c.bundle.Components[component]; ok {
		for _, v := range ct.Versions {
			if v.Version == version {
				return v.Image
			}
		}
	}
	return c.defaultImage(c.componentType(component))
}

// defaultImage returns the image of the default version of a component type.
func (c *converter) defaultImage(componentType string) string {
	ct := c.provider.Spec.ComponentTypes[componentType]
	for _, v := range ct.Versions {
		if v.Version == ct.DefaultVersion {
			return v.Image
		}
	}
	return ""
}

// supports reports whether the topology's component takes a ComponentSpec
// field. A component without supportedFields takes every field.
func (c *converter) supports(component, field string) bool {
	member, ok := c.provider.Spec.Topologies[c.topology].Components[component]
	if !ok {
		return false
	}
	if member.SupportedFields == nil || member.SupportedFields.OpenAPIV3Schema == nil {
		return true
	}
	_, ok = member.SupportedFields.OpenAPIV3Schema.Properties[field]
	return ok
}

// pinImages keeps the image each component runs: the bundle's image when it
// is the running one, else the running one, set on the component. A provider
// that doesn't take the component's image would change it, so that is an
// error.
func (c *converter) pinImages() error {
	for _, live := range c.images {
		want := c.bundleImage(live.component)
		if live.image == "" || live.image == want {
			continue
		}
		if !c.supports(live.component, "image") {
			return fmt.Errorf("%s is %s, but provider %s runs the %s with %s in version bundle %s and can't keep another image: adopting would change it%s. "+
				"If the cluster's crVersion upgrade is pending in v1, run it first: it moves the cluster to the images of its operator's version",
				live.field, live.image, c.provider.Name, live.component, want, c.bundle.Name, restartedBy(live.component),
			)
		}
		component := c.spec.Components[live.component]
		component.Image = live.image
		c.spec.Components[live.component] = component
		c.source(live.component, "image", live.field)
		c.changedf(c.crRef, live.field,
			"the cluster runs %s, not %s as version bundle %s gives: the Instance pins it in components[%s].image, so changing spec.version later doesn't change it",
			live.image, want, c.bundle.Name, live.component,
		)
	}
	return nil
}

// pruneUnsupportedFields removes from each component the fields its topology
// doesn't declare in supportedFields, which the provider's admission rejects,
// and reports them. It refuses to remove a data-bearing field, which the
// provider would replace with its default.
func (c *converter) pruneUnsupportedFields() error {
	topology := c.provider.Spec.Topologies[c.topology]
	for _, name := range slices.Sorted(maps.Keys(c.spec.Components)) {
		member, ok := topology.Components[name]
		if !ok {
			return fmt.Errorf("the %s topology of provider %s has no %s component", c.topology, c.provider.Name, name)
		}
		if member.SupportedFields == nil || member.SupportedFields.OpenAPIV3Schema == nil {
			continue
		}
		kept, removed, err := prune(c.spec.Components[name], member.SupportedFields.OpenAPIV3Schema)
		if err != nil {
			return fmt.Errorf("components[%s]: %w", name, err)
		}
		for _, field := range removed {
			if dataBearing(field) {
				return fmt.Errorf("the %s topology of provider %s doesn't take components[%s].%s, so adopting would replace the cluster's %s with the provider's default: convert it for a release of the provider that takes it",
					c.topology, c.provider.Name, name, field, cmp.Or(c.sourceOf(name, field), field),
				)
			}
		}
		c.spec.Components[name] = kept
		for _, field := range removed {
			c.droppedf(c.crRef, c.sourceOf(name, field),
				"the %s topology of provider %s doesn't take components[%s].%s, so the Instance can't carry it",
				c.topology, c.provider.Name, name, field,
			)
		}
	}
	return nil
}

// dataBearing reports whether a component field is one the provider renders
// a default for when the Instance doesn't set it: dropping it would change
// what runs, not leave it alone.
func dataBearing(field string) bool {
	top, _, _ := strings.Cut(field, ".")
	switch top {
	case "storage", "resources", "image":
		return true
	default:
		return false
	}
}

// restartedBy says what changing a component's image restarts, beyond the
// component's own pods.
func restartedBy(component string) string {
	if component == componentBackupAgent {
		return ", which restarts the database pods: the backup agent runs in them"
	}
	return ""
}

// sourceOf returns the field of the custom resource a component field, or the
// field holding it, came from.
func (c *converter) sourceOf(component, field string) string {
	for f := field; f != ""; {
		if src, ok := c.sources[component][f]; ok {
			return src
		}
		i := strings.LastIndex(f, ".")
		if i < 0 {
			break
		}
		f = f[:i]
	}
	return ""
}

// prune removes from component the fields schema doesn't declare, at any
// depth the schema declares properties, and returns their dotted paths. The
// type and the parameters aren't core fields: the catalog and the parameters
// schema check them.
func prune(component corev1alpha1.ComponentSpec, schema *apiextensionsv1.JSONSchemaProps) (corev1alpha1.ComponentSpec, []string, error) {
	typ, params := component.Type, component.Parameters
	component.Type, component.Parameters = "", nil
	value, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&component)
	if err != nil {
		return component, nil, fmt.Errorf("encode: %w", err)
	}
	removed := removeUndeclared(value, schema, "")

	var out corev1alpha1.ComponentSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(value, &out); err != nil {
		return component, nil, fmt.Errorf("decode: %w", err)
	}
	out.Type, out.Parameters = typ, params
	return out, removed, nil
}

func removeUndeclared(value map[string]any, schema *apiextensionsv1.JSONSchemaProps, prefix string) []string {
	var removed []string
	for _, name := range slices.Sorted(maps.Keys(value)) {
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		property, ok := schema.Properties[name]
		if !ok {
			delete(value, name)
			removed = append(removed, path)
			continue
		}
		nested, ok := value[name].(map[string]any)
		if !ok || len(property.Properties) == 0 {
			continue
		}
		inner := removeUndeclared(nested, &property, path)
		removed = append(removed, inner...)
		if len(inner) > 0 && len(nested) == 0 {
			delete(value, name)
		}
	}
	return removed
}
