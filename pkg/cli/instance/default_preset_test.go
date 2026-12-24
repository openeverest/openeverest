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
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// defaultPresetsJSON lists, for provider psmdb, a default preset for each of
// psmdbProvider's topologies and one preset that is not a default.
const defaultPresetsJSON = `{"items": [
	{
		"metadata": {"name": "psmdb-large"},
		"spec": {
			"providerRef": {"name": "psmdb"},
			"topology": {"type": "replicaset"},
			"components": {"engine": {"replicas": 5, "storage": {"size": "500Gi"}}}
		}
	},
	{
		"metadata": {"name": "psmdb-replicaset-small", "labels": {"openeverest.io/default-preset": "true"}},
		"spec": {
			"providerRef": {"name": "psmdb"},
			"topology": {"type": "replicaset"},
			"components": {"engine": {
				"replicas": 3,
				"storage": {"size": "25Gi"},
				"resources": {"requests": {"cpu": "1", "memory": "2Gi"}, "limits": {"cpu": "1", "memory": "2Gi"}}
			}}
		}
	},
	{
		"metadata": {"name": "psmdb-standalone-small", "labels": {"openeverest.io/default-preset": "true"}},
		"spec": {
			"providerRef": {"name": "psmdb"},
			"topology": {"type": "standalone"},
			"components": {"engine": {"replicas": 1, "storage": {"size": "10Gi"}}}
		}
	}
]}`

// serveDefaultPresets makes mux list defaultPresetsJSON as the cluster
// instance presets.
func serveDefaultPresets(mux *http.ServeMux) {
	mux.HandleFunc("/v1/clusters/main/cluster-instance-presets", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(defaultPresetsJSON))
	})
}

// presetListServer serves psmdbProvider, the given list of cluster instance
// presets (or listStatus instead) and the my-preset ClusterInstancePreset, and
// records the create request's body and the number of list requests.
type presetListServer struct {
	*httptest.Server

	body  []byte
	lists atomic.Int32
}

