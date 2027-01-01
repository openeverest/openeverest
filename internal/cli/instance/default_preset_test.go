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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/openeverest/openeverest/client/v2"
)

// clusterPresetJSON returns the ClusterInstancePreset the test servers serve
// under name, or false if there is none. psmdbProvider names
// psmdb-replicaset-small and psmdb-standalone-small as its default presets.
func clusterPresetJSON(name string) (string, bool) {
	switch name {
	case "psmdb-large":
		return `{
			"metadata": {"name": "psmdb-large"},
			"spec": {
				"providerRef": {"name": "psmdb"},
				"topology": {"type": "replicaset"},
				"components": {"engine": {"replicas": 5, "storage": {"size": "500Gi"}}}
			}
		}`, true
	case "psmdb-replicaset-small":
		return `{
			"metadata": {"name": "psmdb-replicaset-small"},
			"spec": {
				"providerRef": {"name": "psmdb"},
				"topology": {"type": "replicaset"},
				"components": {"engine": {
					"replicas": 3,
					"storage": {"size": "25Gi"},
					"resources": {"requests": {"cpu": "1", "memory": "2Gi"}, "limits": {"cpu": "1", "memory": "2Gi"}}
				}}
			}
		}`, true
	case "psmdb-standalone-small":
		return `{
			"metadata": {"name": "psmdb-standalone-small"},
			"spec": {
				"providerRef": {"name": "psmdb"},
				"topology": {"type": "standalone"},
				"components": {"engine": {"replicas": 1, "storage": {"size": "10Gi"}}}
			}
		}`, true
	case "psmdb-any-topology":
		return `{
			"metadata": {"name": "psmdb-any-topology"},
			"spec": {
				"providerRef": {"name": "psmdb"},
				"components": {"engine": {"storage": {"size": "15Gi"}}}
			}
		}`, true
	case "psmdb-standalone-classed":
		return `{
			"metadata": {"name": "psmdb-standalone-classed"},
			"spec": {
				"providerRef": {"name": "psmdb"},
				"topology": {"type": "standalone"},
				"components": {"engine": {"replicas": 1, "storage": {"size": "10Gi", "storageClass": "fast"}}}
			}
		}`, true
	case "mysql-small":
		return `{
			"metadata": {"name": "mysql-small"},
			"spec": {
				"providerRef": {"name": "mysql"},
				"topology": {"type": "replicaset"},
				"components": {"engine": {"storage": {"size": "10Gi"}}}
			}
		}`, true
	case "my-preset":
		return string(presetJSON()), true
	case "unversioned":
		return unversionedPresetJSON, true
	}
	return "", false
}

// psmdbClusterPresetsJSON lists the psmdb presets of clusterPresetJSON, for
// the presets an error offers.
const psmdbClusterPresetsJSON = `{"items": [
	{"metadata": {"name": "psmdb-large"}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "replicaset"}}},
	{"metadata": {"name": "psmdb-replicaset-small"}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "replicaset"}}},
	{"metadata": {"name": "psmdb-standalone-small"}, "spec": {"providerRef": {"name": "psmdb"}, "topology": {"type": "standalone"}}}
]}`

// unversionedPresetJSON is a preset that pins no version.
const unversionedPresetJSON = `{"spec": {
	"providerRef": {"name": "psmdb"},
	"topology": {"type": "replicaset"},
	"components": {"engine": {"replicas": 3, "storage": {"size": "25Gi"}}}
}}`

