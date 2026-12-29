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

package crds_test

import (
	"fmt"
	"testing"
)

// TestInstanceService checks the Service settings a component accepts.
func TestInstanceService(t *testing.T) {
	t.Parallel()

	// The schema reports paths with dots and CEL rules with a map key.
	const (
		path    = "spec.components.engine.service."
		celPath = "spec.components[engine].service."
	)
	annotations := func(n int) map[string]any {
		out := make(map[string]any, n)
		for i := range n {
			out[fmt.Sprintf("example.com/a%d", i)] = "v"
		}
		return out
	}
	ranges := func(n int) []any {
		out := make([]any, 0, n)
		for i := range n {
			out = append(out, fmt.Sprintf("10.0.%d.0/24", i))
		}
		return out
	}
	tests := []struct {
		name    string
		service map[string]any
		denied  string
	}{
		{name: "a load balancer", service: map[string]any{
			"type":                     "LoadBalancer",
			"annotations":              map[string]any{"service.beta.kubernetes.io/aws-load-balancer-internal": "true"},
			"loadBalancerSourceRanges": []any{"10.0.0.0/8", "192.168.1.10", "2001:db8::/32", "2001:db8::1"},
		}},
		{name: "a node port", service: map[string]any{"type": "NodePort"}},
		{name: "an external name", service: map[string]any{"type": "ExternalName"}, denied: path + `type: Unsupported value: "ExternalName"`},
		{name: "64 annotations", service: map[string]any{"annotations": annotations(64)}},
		{name: "65 annotations", service: map[string]any{"annotations": annotations(65)}, denied: path + "annotations: Too many"},
		{name: "64 source ranges", service: map[string]any{"type": "LoadBalancer", "loadBalancerSourceRanges": ranges(64)}},
		{name: "65 source ranges", service: map[string]any{"type": "LoadBalancer", "loadBalancerSourceRanges": ranges(65)}, denied: path + "loadBalancerSourceRanges: Too many"},
		{name: "a repeated source range", service: map[string]any{"loadBalancerSourceRanges": []any{"10.0.0.0/8", "10.0.0.0/8"}}, denied: `loadBalancerSourceRanges[1]: Duplicate value: "10.0.0.0/8"`},
		{name: "a host name", service: map[string]any{"loadBalancerSourceRanges": []any{"db.example.com"}}, denied: celPath + `loadBalancerSourceRanges[0]: Invalid value: "db.example.com": must be an IP address or a CIDR range`},
		{name: "a bad prefix", service: map[string]any{"loadBalancerSourceRanges": []any{"10.0.0.0/33"}}, denied: "must be an IP address or a CIDR range"},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			set(tt.service, "components", "engine", "service")(specOf(t, obj))
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}