// unversionedPresetHandler serves a preset that pins no version.
func unversionedPresetHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"spec": {
		"providerRef": {"name": "psmdb"},
		"topology": {"type": "replicaset"},
		"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
	}}`))
}

func newPresetListServer(t *testing.T, listStatus int, list string) *presetListServer {
	t.Helper()
	s := &presetListServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/providers/psmdb", okProviderHandler)
	mux.HandleFunc("/v1/clusters/main/cluster-instance-presets", func(w http.ResponseWriter, r *http.Request) {
		s.lists.Add(1)
		assert.Equal(t, "psmdb", r.URL.Query().Get("provider"))
		if listStatus != http.StatusOK {
			w.WriteHeader(listStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(list))
	})
	mux.HandleFunc("/v1/clusters/main/cluster-instance-presets/my-preset", okPresetHandler)
	mux.HandleFunc("/v1/clusters/main/cluster-instance-presets/unversioned", unversionedPresetHandler)
	mux.HandleFunc("/v1/clusters/main/namespaces/everest/instance-presets/unversioned", unversionedPresetHandler)
	mux.HandleFunc("/v1/clusters/main/namespaces/", func(w http.ResponseWriter, r *http.Request) {
		var err error
		s.body, err = io.ReadAll(r.Body)
		assert.NoError(t, err)
		respondCreated(w)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *presetListServer) run(t *testing.T, l *zap.SugaredLogger, opts CreateOptions) error {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(s.URL).Save(cfgPath))
	opts.Name = "my-db"
	opts.Namespace = "everest"
	opts.Cluster = "main"
	return NewInstanceCreator(Config{}, l).Run(context.Background(), opts, cfgPath)
}

func TestRun_DefaultPreset_Payloads(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc        string
		opts        CreateOptions
		wantLookup  bool
		wantLog     string
		wantPayload string
	}{
		{
			desc:       "no sizing: the default preset of the first topology is applied",
			opts:       CreateOptions{Provider: "psmdb"},
			wantLookup: true,
			wantLog: `Using default preset "psmdb-replicaset-small" for provider "psmdb" and topology "replicaset": ` +
				`engine: replicas=3, storage.size=25Gi, requests.cpu=1, requests.memory=2Gi, limits.cpu=1, limits.memory=2Gi`,
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-replicaset-small"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "replicaset"},
					"components": {"engine": {
						"replicas": 3,
						"storage": {"size": "25Gi"},
						"resources": {"requests": {"cpu": "1", "memory": "2Gi"}, "limits": {"cpu": "1", "memory": "2Gi"}}
					}}
				}
			}`,
		},
		{
			desc:       "the default preset of the chosen topology",
			opts:       CreateOptions{Provider: "psmdb", Topology: "standalone"},
			wantLookup: true,
			wantLog:    `Using default preset "psmdb-standalone-small" for provider "psmdb" and topology "standalone": engine: replicas=1, storage.size=10Gi`,
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-small"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 1, "storage": {"size": "10Gi"}}}
				}
			}`,
		},
		{
			desc:       "--set that sizes nothing overrides the default preset",
			opts:       CreateOptions{Provider: "psmdb", Topology: "standalone", Set: []string{"components.engine.replicas=2"}},
			wantLookup: true,
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-small"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 2, "storage": {"size": "10Gi"}}}
				}
			}`,
		},
		{
			desc: "--storage-size skips the default preset",
			opts: CreateOptions{Provider: "psmdb", StorageSize: "50Gi"},
			wantPayload: `{
				"metadata": {"name": "my-db"},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"storage": {"size": "50Gi"}}}
				}
			}`,
		},
		{
			desc: "--cpu and --memory set requests and limits and skip the default preset",
			opts: CreateOptions{Provider: "psmdb", CPU: "500m", Memory: "1Gi"},
			wantPayload: `{
				"metadata": {"name": "my-db"},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"resources": {
						"requests": {"cpu": "500m", "memory": "1Gi"},
						"limits": {"cpu": "500m", "memory": "1Gi"}
					}}}
				}
			}`,
		},
		{
			desc: "storage.size through --set skips the default preset",
			opts: CreateOptions{Provider: "psmdb", Set: []string{"components.engine.storage.size=40Gi"}},
			wantPayload: `{
				"metadata": {"name": "my-db"},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"storage": {"size": "40Gi"}}}
				}
			}`,
		},
		{
			desc: "--storage-size wins over --set",
			opts: CreateOptions{Provider: "psmdb", StorageSize: "60Gi", Set: []string{"components.engine.storage.size=40Gi"}},
			wantPayload: `{
				"metadata": {"name": "my-db"},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"storage": {"size": "60Gi"}}}
				}
			}`,
		},
		{
			desc: "sizing flags override a --clusterpreset, which is used as today",
			opts: CreateOptions{ClusterPreset: "my-preset", StorageSize: "100Gi", Memory: "8Gi"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "my-preset"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {
						"replicas": 3,
						"storage": {"size": "100Gi"},
						"resources": {"requests": {"memory": "8Gi"}, "limits": {"memory": "8Gi"}}
					}}
				}
			}`,
		},
		{
			desc: "a --clusterpreset that pins no version is sent without one",
			opts: CreateOptions{ClusterPreset: "unversioned"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "unversioned"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
				}
			}`,
		},
		{
			desc: "a --preset that pins no version is sent without one",
			opts: CreateOptions{Preset: "unversioned"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/instance-preset": "unversioned"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
				}
			}`,
		},
		{
			desc: "--version is written over a preset that pins none",
			opts: CreateOptions{ClusterPreset: "unversioned", Version: "7.0"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "unversioned"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "7.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
				}
			}`,
		},
		{
			desc:       "--version is written over a default preset",
			opts:       CreateOptions{Provider: "psmdb", Topology: "standalone", Version: "7.0"},
			wantLookup: true,
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-small"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "7.0",
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 1, "storage": {"size": "10Gi"}}}
				}
			}`,
		},
		{
			desc: "--clusterpreset without sizing does not look up the default",
			opts: CreateOptions{ClusterPreset: "my-preset"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "my-preset"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "8.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 3}}
				}
			}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			srv := newPresetListServer(t, http.StatusOK, defaultPresetsJSON)
			core, logs := observer.New(zap.InfoLevel)

			require.NoError(t, srv.run(t, zap.New(core).Sugar(), tc.opts))
			assert.JSONEq(t, tc.wantPayload, string(srv.body))
			if tc.wantLookup {
				assert.Equal(t, int32(1), srv.lists.Load(), "default preset lookups")
			} else {
				assert.Zero(t, srv.lists.Load(), "default preset lookups")
				assert.Zero(t, logs.FilterMessageSnippet("default preset").Len())
			}
			if tc.wantLog != "" {
				assert.Equal(t, 1, logs.FilterMessage(tc.wantLog).Len(), "logged: %v", logs.All())
			}
		})
	}
}

func TestRun_DefaultPreset_Errors(t *testing.T) {
	t.Parallel()

	const notDefault = `{"items": [
		{"metadata": {"name": "psmdb-large"}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "replicaset"}}},
		{"metadata": {"name": "psmdb-tiny", "labels": {"openeverest.io/default-preset": "false"}}, "spec": {"providerRef": {"name": "psmdb"}}},
		{"metadata": {"name": "psmdb-standalone-small", "labels": {"openeverest.io/default-preset": "true"}},
		 "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "standalone"}}}
	]}`
	const twoDefaults = `{"items": [
		{"metadata": {"name": "b", "labels": {"openeverest.io/default-preset": "true"}}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "replicaset"}}},
		{"metadata": {"name": "a", "labels": {"openeverest.io/default-preset": "true"}}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "replicaset"}}}
	]}`

	testCases := []struct {
		desc       string
		opts       CreateOptions
		listStatus int
		list       string
		wantErr    []string
		wantNoErr  []string
		wantLookup bool
	}{
		{
			desc:       "no default preset for the topology lists the others",
			opts:       CreateOptions{Provider: "psmdb"},
			listStatus: http.StatusOK,
			list:       notDefault,
			wantLookup: true,
			wantErr: []string{
				`provider "psmdb" has no default preset for topology "replicaset"`,
				"openeverest.io/default-preset=true",
				"spec.components.engine.storage.size",
				"psmdb-large (replicaset), psmdb-standalone-small (standalone), psmdb-tiny",
				"--clusterpreset",
				"--storage-size",
			},
		},
		{
			desc:       "no presets at all suggests --storage-size",
			opts:       CreateOptions{Provider: "psmdb"},
			listStatus: http.StatusOK,
			list:       `{"items": []}`,
			wantLookup: true,
			wantErr:    []string{"spec.components.engine.storage.size", "--storage-size"},
			wantNoErr:  []string{"available"},
		},
		{
			desc:       "two default presets for one topology",
			opts:       CreateOptions{Provider: "psmdb"},
			listStatus: http.StatusOK,
			list:       twoDefaults,
			wantLookup: true,
			wantErr:    []string{`2 cluster instance presets are labelled openeverest.io/default-preset=true`, "a, b", "--clusterpreset"},
		},
		{
			desc:       "the presets cannot be listed",
			opts:       CreateOptions{Provider: "psmdb"},
			listStatus: http.StatusForbidden,
			wantLookup: true,
			wantErr:    []string{"cannot look up the default preset", "403", "--clusterpreset or --preset", "--storage-size"},
		},
		{
			desc:    "--storage-size that is not a quantity",
			opts:    CreateOptions{Provider: "psmdb", StorageSize: "lots"},
			wantErr: []string{`invalid --storage-size "lots"`},
		},
		{
			desc:    "--storage-size of zero",
			opts:    CreateOptions{Provider: "psmdb", StorageSize: "0"},
			wantErr: []string{`invalid --storage-size "0": must be greater than zero`},
		},
		{
			desc:    "negative --cpu",
			opts:    CreateOptions{Provider: "psmdb", CPU: "-1"},
			wantErr: []string{`invalid --cpu "-1": must be greater than zero`},
		},
		{
			desc:    "--memory that is not a quantity",
			opts:    CreateOptions{Provider: "psmdb", Memory: "2GB!"},
			wantErr: []string{`invalid --memory "2GB!"`},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			srv := newPresetListServer(t, tc.listStatus, tc.list)
			err := srv.run(t, zap.NewNop().Sugar(), tc.opts)
			require.Error(t, err)
			for _, want := range tc.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			for _, unwanted := range tc.wantNoErr {
				assert.NotContains(t, err.Error(), unwanted)
			}
			assert.Nil(t, srv.body, "nothing is created")
			if tc.wantLookup {
				assert.Equal(t, int32(1), srv.lists.Load())
			} else {
				assert.Zero(t, srv.lists.Load())
			}
		})
	}
}

func TestSpecifiesSizing(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc string
		spec map[string]any
		want bool
	}{
		{"nil spec", nil, false},
		{"no components", map[string]any{"backup": map[string]any{"enabled": true}}, false},
		{"replicas only", map[string]any{componentsKey: map[string]any{"engine": map[string]any{"replicas": 3}}}, false},
		{"storage class only", map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"storage": map[string]any{"storageClass": "fast"}},
		}}, false},
		{"engine storage size", map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"storage": map[string]any{"size": "10Gi"}},
		}}, true},
		{"proxy resources", map[string]any{componentsKey: map[string]any{
			"proxy": map[string]any{"resources": map[string]any{"limits": map[string]any{"memory": "1Gi"}}},
		}}, true},
		{"resources cleared with null", map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"resources": nil},
		}}, true},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, specifiesSizing(tc.spec))
		})
	}
}

func TestSizingOverrides(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc string
		opts CreateOptions
		want map[string]any
	}{
		{"no flags", CreateOptions{}, nil},
		{"storage only", CreateOptions{StorageSize: "10Gi"}, map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"storage": map[string]any{"size": "10Gi"}},
		}}},
		{"cpu only", CreateOptions{CPU: "2"}, map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"resources": map[string]any{
				"requests": map[string]any{"cpu": "2"},
				"limits":   map[string]any{"cpu": "2"},
			}},
		}}},
		{"all three", CreateOptions{StorageSize: "10Gi", CPU: "1", Memory: "2Gi"}, map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{
				"storage": map[string]any{"size": "10Gi"},
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "1", "memory": "2Gi"},
					"limits":   map[string]any{"cpu": "1", "memory": "2Gi"},
				},
			},
		}}},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, sizingOverrides(tc.opts))
		})
	}
}

func TestSizingSummary(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc string
		spec map[string]any
		want string
	}{
		{"no components", make(map[string]any), ""},
		{"component without sizing", map[string]any{componentsKey: map[string]any{
			"engine": map[string]any{"version": "8.0"},
		}}, ""},
		{"components in name order, nulls skipped", map[string]any{componentsKey: map[string]any{
			"proxy": map[string]any{"replicas": float64(2), "resources": map[string]any{"limits": map[string]any{"memory": "512Mi", "cpu": nil}}},
			"engine": map[string]any{
				"replicas": float64(3),
				"storage":  map[string]any{"size": "25Gi"},
				"resources": map[string]any{
					"requests": map[string]any{"cpu": "1", "memory": "2Gi"},
					"limits":   map[string]any{"cpu": "1", "memory": "2Gi"},
				},
			},
		}}, "engine: replicas=3, storage.size=25Gi, requests.cpu=1, requests.memory=2Gi, limits.cpu=1, limits.memory=2Gi; " +
			"proxy: replicas=2, limits.memory=512Mi"},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, sizingSummary(tc.spec))
		})
	}
}
