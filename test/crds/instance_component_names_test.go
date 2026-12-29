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
	"strings"
	"testing"
)

// TestInstanceComponentNames checks the names spec.components accepts: they
// become label values and parts of object names. The camelCase names
// providers already use stay valid.
func TestInstanceComponentNames(t *testing.T) {
	t.Parallel()

	const denied = "spec.components: Invalid value: component names must be"
	tests := []struct {
		name   string
		denied string
	}{
		{name: "engine"},
		{name: "backupAgent"},
		{name: "configServer"},
		{name: "proxy-2"},
		{name: "a"},
		{name: "a" + strings.Repeat("b", 62)},
		{name: "a" + strings.Repeat("b", 63), denied: denied},
		{name: "Engine", denied: denied},
		{name: "1engine", denied: denied},
		{name: "engine-", denied: denied},
		{name: "back_up", denied: denied},
		{name: "engine.main", denied: denied},
		{name: "", denied: denied},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := instanceObject(namespace, map[string]any{
				"providerRef": map[string]any{"name": "percona-server-mongodb"},
				"components":  map[string]any{tt.name: map[string]any{"type": "mongod"}},
			})
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}

// TestInstanceName checks the names an Instance accepts: an RFC 1035 label,
// as the name is a label value and part of Service names.
func TestInstanceName(t *testing.T) {
	t.Parallel()

	const denied = "an Instance name must be an RFC 1035 label"
	tests := []struct {
		name   string
		denied string
	}{
		{name: "db"},
		{name: "orders-db-2"},
		{name: "a" + strings.Repeat("b", 62)},
		{name: "a" + strings.Repeat("b", 63), denied: denied},
		{name: "db.prod", denied: denied},
		{name: "2db", denied: denied},
	}

	c, namespace := apiServerClient(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj := sizedInstance(namespace)
			obj.SetGenerateName("")
			obj.SetName(tt.name)
			assertDenied(t, c.Create(t.Context(), obj), tt.denied)
		})
	}
}
