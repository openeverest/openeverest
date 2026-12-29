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

package common

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

// The golden files of the data of the settings ConfigMap, in
// testdata/formats, one per format, named after the release that
// introduced it. settings oidc configure writes it through kubeconfig, the
// chart renders it from server.oidc (the -chart files, as its
// install_objects_test pins), and servers of other versions read both. A
// changed format gets a new file and currentSettingsFormat moves to it: an
// existing file is never edited, and every one must still read.
const currentSettingsFormat = "testdata/formats/settings-2.0.yaml"

// goldenOIDC is the OIDC configuration of every golden file.
func goldenOIDC() OIDCConfig {
	return OIDCConfig{
		IssuerURL: "https://idp.example.com/realms/openeverest",
		ClientID:  "openeverest",
		Scopes:    []string{"openid", "profile", "email", "groups"},
	}
}

// TestSettingsFormatWrite checks that the settings the CLI writes for the
// golden OIDC configuration are the current golden file, byte for byte.
func TestSettingsFormatWrite(t *testing.T) {
	t.Parallel()

	oidc := goldenOIDC()
	raw, err := oidc.Raw()
	require.NoError(t, err)
	data, err := (&EverestSettings{OIDCConfigRaw: raw}).ToMap()
	require.NoError(t, err)
	got, err := yaml.Marshal(data)
	require.NoError(t, err)

	want, err := os.ReadFile(currentSettingsFormat)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

// TestSettingsFormatRead checks that every golden file still reads as the
// golden OIDC configuration.
func TestSettingsFormatRead(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("testdata/formats/settings-*.yaml")
	require.NoError(t, err)
	require.Contains(t, files, filepath.FromSlash(currentSettingsFormat))
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(f) //nolint:gosec // the test's own files
			require.NoError(t, err)
			var data map[string]string
			require.NoError(t, yaml.Unmarshal(b, &data))
			var settings EverestSettings
			require.NoError(t, settings.FromMap(data))
			oidc, err := settings.OIDCConfig()
			require.NoError(t, err)
			assert.Equal(t, goldenOIDC(), oidc)
		})
	}
}
