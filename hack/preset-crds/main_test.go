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

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStrip(t *testing.T) {
	t.Parallel()

	in := []byte(`---
spec:
  versions:
  - schema:
      openAPIV3Schema:
        properties:
          a:
            type: string
            x-kubernetes-validations:
            - message: immutable
              rule: self == oldSelf
          b:
            type: object
            x-kubernetes-validations:
            - message: kept
              rule: has(self.c)
            - message: dropped
              rule: '!has(oldSelf.c) || has(self.c)'
`)
	want := `---
spec:
  versions:
  - schema:
      openAPIV3Schema:
        properties:
          a:
            type: string
          b:
            type: object
            x-kubernetes-validations:
            - message: kept
              rule: has(self.c)
`
	got, err := strip(in)
	require.NoError(t, err)
	assert.Equal(t, want, string(got))
}

func TestStripDefaults(t *testing.T) {
	t.Parallel()

	in := []byte(`---
spec:
  versions:
  - schema:
      openAPIV3Schema:
        properties:
          spec:
            properties:
              default:
                type: string
              list:
                items:
                  properties:
                    mode:
                      default: Count
                      type: string
                  type: object
                type: array
              map:
                additionalProperties:
                  default: ClusterIP
                  type: string
                type: object
              policy:
                default: Cascade
                type: string
            type: object
`)
	want := `---
spec:
  versions:
  - schema:
      openAPIV3Schema:
        properties:
          spec:
            properties:
              default:
                type: string
              list:
                items:
                  properties:
                    mode:
                      type: string
                  type: object
                type: array
              map:
                additionalProperties:
                  type: string
                type: object
              policy:
                type: string
            type: object
`
	got, err := strip(in)
	require.NoError(t, err)
	assert.Equal(t, want, string(got))
}

// TestStripRendersLikeControllerGen checks that rendering a CRD again
// changes nothing but the rules, so the generated presets keep the layout
// of every other CRD. The CRD has neither a default nor a transition rule.
func TestStripRendersLikeControllerGen(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "api", "crds", "backup.openeverest.io_backupstorageclasses.yaml"))
	require.NoError(t, err)
	// A top-level transition rule makes strip render the whole manifest.
	withRule := append(append([]byte{}, data...), []byte("x-kubernetes-validations:\n- rule: self == oldSelf\n")...)
	got, err := strip(withRule)
	require.NoError(t, err)
	assert.Equal(t, string(data), string(got))
}