// serveClusterPreset serves the cluster instance preset of clusterPresetJSON
// named in the path, or 404.
func serveClusterPreset(w http.ResponseWriter, r *http.Request) {
	preset, ok := clusterPresetJSON(r.PathValue("name"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(preset))
}

// serveClusterPresets makes mux serve the cluster instance presets of
// clusterPresetJSON by name.
func serveClusterPresets(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/clusters/main/cluster-instance-presets/{name}", serveClusterPreset)
}

// withDefaultPresets sets, for each topology of prov in defaults, the name of
// its default preset; an empty name clears it.
func withDefaultPresets(prov *client.Provider, defaults map[string]string) *client.Provider {
	for topology, name := range defaults {
		t := prov.Spec.Topologies[topology]
		t.DefaultPreset = name
		prov.Spec.Topologies[topology] = t
	}
	return prov
}

// defaultPresetServer serves prov, the cluster instance presets of
// clusterPresetJSON (or getStatus for every one, if it is not 0), the psmdb
// presets as the cluster preset list and an empty namespace preset list. It
// records the create request's body, the names of the presets fetched and
// the number of preset lists.
type defaultPresetServer struct {
	*httptest.Server

	mu    sync.Mutex
	body  []byte
	gets  []string
	lists atomic.Int32
}

func newDefaultPresetServer(t *testing.T, prov *client.Provider, getStatus int) *defaultPresetServer {
	t.Helper()
	s := &defaultPresetServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/clusters/main/providers/psmdb", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(prov))
	})
	mux.HandleFunc("GET /v1/clusters/main/cluster-instance-presets/{name}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.gets = append(s.gets, r.PathValue("name"))
		s.mu.Unlock()
		if getStatus != 0 {
			w.WriteHeader(getStatus)
			return
		}
		serveClusterPreset(w, r)
	})
	mux.HandleFunc("GET /v1/clusters/main/cluster-instance-presets", func(w http.ResponseWriter, r *http.Request) {
		s.lists.Add(1)
		assert.Equal(t, "psmdb", r.URL.Query().Get("provider"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(psmdbClusterPresetsJSON))
	})
	mux.HandleFunc("GET /v1/clusters/main/namespaces/everest/instance-presets", func(w http.ResponseWriter, _ *http.Request) {
		s.lists.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items": []}`))
	})
	mux.HandleFunc("GET /v1/clusters/main/namespaces/everest/instance-presets/unversioned", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(unversionedPresetJSON))
	})
	mux.HandleFunc("POST /v1/clusters/main/namespaces/everest/instances", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		s.mu.Lock()
		s.body = body
		s.mu.Unlock()
		respondCreated(w)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// run runs create of instance my-db in namespace everest with opts, and the
// YAML values in file as -f, if any.
func (s *defaultPresetServer) run(t *testing.T, l *zap.SugaredLogger, opts CreateOptions, file string) error {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(s.URL).Save(cfgPath))
	opts.Name = "my-db"
	opts.Namespace = "everest"
	opts.Cluster = "main"
	if file != "" {
		opts.ValuesFile = filepath.Join(t.TempDir(), "values.yaml")
		require.NoError(t, os.WriteFile(opts.ValuesFile, []byte(file), 0o600))
	}
	return NewInstanceCreator(Config{}, l).Run(context.Background(), opts, cfgPath)
}

