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

package inventory

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/util/sets"
)

// A Provider is named after its bare engine: provider-<x> is the name of its
// repository and chart, never of the Provider.
func TestOfficialProvidersAreBareEngineNames(t *testing.T) {
	t.Parallel()
	for _, name := range sets.List(officialProviders) {
		assert.False(t, strings.HasPrefix(name, "provider-"), "%s: a Provider is named without the provider- prefix", name)
	}
}

// Telemetry names every provider of the catalog by the name its Provider has.
func TestOfficialProvidersListTheCatalog(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name string
		why  string
	}{
		{name: "altinity-clickhouse", why: "renamed from provider-altinity-clickhouse in its 0.4.2"},
		{name: "cassandra", why: "provider-cassandra"},
		{name: "cloudnative-pg", why: "provider-cloudnative-pg"},
		{name: "kserve", why: "provider-kserve"},
		{name: "percona-postgresql", why: "provider-percona-postgresql"},
		{name: "seaweedfs", why: "provider-seaweedfs"},
		{name: "documentdb", why: "a catalog entry"},
		{name: "ducklake", why: "a catalog entry"},
		{name: "kividb", why: "a third-party catalog entry"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.True(t, officialProviders.Has(tc.name), "%s (%s) is missing", tc.name, tc.why)
		})
	}
}
