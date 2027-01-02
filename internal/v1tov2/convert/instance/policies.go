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
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// exposed returns the component whose Service v1 exposed as the
// DatabaseCluster's proxy: the replica set of an unsharded MongoDB, the proxy
// otherwise.
func (c *converter) exposed() string {
	if c.topology == topologyReplicaSet {
		return componentEngine
	}
	return componentProxy
}

// checkLoadBalancerConfig reports that the Instance carries the annotations
// v1 rendered from the LoadBalancerConfig the cluster used, and where the
// config differs from them.
func (c *converter) checkLoadBalancerConfig() {
	name := c.db.Proxy.LoadBalancerConfigName
	component := c.exposed()
	svc := c.spec.Components[component].Service
	// v1 applies a LoadBalancerConfig only to a load balancer.
	if name == "" || svc == nil || svc.Type != corev1.ServiceTypeLoadBalancer {
		return
	}
	c.changedf(c.dcRef, "spec.proxy.expose.loadBalancerConfigName",
		"v2 has no LoadBalancerConfigs: components[%s].service carries the annotations of %s as the Service has them",
		component, name,
	)
	if c.lbc == nil || c.lbc.GetName() != name {
		return
	}

	ref := objectRef("LoadBalancerConfig", "", name)
	annotations, _, _ := unstructured.NestedStringMap(c.lbc.Object, "spec", "annotations")
	for _, key := range slices.Sorted(maps.Keys(annotations)) {
		value := annotations[key]
		// v1 renders a template for each cluster, as the Service has it.
		if strings.Contains(value, "{{") {
			continue
		}
		field := "spec.annotations[" + key + "]"
		switch live, ok := svc.Annotations[key]; {
		case !ok:
			c.changedf(ref, field, "the Service doesn't have it, so the Instance doesn't either")
		case live != value:
			c.changedf(ref, field, "the Service has %q, which the Instance keeps", live)
		}
	}
}

// checkPodSchedulingPolicy reports that the Instance carries the affinity v1
// copied from the PodSchedulingPolicy the cluster used, and where the policy
// differs from it.
func (c *converter) checkPodSchedulingPolicy() {
	name := c.db.PodSchedulingPolicyName
	if name == "" {
		return
	}
	var components []string
	for _, component := range slices.Sorted(maps.Keys(c.spec.Components)) {
		if c.policyAffinity(component) != nil {
			components = append(components, component)
		}
	}
	if len(components) > 0 {
		c.changedf(c.dcRef, "spec.podSchedulingPolicyName",
			"v2 has no PodSchedulingPolicies: the schedulingPolicy.affinity of components %s carries the affinity of %s as the cluster runs with it",
			strings.Join(components, ", "), name,
		)
	}
	if c.psp == nil || c.psp.GetName() != name {
		return
	}

	ref := objectRef("PodSchedulingPolicy", "", name)
	// The policy's affinityConfig has a key for each engine, and one for
	// each component under it.
	engine := map[inventory.Engine]string{
		inventory.EnginePXC:        "pxc",
		inventory.EnginePSMDB:      "psmdb",
		inventory.EnginePostgreSQL: "postgresql",
	}[c.db.Engine]
	keys := map[string]string{componentEngine: "engine", componentProxy: "proxy", componentConfigServer: "configServer"}
	for _, component := range slices.Sorted(maps.Keys(keys)) {
		if _, ok := c.spec.Components[component]; !ok {
			continue
		}
		key := keys[component]
		field := "spec.affinityConfig." + engine + "." + key
		want, err := decodeAffinity(object(c.psp.Object, "spec", "affinityConfig", engine, key))
		if err != nil {
			c.changedf(ref, field, "can't be read (%v): components[%s] keeps the affinity the cluster runs with", err, component)
			continue
		}
		if live := c.policyAffinity(component); !equality.Semantic.DeepEqual(want, live) {
			c.changedf(ref, field, "differs from the affinity the cluster runs with, which components[%s] keeps", component)
		}
	}
}

// policyAffinity returns the affinity of a component the custom resource
// sets, which v1 copies from the PodSchedulingPolicy: nil for one that
// writes out the operator's default anti-affinity.
func (c *converter) policyAffinity(component string) *corev1.Affinity {
	p := c.spec.Components[component].SchedulingPolicy
	if p == nil || c.operatorAffinity[component] {
		return nil
	}
	return p.Affinity
}