func TestRun_DefaultPreset_Payloads(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc string
		// defaults, if set, replaces the default presets psmdbProvider names.
		defaults    map[string]string
		opts        CreateOptions
		file        string
		wantGets    []string
		wantLog     string
		wantPayload string
	}{
		{
			desc:     "no sizing: the default preset of the first topology is applied",
			opts:     CreateOptions{Provider: "psmdb"},
			wantGets: []string{"psmdb-replicaset-small"},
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
			desc:     "the default preset of the --topology",
			opts:     CreateOptions{Provider: "psmdb", Topology: "standalone"},
			wantGets: []string{"psmdb-standalone-small"},
			wantLog:  `Using default preset "psmdb-standalone-small" for provider "psmdb" and topology "standalone": engine: replicas=1, storage.size=10Gi`,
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
			desc:     "the default preset of a topology from --set",
			opts:     CreateOptions{Provider: "psmdb", Set: []string{"topology.type=standalone"}},
			wantGets: []string{"psmdb-standalone-small"},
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
			desc:     "the default preset of a topology from -f",
			opts:     CreateOptions{Provider: "psmdb"},
			file:     "topology:\n  type: standalone\n",
			wantGets: []string{"psmdb-standalone-small"},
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
			desc:     "a default preset that sets no topology is applied to the resolved one",
			defaults: map[string]string{"standalone": "psmdb-any-topology"},
			opts:     CreateOptions{Provider: "psmdb", Topology: "standalone"},
			wantGets: []string{"psmdb-any-topology"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-any-topology"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"storage": {"size": "15Gi"}}}
				}
			}`,
		},
		{
			desc:     "--set that sizes nothing overrides the default preset",
			opts:     CreateOptions{Provider: "psmdb", Topology: "standalone", Set: []string{"components.engine.replicas=2"}},
			wantGets: []string{"psmdb-standalone-small"},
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
			desc:     "--set storage.type=Ephemeral drops the size and storageClass of the default preset",
			defaults: map[string]string{"standalone": "psmdb-standalone-classed"},
			opts: CreateOptions{
				Provider: "psmdb", Topology: "standalone", Set: []string{"components.engine.storage.type=Ephemeral"},
			},
			wantGets: []string{"psmdb-standalone-classed"},
			wantLog:  `Using default preset "psmdb-standalone-classed" for provider "psmdb" and topology "standalone": engine: replicas=1`,
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-classed"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 1, "storage": {"type": "Ephemeral"}}}
				}
			}`,
		},
		{
			desc:     "storage.type=Ephemeral from -f drops the size of the default preset",
			opts:     CreateOptions{Provider: "psmdb", Topology: "standalone"},
			file:     "components:\n  engine:\n    storage:\n      type: Ephemeral\n",
			wantGets: []string{"psmdb-standalone-small"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-small"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 1, "storage": {"type": "Ephemeral"}}}
				}
			}`,
		},
		{
			desc:     "a storageClass given with Ephemeral is sent, for the server to refuse",
			defaults: map[string]string{"standalone": "psmdb-standalone-classed"},
			opts: CreateOptions{Provider: "psmdb", Topology: "standalone", Set: []string{
				"components.engine.storage.type=Ephemeral", "components.engine.storage.storageClass=slow",
			}},
			wantGets: []string{"psmdb-standalone-classed"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-standalone-classed"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "standalone"},
					"components": {"engine": {"replicas": 1, "storage": {"type": "Ephemeral", "storageClass": "slow"}}}
				}
			}`,
		},
		{
			desc:     "--set storage.type=Ephemeral drops the size of a --clusterpreset",
			opts:     CreateOptions{ClusterPreset: "psmdb-large", Set: []string{"components.engine.storage.type=Ephemeral"}},
			wantGets: []string{"psmdb-large"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "psmdb-large"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 5, "storage": {"type": "Ephemeral"}}}
				}
			}`,
		},
		{
			desc: "--set version overrides the provider default",
			opts: CreateOptions{Provider: "psmdb", StorageSize: "50Gi", Set: []string{"version=7.0"}},
			wantPayload: `{
				"metadata": {"name": "my-db"},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "7.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"storage": {"size": "50Gi"}}}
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
			desc:     "sizing flags override a --clusterpreset, which is used as today",
			opts:     CreateOptions{ClusterPreset: "my-preset", StorageSize: "100Gi", Memory: "8Gi"},
			wantGets: []string{"my-preset"},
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
			desc:     "a --clusterpreset that pins no version is sent without one",
			opts:     CreateOptions{ClusterPreset: "unversioned"},
			wantGets: []string{"unversioned"},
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
			desc:     "--version is written over a preset that pins none",
			opts:     CreateOptions{ClusterPreset: "unversioned", Version: "7.0"},
			wantGets: []string{"unversioned"},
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
			desc:     "--version is written over a default preset",
			opts:     CreateOptions{Provider: "psmdb", Topology: "standalone", Version: "7.0"},
			wantGets: []string{"psmdb-standalone-small"},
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
			desc:     "values file version overrides the pinned cluster preset",
			opts:     CreateOptions{ClusterPreset: "my-preset"},
			file:     "version: '7.0'\n",
			wantGets: []string{"my-preset"},
			wantPayload: `{
				"metadata": {"name": "my-db", "annotations": {"openeverest.io/cluster-instance-preset": "my-preset"}},
				"spec": {
					"providerRef": {"name": "psmdb"},
					"version": "7.0",
					"topology": {"type": "replicaset"},
					"components": {"engine": {"replicas": 3}}
				}
			}`,
		},
		{
			desc:     "--clusterpreset without sizing does not get the default",
			opts:     CreateOptions{ClusterPreset: "my-preset"},
			wantGets: []string{"my-preset"},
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

			prov := psmdbProvider()
			if tc.defaults != nil {
				prov = withDefaultPresets(prov, tc.defaults)
			}
			srv := newDefaultPresetServer(t, prov, 0)
			core, logs := observer.New(zap.InfoLevel)

			require.NoError(t, srv.run(t, zap.New(core).Sugar(), tc.opts, tc.file))
			assert.JSONEq(t, tc.wantPayload, string(srv.body))
			assert.Equal(t, tc.wantGets, srv.gets, "cluster instance presets fetched")
			assert.Zero(t, srv.lists.Load(), "no preset list is needed to find the default")
			if tc.wantGets == nil || tc.opts.ClusterPreset != "" {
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

	testCases := []struct {
		desc string
		// defaults, if set, replaces the default presets psmdbProvider names;
		// an empty name clears one.
		defaults  map[string]string
		opts      CreateOptions
		getStatus int
		wantErr   []string
		wantNoErr []string
		wantGets  []string
	}{
		{
			desc:     "a topology that names no default preset offers that topology's presets",
			defaults: map[string]string{"replicaset": ""},
			opts:     CreateOptions{Provider: "psmdb"},
			wantErr: []string{
				`provider "psmdb" has no default preset for topology "replicaset" (spec.topologies.replicaset.defaultPreset is not set), ` +
					"so nothing sets spec.components.engine.storage.size, which is required",
				"pick a preset:\n  --clusterpreset psmdb-large\n  --clusterpreset psmdb-replicaset-small\n",
				"--storage-size",
			},
			wantNoErr: []string{"psmdb-standalone-small"},
		},
		{
			desc:     "a default preset that does not exist",
			defaults: map[string]string{"replicaset": "psmdb-gone"},
			opts:     CreateOptions{Provider: "psmdb"},
			wantGets: []string{"psmdb-gone"},
			wantErr: []string{
				`provider "psmdb" has no default preset for topology "replicaset": it names "psmdb-gone" ` +
					`(spec.topologies.replicaset.defaultPreset), but cluster instance preset "psmdb-gone" does not exist`,
				"spec.components.engine.storage.size, which is required",
				"--clusterpreset psmdb-large",
				"--storage-size",
			},
		},
		{
			desc:     "a default preset of another provider is not used",
			defaults: map[string]string{"replicaset": "mysql-small"},
			opts:     CreateOptions{Provider: "psmdb"},
			wantGets: []string{"mysql-small"},
			wantErr: []string{
				`provider "psmdb" names cluster instance preset "mysql-small" as its default preset for topology "replicaset", ` +
					`but it is a preset for provider "mysql", so it is not used`,
				"--clusterpreset or --preset",
				"--storage-size",
			},
		},
		{
			desc:     "a default preset of another topology is not used",
			defaults: map[string]string{"replicaset": "psmdb-standalone-small"},
			opts:     CreateOptions{Provider: "psmdb"},
			wantGets: []string{"psmdb-standalone-small"},
			wantErr: []string{
				`provider "psmdb" names cluster instance preset "psmdb-standalone-small" as its default preset for topology "replicaset", ` +
					`but it sets topology "standalone", so it is not used`,
				"--clusterpreset or --preset",
				"--storage-size",
			},
		},
		{
			desc:      "the default preset cannot be fetched",
			opts:      CreateOptions{Provider: "psmdb"},
			getStatus: http.StatusForbidden,
			wantGets:  []string{"psmdb-replicaset-small"},
			wantErr: []string{
				`cannot get cluster instance preset "psmdb-replicaset-small", the default preset of provider "psmdb" for topology "replicaset"`,
				"403", "--clusterpreset or --preset", "--storage-size",
			},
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

			prov := psmdbProvider()
			if tc.defaults != nil {
				prov = withDefaultPresets(prov, tc.defaults)
			}
			srv := newDefaultPresetServer(t, prov, tc.getStatus)
			err := srv.run(t, zap.NewNop().Sugar(), tc.opts, "")
			require.Error(t, err)
			for _, want := range tc.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			for _, unwanted := range tc.wantNoErr {
				assert.NotContains(t, err.Error(), unwanted)
			}
			assert.Nil(t, srv.body, "nothing is created")
			assert.Equal(t, tc.wantGets, srv.gets, "cluster instance presets fetched")
		})
	}
}

