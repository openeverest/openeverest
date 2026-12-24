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
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// parameterConfiguration is the parameter the providers take a component's
// configuration file in.
const parameterConfiguration = "configuration"

// component builds a component of the Instance from a part of the custom
// resource. The first error stops it; done returns it.
type component struct {
	c      *converter
	name   string
	spec   corev1alpha1.ComponentSpec
	params map[string]any
	err    error
}

func (c *converter) component(name string) *component {
	params := c.params[name]
	if params == nil {
		params = make(map[string]any)
	}
	return &component{c: c, name: name, spec: c.spec.Components[name], params: params}
}

// done adds the component to the Instance.
func (b *component) done() error {
	if b.err != nil {
		return fmt.Errorf("components[%s]: %w", b.name, b.err)
	}
	b.c.spec.Components[b.name] = b.spec
	b.c.params[b.name] = b.params
	return nil
}

func (b *component) typ(t string) *component {
	b.spec.Type = t
	return b
}

// replicas copies the integer at path.key. When it is unset, def applies,
// the operator's default; unset is an error when def is 0.
func (b *component) replicas(m map[string]any, path, key string, def int32) *component {
	if b.err != nil {
		return b
	}
	n, ok, err := int32At(m, key)
	switch {
	case err != nil:
		b.err = fmt.Errorf("%s.%s: %w", path, key, err)
	case ok:
		b.spec.Replicas = &n
		b.c.source(b.name, "replicas", path+"."+key)
	case def != 0:
		b.spec.Replicas = new(def)
	default:
		b.err = fmt.Errorf("%s.%s is not set", path, key)
	}
	return b
}

// resources copies path.resources. Where the cluster sets none, the
// component runs without limits or requests, which unlimited writes down.
func (b *component) resources(m map[string]any, path string) *component {
	if b.err != nil {
		return b
	}
	rr := &corev1.ResourceRequirements{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object(m, "resources"), rr); err != nil {
		b.err = fmt.Errorf("%s.resources: %w", path, err)
		return b
	}
	b.c.source(b.name, "resources", path+".resources")
	if len(rr.Limits) == 0 && len(rr.Requests) == 0 {
		b.unlimited()
		return b
	}
	b.spec.Resources = rr
	return b
}

// unlimited sets the resources of a component that runs without limits or
// requests. Where the provider defaults the group, {} means "none" and an
// unset group would get the provider's default, so the Instance carries {}.
// Where the group follows absence, {} means the same as unset, and the
// group is left unset: the conversion can't say "none" there (spec 015,
// §4.9).
func (b *component) unlimited() {
	if b.c.resourcesFollowAbsence(b.name) {
		b.spec.Resources = nil
		return
	}
	b.spec.Resources = &corev1.ResourceRequirements{}
}

// resourcesFollowAbsence reports whether the provider treats a component's
// resources: {} like unset resources, filling every unset value from the
// engine's, rather than as no limits. The Provider doesn't publish this class,
// so the conversion knows it for the providers it converts for: only the
// MongoDB provider's hidden members follow absence, and every other
// component's resources are defaultable. The conversion never builds hidden
// members, so that entry is there for completeness. The class isn't keyed by
// provider release because it can't change between releases (spec 015,
// §4.9, which provider-sdk's lint enforces).
func (c *converter) resourcesFollowAbsence(component string) bool {
	return c.db.Engine == inventory.EnginePSMDB && component == componentHidden
}

