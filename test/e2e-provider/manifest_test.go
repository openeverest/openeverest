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
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	yamlutil "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/openeverest/openeverest/provider-runtime/v2/uischema"
)

func TestProviderManifestUISchema(t *testing.T) {
	t.Parallel()

	type providerDocument struct {
		Kind string `json:"kind"`
		Spec struct {
			UISchema map[string]any `json:"uiSchema"`
		} `json:"spec"`
	}

	manifest, err := os.ReadFile("manifest.yaml")
	require.NoError(t, err)

	decoder := yamlutil.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	var provider *providerDocument
	for {
		var document providerDocument
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if document.Kind == "Provider" {
			provider = &document
			break
		}
	}

	require.NotNil(t, provider, "manifest must contain a Provider")
	require.NotEmpty(t, provider.Spec.UISchema, "Provider must define its wizard uiSchema")
	require.Empty(t, uischema.Validate(uischema.Input{UISchema: provider.Spec.UISchema}))
}
