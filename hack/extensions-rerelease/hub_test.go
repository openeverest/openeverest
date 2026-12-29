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
)

const formula = `spec:
  artifacts:
    chart:
      defaultChannel: stable
      channels:
        stable:
          ref: oci://ghcr.io/openeverest/charts/provider-percona-server-mongodb
          # pinned
          version: "0.7.3"
        edge:
          ref: oci://ghcr.io/openeverest/charts/provider-percona-server-mongodb-dev
          version: 0.0.0-abc

  install:
    helm:
      version: "keep"
`

func TestBumpFormula(t *testing.T) {
	t.Parallel()
	out, from, ok := bumpFormula([]byte(formula), chartRegistry+"provider-percona-server-mongodb", "1.0.0")
	assert.True(t, ok)
	assert.Equal(t, "0.7.3", from)
	assert.Contains(t, string(out), "          # pinned\n          version: \"1.0.0\"\n")
	assert.Contains(t, string(out), "version: 0.0.0-abc", "another channel's chart is left alone")
	assert.Contains(t, string(out), `version: "keep"`)

	_, _, ok = bumpFormula([]byte(formula), chartRegistry+"provider-percona-server-mysql", "1.0.0")
	assert.False(t, ok)
}