// storage copies the size and class of the persistent volume claim pvc at
// path. The providers always give the component a persistent volume claim:
// another volume would be replaced, data and all.
func (b *component) storage(pvc map[string]any, path string) *component {
	if b.err != nil {
		return b
	}
	if pvc == nil {
		b.err = fmt.Errorf("%s is not set: the provider gives the %s a persistent volume claim, which would replace the volume the data is on", path, b.name)
		return b
	}
	claim := &corev1.PersistentVolumeClaimSpec{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(pvc, claim); err != nil {
		b.err = fmt.Errorf("%s: %w", path, err)
		return b
	}
	size, ok := claim.Resources.Requests[corev1.ResourceStorage]
	if !ok || size.IsZero() {
		b.err = fmt.Errorf("%s.resources.requests.storage is not set", path)
		return b
	}
	b.spec.Storage = &corev1alpha1.Storage{Size: size, StorageClass: claim.StorageClassName}
	b.c.source(b.name, "storage", path)
	return b
}

// configuration copies a configuration file.
func (b *component) configuration(text string) *component {
	if strings.TrimSpace(text) != "" {
		b.params[parameterConfiguration] = text
	}
	return b
}

// service copies the Service type, annotations and load balancer source
// ranges of the expose spec at path.
func (b *component) service(expose map[string]any, path string) *component {
	if b.err != nil {
		return b
	}
	svc, err := serviceOf(expose)
	if err != nil {
		b.err = fmt.Errorf("%s: %w", path, err)
		return b
	}
	if svc != nil {
		b.spec.Service = svc
		b.c.source(b.name, "service", path)
	}
	return b
}

// affinity sets the affinity of the component's scheduling policy, from the
// field at path.
func (b *component) affinity(affinity *corev1.Affinity, path string) *component {
	if affinity == nil {
		return b
	}
	if b.spec.SchedulingPolicy == nil {
		b.spec.SchedulingPolicy = &commonv1alpha1.SchedulingPolicy{}
	}
	b.spec.SchedulingPolicy.Affinity = affinity
	b.c.source(b.name, "schedulingPolicy", path)
	return b
}

// perconaAffinity copies the advanced affinity of a PXC or PSMDB component at
// path. Without one, the operators keep the pods apart by an anti-affinity
// topology key, kubernetes.io/hostname by default, and the provider uses def;
// a difference is reported.
func (b *component) perconaAffinity(m map[string]any, path, def string) *component {
	if b.err != nil {
		return b
	}
	advanced, err := decodeAffinity(object(m, "affinity", "advanced"))
	if err != nil {
		b.err = fmt.Errorf("%s.affinity.advanced: %w", path, err)
		return b
	}
	if advanced != nil {
		return b.affinity(advanced, path+".affinity.advanced")
	}
	key := cmp.Or(str(m, "affinity", "antiAffinityTopologyKey"), corev1.LabelHostname)
	if key == def {
		return b
	}
	field := path + ".affinity.antiAffinityTopologyKey"
	if def == affinityOff {
		b.c.changedf(b.c.crRef, field,
			"the operator keeps the %s pods apart by %s, and provider %s lets them share a node unless components[%s].schedulingPolicy.affinity says otherwise",
			b.name, key, b.c.provider.Name, b.name,
		)
		return b
	}
	b.c.droppedf(b.c.crRef, field,
		"provider %s keeps the %s pods apart by %s unless components[%s].schedulingPolicy.affinity says otherwise, so the Instance can't carry %s",
		b.c.provider.Name, b.name, def, b.name, key,
	)
	return b
}

// image records the image the component runs, from the field at path.
func (b *component) image(image, path string) *component {
	b.c.images = append(b.c.images, liveImage{component: b.name, field: path, image: image})
	return b
}

// serviceOf reads a Percona expose spec. The Percona Operator for MongoDB
// also reads the deprecated exposeType and serviceAnnotations.
func serviceOf(expose map[string]any) (*corev1alpha1.Service, error) {
	t := firstString(expose, "type", "exposeType")
	if t == "" {
		return nil, nil //nolint:nilnil // no Service type: the provider's default
	}
	svc := &corev1alpha1.Service{ServiceType: corev1.ServiceType(t)}
	for _, key := range []string{"annotations", "serviceAnnotations"} {
		annotations, err := stringMap(expose, key)
		if err != nil {
			return nil, err
		}
		if len(annotations) > 0 {
			svc.Annotations = annotations
			break
		}
	}
	ranges, err := stringSlice(expose, "loadBalancerSourceRanges")
	if err != nil {
		return nil, err
	}
	if len(ranges) > 0 {
		svc.LoadBalancerService = &corev1alpha1.LoadBalancerService{SourceRanges: ranges}
	}
	return svc, nil
}

// decodeAffinity decodes an affinity, nil when unset.
func decodeAffinity(raw map[string]any) (*corev1.Affinity, error) {
	if raw == nil {
		return nil, nil //nolint:nilnil // unset
	}
	affinity := &corev1.Affinity{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, affinity); err != nil {
		return nil, err
	}
	return affinity, nil
}

// encodeParameters sets the parameters of the Instance, its topology and its
// components.
func (c *converter) encodeParameters() error {
	var err error
	if c.spec.Parameters, err = encode(c.instanceParams); err != nil {
		return fmt.Errorf("parameters: %w", err)
	}
	if c.spec.Topology.Parameters, err = encode(c.topologyParams); err != nil {
		return fmt.Errorf("topology.parameters: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(c.params)) {
		raw, err := encode(c.params[name])
		if err != nil {
			return fmt.Errorf("components[%s].parameters: %w", name, err)
		}
		component := c.spec.Components[name]
		component.Parameters = raw
		c.spec.Components[name] = component
	}
	return nil
}

// encode returns params as a raw extension, nil when empty.
func encode(params map[string]any) (*runtime.RawExtension, error) {
	if len(params) == 0 {
		return nil, nil //nolint:nilnil // no parameters
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return &runtime.RawExtension{Raw: raw}, nil
}
