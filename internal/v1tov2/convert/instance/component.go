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

	"github.com/blang/semver/v4"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// parameterConfiguration is the parameter the providers take a component's
// configuration file in.
const parameterConfiguration = "configuration"

// component builds a component of the Instance from a part of the custom
// resource. The first error stops it; done returns it.
type component struct {
	c      *converter
	name   string
	spec   oecorev1.ComponentSpec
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
// requests to {}. The providers read {} as they read unset resources, as no
// limits (spec 015, D-7), but {} says so in the Instance, as every value the
// conversion writes does.
func (b *component) unlimited() {
	b.spec.Resources = &corev1.ResourceRequirements{}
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
	b.spec.Storage = &oecorev1.Storage{Size: size, StorageClass: claim.StorageClassName}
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
		b.spec.SchedulingPolicy = &commonv1.SchedulingPolicy{}
	}
	b.spec.SchedulingPolicy.Affinity = affinity
	b.c.source(b.name, "schedulingPolicy", path)
	return b
}

// perconaAffinity copies the advanced affinity of a PXC or PSMDB component at
// path. Without one, the operators keep the pods apart by an anti-affinity
// topology key, kubernetes.io/hostname by default. A provider release with a
// default of its own gets that anti-affinity written out (operatorAffinity);
// an earlier one uses def, and a difference is reported. podLabels are the
// labels the operator selects the component's pods by, for a release that
// doesn't fill in label selectors.
func (b *component) perconaAffinity(m map[string]any, path, def string, podLabels map[string]string) *component {
	if b.err != nil {
		return b
	}
	advanced, err := decodeAffinity(object(m, "affinity", "advanced"))
	if err != nil {
		b.err = fmt.Errorf("%s.affinity.advanced: %w", path, err)
		return b
	}
	s := b.c.scheduling()
	if advanced != nil {
		field := path + ".affinity.advanced"
		if s.FillsSelectors && hasTermWithoutSelector(advanced) {
			b.c.changedf(b.c.crRef, field,
				"a pod (anti-)affinity term without a label selector selects no pods, and provider %s gives it the %s pods' labels, so the term applies to them",
				b.c.provider.Name, b.name,
			)
		}
		return b.affinity(advanced, field)
	}
	key := cmp.Or(str(m, "affinity", "antiAffinityTopologyKey"), corev1.LabelHostname)
	if s.OwnDefault {
		return b.operatorAffinity(b.c.operatorTopologyKey(key), path+".affinity", s, podLabels)
	}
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

// operatorAffinity writes out the affinity the operator gives the pods for
// the anti-affinity topology key, from the field at path: none for "none",
// otherwise a required anti-affinity among the component's pods. The
// provider release s would give a component without a schedulingPolicy an
// affinity of its own, so the policy says the operator's explicitly: {} for
// none, which the release renders as the operator's "none". The term selects
// the pods by podLabels, or by none when s fills in the component's own.
func (b *component) operatorAffinity(key, path string, s providers.Scheduling, podLabels map[string]string) *component {
	b.c.operatorAffinity[b.name] = true
	if key == affinityOff {
		b.spec.SchedulingPolicy = &commonv1.SchedulingPolicy{}
		b.c.source(b.name, "schedulingPolicy", path)
		return b
	}
	term := corev1.PodAffinityTerm{TopologyKey: key}
	if !s.FillsSelectors {
		if len(podLabels) == 0 {
			b.err = fmt.Errorf("%s: provider %s needs a label selector for the operator's anti-affinity, which the conversion doesn't know for the %s", path, b.c.provider.Name, b.name)
			return b
		}
		term.LabelSelector = &metav1.LabelSelector{MatchLabels: podLabels}
	}
	return b.affinity(&corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{term}},
	}, path)
}

// hasTermWithoutSelector reports whether a pod affinity or anti-affinity term
// of affinity has no label selector.
func hasTermWithoutSelector(affinity *corev1.Affinity) bool {
	var terms []corev1.PodAffinityTerm
	if a := affinity.PodAffinity; a != nil {
		terms = append(terms, a.RequiredDuringSchedulingIgnoredDuringExecution...)
		for _, w := range a.PreferredDuringSchedulingIgnoredDuringExecution {
			terms = append(terms, w.PodAffinityTerm)
		}
	}
	if a := affinity.PodAntiAffinity; a != nil {
		terms = append(terms, a.RequiredDuringSchedulingIgnoredDuringExecution...)
		for _, w := range a.PreferredDuringSchedulingIgnoredDuringExecution {
			terms = append(terms, w.PodAffinityTerm)
		}
	}
	return slices.ContainsFunc(terms, func(t corev1.PodAffinityTerm) bool { return t.LabelSelector == nil })
}

// scheduling returns what the provider release does with a component's
// schedulingPolicy.
func (c *converter) scheduling() providers.Scheduling {
	_, version := c.providerRelease()
	return providers.SchedulingAt(providers.Extension(c.db.Engine), version)
}

// operatorTopologyKey returns the topology key the operator keeps the pods
// apart by for the key the custom resource sets: kubernetes.io/hostname for
// one it doesn't take, as its defaults do (reconcileAffinityOpts).
func (c *converter) operatorTopologyKey(key string) string {
	valid := []string{affinityOff, corev1.LabelHostname, corev1.LabelTopologyZone, corev1.LabelTopologyRegion}
	switch {
	case c.db.Engine == inventory.EnginePXC:
		valid = append(valid, corev1.LabelFailureDomainBetaZone, corev1.LabelFailureDomainBetaRegion)
	case c.db.Engine == inventory.EnginePSMDB && crVersionBefore(str(c.cr, "spec", "crVersion"), "1.16.0"):
		valid = []string{affinityOff, corev1.LabelHostname, corev1.LabelFailureDomainBetaZone, corev1.LabelFailureDomainBetaRegion}
	}
	if slices.Contains(valid, key) {
		return key
	}
	return corev1.LabelHostname
}

// crVersionBefore reports whether crVersion, a custom resource's
// spec.crVersion, is a version before v. One that isn't a version is not.
func crVersionBefore(crVersion, v string) bool {
	got, err := semver.ParseTolerant(crVersion)
	if err != nil {
		return false
	}
	return got.LT(semver.MustParse(v))
}

// image records the image the component runs, from the field at path.
func (b *component) image(image, path string) *component {
	b.c.images = append(b.c.images, liveImage{component: b.name, field: path, image: image})
	return b
}

// serviceOf reads a Percona expose spec. The Percona Operator for MongoDB
// also reads the deprecated exposeType and serviceAnnotations.
func serviceOf(expose map[string]any) (*oecorev1.Service, error) {
	t := firstString(expose, "type", "exposeType")
	if t == "" {
		return nil, nil //nolint:nilnil // no Service type: the provider's default
	}
	svc := &oecorev1.Service{Type: corev1.ServiceType(t)}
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
		svc.LoadBalancerSourceRanges = ranges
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
