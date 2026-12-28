// everest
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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
)

// dryRunResponse is what the API server returns for a create with
// dryRun=All: the object it would have stored, server fields included.
const dryRunResponse = `{
	"apiVersion": "core.openeverest.io/v1alpha1",
	"kind": "Instance",
	"metadata": {
		"name": "my-db",
		"namespace": "everest",
		"labels": {"team": "data"},
		"annotations": {"openeverest.io/cluster-instance-preset": "psmdb-small"},
		"uid": "0b5c9f4e-6f1d-4d8a-9a57-3f3c1b2a9e10",
		"resourceVersion": "4242",
		"generation": 1,
		"creationTimestamp": "2026-12-24T10:00:00Z",
		"managedFields": [{"manager": "everest", "operation": "Update", "apiVersion": "core.openeverest.io/v1alpha1"}]
	},
	"spec": {
		"providerRef": {"name": "psmdb"},
		"topology": {"type": "replicaset"},
		"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
	},
	"status": {"phase": "Creating"}
}`

func decodeInstance(t *testing.T, raw string) *client.Instance {
	t.Helper()
	var inst client.Instance
	require.NoError(t, json.Unmarshal([]byte(raw), &inst))
	return &inst
}

func TestWriteManifest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want map[string]any
	}{
		{
			name: "server fields and status removed, the rest kept",
			in:   dryRunResponse,
			want: map[string]any{
				"apiVersion": "core.openeverest.io/v1alpha1",
				"kind":       "Instance",
				"metadata": map[string]any{
					"name":        "my-db",
					"namespace":   "everest",
					"labels":      map[string]any{"team": "data"},
					"annotations": map[string]any{"openeverest.io/cluster-instance-preset": "psmdb-small"},
				},
				"spec": map[string]any{
					"providerRef": map[string]any{"name": "psmdb"},
					"topology":    map[string]any{"type": "replicaset"},
					"components": map[string]any{
						"engine": map[string]any{"replicas": float64(3), "storage": map[string]any{"size": "25Gi"}},
					},
				},
			},
		},
		{
			name: "no creationTimestamp: null for a zero timestamp",
			in:   `{"metadata": {"name": "my-db"}, "spec": {"providerRef": {"name": "psmdb"}}}`,
			want: map[string]any{
				"metadata": map[string]any{"name": "my-db"},
				"spec":     map[string]any{"providerRef": map[string]any{"name": "psmdb"}},
			},
		},
		{
			name: "no metadata",
			in:   `{"spec": {"providerRef": {"name": "psmdb"}}, "status": {}}`,
			want: map[string]any{
				"spec": map[string]any{"providerRef": map[string]any{"name": "psmdb"}},
			},
		},
	}

	for _, tt := range tests {
		for _, asYAML := range []bool{false, true} {
			format := "json"
			if asYAML {
				format = "yaml"
			}
			t.Run(tt.name+"/"+format, func(t *testing.T) {
				t.Parallel()
				var buf bytes.Buffer
				require.NoError(t, writeManifest(&buf, decodeInstance(t, tt.in), asYAML))

				var got map[string]any
				if asYAML {
					require.NoError(t, yaml.Unmarshal(buf.Bytes(), &got))
				} else {
					require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
				}
				assert.Equal(t, tt.want, got)
				for _, key := range append([]string{"status"}, serverPopulatedMetadata()...) {
					assert.NotContains(t, buf.String(), key)
				}
			})
		}
	}
}

// TestRun_ManifestOutputModes checks which output modes write a manifest for
// Git. Not parallel: captures global os.Stdout.
//
//nolint:paralleltest // mutates global os.Stdout; must run serially
func TestRun_ManifestOutputModes(t *testing.T) {
	tests := []struct {
		name         string
		config       Config
		dryRun       string
		wantManifest bool   // the output parses as the Instance without server fields
		wantContains string // for the modes that are left as they were
	}{
		{name: "server dry run, -o yaml", config: Config{YAML: true}, dryRun: cli.DryRunServer, wantManifest: true},
		{name: "server dry run, -o json", config: Config{}, dryRun: cli.DryRunServer, wantManifest: true},
		{name: "server dry run, pretty", config: Config{Pretty: true}, dryRun: cli.DryRunServer, wantContains: "accepted by the server"},
		{name: "create, -o json", config: Config{}, wantContains: `"resourceVersion":"4242"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newRunServer(t, okProviderHandler, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				var compact bytes.Buffer
				_ = json.Compact(&compact, []byte(dryRunResponse))
				_, _ = w.Write(compact.Bytes())
			})
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

			opts := CreateOptions{
				Name:        "my-db",
				Namespace:   "everest",
				Provider:    "psmdb",
				Cluster:     "main",
				StorageSize: "25Gi",
				DryRun:      tt.dryRun,
			}
			out := captureStdout(t, func() {
				require.NoError(t, NewInstanceCreator(tt.config, zap.NewNop().Sugar()).Run(context.Background(), opts, cfgPath))
			})

			if !tt.wantManifest {
				assert.Contains(t, out, tt.wantContains)
				return
			}
			var got map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(out), &got), "JSON is YAML too")
			assert.NotContains(t, got, "status")
			metadata, ok := got["metadata"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "my-db", metadata["name"])
			assert.Equal(t, map[string]any{"team": "data"}, metadata["labels"])
			for _, key := range serverPopulatedMetadata() {
				assert.NotContains(t, metadata, key)
			}
		})
	}
}
