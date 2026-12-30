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

package providers_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

func TestBufferPoolSize(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		configuration string
		want          string
	}{
		{configuration: "[mysqld]\ninnodb_buffer_pool_chunk_size = 2097152\ninnodb_buffer_pool_size = 1398838681\n", want: "1398838681"},
		{configuration: "[mysqld]\ninnodb_buffer_pool_size=128M", want: "128Mi"},
		{configuration: "INNODB_BUFFER_POOL_SIZE = 4G", want: "4Gi"},
		{configuration: "innodb_buffer_pool_size = 2GB", want: "2Gi"},
		{configuration: "innodb_buffer_pool_size = 512k", want: "512Ki"},
		{configuration: "innodb_buffer_pool_size = 1T", want: "1Ti"},
		{configuration: "innodb_buffer_pool_size = 1G\ninnodb_buffer_pool_size = 8G", want: "1Gi"},
		{configuration: "[mysqld]\ninnodb_buffer_pool_instances = 1\n"},
		{configuration: ""},
	} {
		got, ok := providers.BufferPoolSize(tc.configuration)
		if tc.want == "" {
			assert.False(t, ok, "%q sets no buffer pool the provider reads", tc.configuration)
			continue
		}
		if assert.True(t, ok, tc.configuration) {
			want := resource.MustParse(tc.want)
			assert.Zero(t, want.Cmp(got), "%q: got %s, want %s", tc.configuration, got.String(), tc.want)
		}
	}
}

func TestRefusesBufferPool(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"0.5.1", "0.6.0", "0.6.1", "0.6.3", "9.9.9", "dev"} {
		_, refuses := providers.RefusesBufferPool(providers.DefaultBufferPoolRules(), providers.PXC, version)
		assert.False(t, refuses, "no PXC provider for this core refuses v1's buffer pool: 0.6.2 and 0.6.3, which have "+
			"provider-percona-xtradb-cluster#120, predate its v1 APIs, and its release is to have #124 (%s)", version,
		)
	}

	refused := providers.BufferPoolRule{Since: "0.7.0", Refuses: true, Issue: "#120"}
	admitted := providers.BufferPoolRule{Since: "0.7.1", Issue: "#124"}
	rules := map[providers.Extension][]providers.BufferPoolRule{providers.PXC: {refused, admitted}}
	for _, tc := range []struct {
		version string
		want    providers.BufferPoolRule
	}{
		{version: "0.6.1"},
		{version: "0.7.0-rc.1"},
		{version: "0.7.0", want: refused},
		{version: "v0.7.0", want: refused},
		{version: "0.7.1", want: admitted},
		{version: "1.0.0", want: admitted},
		{version: "dev", want: admitted},
	} {
		got, refuses := providers.RefusesBufferPool(rules, providers.PXC, tc.version)
		assert.Equal(t, tc.want, got, tc.version)
		assert.Equal(t, tc.want.Refuses, refuses, tc.version)
	}
	_, refuses := providers.RefusesBufferPool(rules, providers.PSMDB, "0.7.0")
	assert.False(t, refuses, "the rules are a provider's")
	_, refuses = providers.RefusesBufferPool(map[providers.Extension][]providers.BufferPoolRule{providers.PXC: {refused}}, providers.PXC, "dev")
	assert.True(t, refuses, "a version that isn't SemVer gets the latest rule")
}