func TestDropPresetVolume(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc      string
		spec      string
		overrides string
		want      string
	}{
		{
			desc:      "Ephemeral from the overrides drops the preset's size and storageClass",
			spec:      `{"components": {"engine": {"replicas": 3, "storage": {"type": "Ephemeral", "size": "10Gi", "storageClass": "fast"}}}}`,
			overrides: `{"components": {"engine": {"storage": {"type": "Ephemeral"}}}}`,
			want:      `{"components": {"engine": {"replicas": 3, "storage": {"type": "Ephemeral"}}}}`,
		},
		{
			desc:      "a size and storageClass the overrides set are kept",
			spec:      `{"components": {"engine": {"storage": {"type": "Ephemeral", "size": "5Gi", "storageClass": "slow"}}}}`,
			overrides: `{"components": {"engine": {"storage": {"type": "Ephemeral", "size": "5Gi", "storageClass": "slow"}}}}`,
			want:      `{"components": {"engine": {"storage": {"type": "Ephemeral", "size": "5Gi", "storageClass": "slow"}}}}`,
		},
		{
			desc:      "only the Ephemeral component is changed",
			spec:      `{"components": {"engine": {"storage": {"type": "Ephemeral", "size": "10Gi"}}, "proxy": {"storage": {"size": "1Gi"}}}}`,
			overrides: `{"components": {"engine": {"storage": {"type": "Ephemeral"}}}}`,
			want:      `{"components": {"engine": {"storage": {"type": "Ephemeral"}}, "proxy": {"storage": {"size": "1Gi"}}}}`,
		},
		{
			desc:      "Persistent keeps the preset's size",
			spec:      `{"components": {"engine": {"storage": {"type": "Persistent", "size": "10Gi"}}}}`,
			overrides: `{"components": {"engine": {"storage": {"type": "Persistent"}}}}`,
			want:      `{"components": {"engine": {"storage": {"type": "Persistent", "size": "10Gi"}}}}`,
		},
		{
			desc: "no overrides and no type",
			spec: `{"components": {"engine": {"storage": {"size": "10Gi"}}}}`,
			want: `{"components": {"engine": {"storage": {"size": "10Gi"}}}}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			var spec, overrides map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.spec), &spec))
			if tc.overrides != "" {
				require.NoError(t, json.Unmarshal([]byte(tc.overrides), &overrides))
			}

			dropPresetVolume(spec, overrides)

			got, err := json.Marshal(spec)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(got))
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
