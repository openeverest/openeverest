// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const providerReadme = "# provider\n\n## Compatibility\n\n" +
	"| provider-percona-server-mongodb | OpenEverest | Percona Operator for MongoDB | Kubernetes |\n" +
	"|---|---|---|---|\n" +
	"| `0.7.x` | `2.0.0-alpha.2` | `1.24.x` | `1.35+` |\n" +
	"| `0.6.x` | `2.0.0-alpha.1` | `1.23.x` | `1.32` – `1.34` |\n" +
	"\nMore text.\n"

func TestAddCompatRow(t *testing.T) {
	t.Parallel()
	out, changed, err := addCompatRow(providerReadme, "1.0", "2.0.0")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Contains(t, out, "|---|---|---|---|\n| `1.0.x` | `2.0.0` | `1.24.x` | `1.35+` |\n| `0.7.x` | `2.0.0-alpha.2`")
	assert.Contains(t, out, "| `1.0.x`", "what the release workflows grep for")

	again, changed, err := addCompatRow(out, "1.0", "2.0.0")
	require.NoError(t, err)
	assert.False(t, changed, "a series with a row keeps it")
	assert.Equal(t, out, again)
}

func TestAddCompatRowMonitoring(t *testing.T) {
	t.Parallel()
	readme := "| Parameter | OpenEverest core | Default |\n| --- | --- | --- |\n| `url` | `x` | `y` |\n\n" +
		"| monitoring-pmm | OpenEverest | PMM |\n| --- | --- | --- |\n| `0.1.x` | `2.0.0-alpha.2` | `3.x` |\n"
	out, changed, err := addCompatRow(readme, "0.2", "2.0.0-rc.1")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Contains(t, out, "| --- | --- | --- |\n| `0.2.x` | `2.0.0-rc.1` | `3.x` |\n| `0.1.x`", "the table of series, not the first table naming OpenEverest")
	assert.Contains(t, out, "| `url` | `x` | `y` |\n\n", "other tables are left alone")
}

func TestAddCompatRowNoTable(t *testing.T) {
	t.Parallel()
	_, _, err := addCompatRow("# plugin\n\nNo table.\n", "0.2", "2.0.0")
	require.ErrorContains(t, err, "no compatibility table")
}
