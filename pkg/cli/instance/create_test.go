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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/v2/client"
	"github.com/openeverest/openeverest/v2/pkg/cli"
	"github.com/openeverest/openeverest/v2/pkg/cli/config"
	"github.com/openeverest/openeverest/v2/pkg/common"
)

// ---- helpers ----------------------------------------------------------------

// Aliases for the anonymous structs oapi-codegen emits for the Provider CR, so
// a new field on the spec is one edit here rather than five.
type (
	schemaEnvelope = struct {
		OpenAPIV3Schema any `json:"openAPIV3Schema,omitempty"` //nolint:tagliatelle
	}
	topologyComponent = struct {
		Optional        *bool           `json:"optional,omitempty"`
		SupportedFields *schemaEnvelope `json:"supportedFields,omitempty"`
	}
	topologySpec = struct {
		Components       *map[string]topologyComponent `json:"components,omitempty"`
		DefaultPreset    *string                       `json:"defaultPreset,omitempty"`
		ParametersSchema *schemaEnvelope               `json:"parametersSchema,omitempty"`
	}
)

// buildProvider builds a minimal Provider fixture for tests.
func buildProvider(name string, versions []struct {
	name      string
	isDefault bool
}, topologies map[string][]string,
) *client.Provider {
	meta := metav1.ObjectMeta{Name: name}

	prov := &client.Provider{
		Metadata: &meta,
	}

	var vers []struct {
		Components *map[string]string `json:"components,omitempty"`
		Name       string             `json:"name"`
	}
	for _, v := range versions {
		vers = append(vers, struct {
			Components *map[string]string `json:"components,omitempty"`
			Name       string             `json:"name"`
		}{
			Name: v.name,
		})
		if v.isDefault {
			prov.Spec.DefaultVersion = new(v.name)
		}
	}

	topos := map[string]topologySpec{}
	for topo, comps := range topologies {
		compMap := map[string]topologyComponent{}
		for _, c := range comps {
			compMap[c] = topologyComponent{}
		}
		topos[topo] = topologySpec{Components: &compMap}
	}

	globalComps := map[string]struct {
		ParametersSchema *struct {
			OpenAPIV3Schema any `json:"openAPIV3Schema,omitempty"` //nolint:tagliatelle
		} `json:"parametersSchema,omitempty"`
		Type *string `json:"type,omitempty"`
	}{}
	for _, comps := range topologies {
		for _, c := range comps {
			globalComps[c] = struct {
				ParametersSchema *struct {
					OpenAPIV3Schema any `json:"openAPIV3Schema,omitempty"` //nolint:tagliatelle
				} `json:"parametersSchema,omitempty"`
				Type *string `json:"type,omitempty"`
			}{Type: new(c + "-type")}
		}
	}

	prov.Spec.Versions = &vers
	prov.Spec.Topologies = &topos
	prov.Spec.Components = &globalComps
	return prov
}

// newTestConfig returns a config with a single context pointing at serverURL.
func newTestConfig(serverURL string) *config.Config {
	host := serverURL[len("http://"):]
	srvName := host
	userName := "admin@" + srvName
	return &config.Config{
		APIVersion:     "config.openeverest.io/v1alpha1",
		Kind:           "ClientConfig",
		CurrentContext: userName,
		Contexts: []config.NamedContext{
			{Name: userName, Context: config.Context{Server: srvName, User: userName}},
		},
		Servers: []config.NamedServer{
			{Name: srvName, Server: config.Server{URL: serverURL}},
		},
		Users: []config.NamedUser{
			{Name: userName, User: config.User{
				AccessToken:  "test-token",
				RefreshToken: "rt-test",
				ExpiresAt:    time.Now().Add(time.Hour),
			}},
		},
	}
}

// ---- defaultVersion ---------------------------------------------------------

func TestDefaultVersion_ReturnsDefaultBundle(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", []struct {
		name      string
		isDefault bool
	}{
		{"7.0", false},
		{"8.0", true},
	}, nil)
	assert.Equal(t, "8.0", defaultVersion(prov))
}

func TestDefaultVersion_FallsBackToFirst(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", []struct {
		name      string
		isDefault bool
	}{
		{"7.0", false},
		{"8.0", false},
	}, nil)
	assert.Equal(t, "7.0", defaultVersion(prov))
}

func TestDefaultVersion_NoVersions(t *testing.T) {
	t.Parallel()
	prov := &client.Provider{}
	assert.Equal(t, "", defaultVersion(prov))
}

// ---- firstTopology ----------------------------------------------------------

func TestFirstTopology_AlphabeticalOrder(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{
		"standalone": {"engine"},
		"replicaset": {"engine", "proxy"},
	})
	assert.Equal(t, "replicaset", firstTopology(prov))
}

func TestFirstTopology_NoTopologies(t *testing.T) {
	t.Parallel()
	prov := &client.Provider{}
	assert.Equal(t, "", firstTopology(prov))
}

// ---- validateTopology -------------------------------------------------------

func TestValidateTopology_Valid(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine"}})
	assert.NoError(t, validateTopology("replicaset", prov))
}

func TestValidateTopology_Invalid(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{
		"standalone": {"engine"},
		"replicaset": {"engine"},
	})
	err := validateTopology("sharded", prov)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sharded")
	assert.Contains(t, err.Error(), "replicaset")
	assert.Contains(t, err.Error(), "standalone")
}

// ---- validateComponentNames (via the same patchedComponents(parseSetFlags(...))
// path create.Run and update.Run both use, so -f is covered along with --set) --

func namesFromSet(t *testing.T, setFlags []string) []string {
	t.Helper()
	overrides, err := parseSetFlags(setFlags)
	require.NoError(t, err)
	return patchedComponents(overrides)
}

func TestValidateComponentNames_ValidPath(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine", "proxy"}})
	err := validateComponentNames(namesFromSet(t, []string{"components.engine.replicas=3"}), prov, "replicaset")
	assert.NoError(t, err)
}

func TestValidateComponentNames_InvalidComponent(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine", "proxy"}})
	err := validateComponentNames(namesFromSet(t, []string{"components.mongos.replicas=3"}), prov, "replicaset")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mongos")
	assert.Contains(t, err.Error(), "engine")
	assert.Contains(t, err.Error(), "proxy")
}

func TestValidateComponentNames_NonComponentPathSkipped(t *testing.T) {
	t.Parallel()
	// --set backup.enabled=true is not a components.* path — must not be rejected
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine"}})
	err := validateComponentNames(namesFromSet(t, []string{"backup.enabled=true"}), prov, "replicaset")
	assert.NoError(t, err)
}

func TestValidateComponentNames_EmptyTopologyFallsBackToGlobal(t *testing.T) {
	t.Parallel()
	// Topology has no components (simulates API stripping null entries).
	// Validation should fall back to spec.components.
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine"}})
	// Override: topology map exists but components map is nil inside it.
	empty := map[string]topologySpec{
		"replicaset": {Components: nil},
	}
	prov.Spec.Topologies = &empty
	// engine IS in spec.components (set by buildProvider), so this should pass.
	err := validateComponentNames(namesFromSet(t, []string{"components.engine.replicas=3"}), prov, "replicaset")
	assert.NoError(t, err)
}

// The bug this refactor fixes: a misspelt component supplied via -f, not --set,
// used to sail through because the old check only parsed opts.Set strings.
func TestValidateComponentNames_CatchesTypoFromValuesFileShapedMap(t *testing.T) {
	t.Parallel()
	prov := buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine", "proxy"}})
	// Shape a -f-file-like map directly, the way buildSpecOverrides would produce
	// it from YAML, rather than going through --set string parsing.
	overrides := map[string]any{
		"components": map[string]any{
			"engien": map[string]any{"replicas": 5},
		},
	}
	err := validateComponentNames(patchedComponents(overrides), prov, "replicaset")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "engien")
}

// ---- parseSetFlags ----------------------------------------------------------

func TestParseSetFlags_IntCoercion(t *testing.T) {
	t.Parallel()
	m, err := parseSetFlags([]string{"components.engine.replicas=3"})
	require.NoError(t, err)
	comps := m["components"].(map[string]any)
	engine := comps["engine"].(map[string]any)
	assert.Equal(t, int64(3), engine["replicas"])
}

func TestParseSetFlags_BoolCoercion(t *testing.T) {
	t.Parallel()
	m, err := parseSetFlags([]string{"backup.enabled=true"})
	require.NoError(t, err)
	backup := m["backup"].(map[string]any)
	assert.Equal(t, true, backup["enabled"])
}

func TestParseSetFlags_StringFallback(t *testing.T) {
	t.Parallel()
	m, err := parseSetFlags([]string{"components.engine.storage.size=50Gi"})
	require.NoError(t, err)
	comps := m["components"].(map[string]any)
	engine := comps["engine"].(map[string]any)
	storage := engine["storage"].(map[string]any)
	assert.Equal(t, "50Gi", storage["size"])
}

func TestParseSetFlags_NullCoercion(t *testing.T) {
	t.Parallel()
	m, err := parseSetFlags([]string{"version=null"})
	require.NoError(t, err)
	value, present := m["version"]
	require.True(t, present, "null must survive as a member: it is what removes the field")
	assert.Nil(t, value)
}

func TestParseSetFlags_MissingEquals(t *testing.T) {
	t.Parallel()
	_, err := parseSetFlags([]string{"components.engine.replicas"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be in the form")
}

func TestParseSetFlags_EmptyPath(t *testing.T) {
	t.Parallel()
	_, err := parseSetFlags([]string{"=value"})
	require.Error(t, err)
}

// --set has no notion of list indices; deepSet would otherwise build the literal
// map key "storages[0]" instead of indexing, which then reads as a schema typo
// (unknown field) rather than "indexing isn't supported here".
func TestParseSetFlags_ListIndexRejected(t *testing.T) {
	t.Parallel()
	_, err := parseSetFlags([]string{"backup.storages[0].pitr.enabled=true"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not support list indices")
	assert.Contains(t, err.Error(), "-f")
}

func TestParseSetFlags_ConflictingPaths(t *testing.T) {
	t.Parallel()
	// First sets engine to a scalar, second tries to descend into it.
	_, err := parseSetFlags([]string{"components.engine=5", "components.engine.replicas=3"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting")
}

func TestParseSetFlags_Empty(t *testing.T) {
	t.Parallel()
	m, err := parseSetFlags(nil)
	require.NoError(t, err)
	assert.Nil(t, m)
}

// ---- deepMerge --------------------------------------------------------------

func TestDeepMerge_ScalarOverride(t *testing.T) {
	t.Parallel()
	dst := map[string]any{"a": 1}
	src := map[string]any{"a": 2}
	deepMerge(dst, src)
	assert.Equal(t, 2, dst["a"])
}

func TestDeepMerge_NestedMerge(t *testing.T) {
	t.Parallel()
	dst := map[string]any{"engine": map[string]any{"replicas": 1, "size": "10Gi"}}
	src := map[string]any{"engine": map[string]any{"replicas": 3}}
	deepMerge(dst, src)
	eng := dst["engine"].(map[string]any)
	assert.Equal(t, 3, eng["replicas"])
	assert.Equal(t, "10Gi", eng["size"]) // preserved
}

func TestDeepMerge_NewKey(t *testing.T) {
	t.Parallel()
	dst := map[string]any{"a": 1}
	src := map[string]any{"b": 2}
	deepMerge(dst, src)
	assert.Equal(t, 1, dst["a"])
	assert.Equal(t, 2, dst["b"])
}

// ---- buildPayload -----------------------------------------------------------

func TestBuildPayload_BasicFields(t *testing.T) {
	t.Parallel()
	p := buildPayload("my-db", "psmdb", "8.0", "replicaset", nil, nil)
	spec := p["spec"].(map[string]any)
	assert.Equal(t, map[string]any{"name": "psmdb"}, spec["providerRef"])
	assert.Equal(t, "8.0", spec["version"])
	topo := spec["topology"].(map[string]any)
	assert.Equal(t, "replicaset", topo["type"])
	meta := p["metadata"].(map[string]any)
	assert.Equal(t, "my-db", meta["name"])
}

func TestBuildPayload_ExplicitFlagsWinOverOverrides(t *testing.T) {
	t.Parallel()
	overrides := map[string]any{"providerRef": map[string]any{"name": "wrong"}, "version": "wrong"}
	p := buildPayload("db", "psmdb", "8.0", "standalone", overrides, nil)
	spec := p["spec"].(map[string]any)
	assert.Equal(t, map[string]any{"name": "psmdb"}, spec["providerRef"])
	assert.Equal(t, "8.0", spec["version"])
}

func TestBuildPayload_EmptyVersionAndTopologyOmitted(t *testing.T) {
	t.Parallel()
	p := buildPayload("db", "psmdb", "", "", nil, nil)
	spec := p["spec"].(map[string]any)
	_, hasVersion := spec["version"]
	_, hasTopology := spec["topology"]
	assert.False(t, hasVersion)
	assert.False(t, hasTopology)
}

// ---- loadValuesFile ---------------------------------------------------------

func TestLoadValuesFile_Valid(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(f, []byte("components:\n  engine:\n    replicas: 3\n"), 0o600))
	m, err := loadValuesFile(f)
	require.NoError(t, err)
	comps := m["components"].(map[string]any)
	engine := comps["engine"].(map[string]any)
	assert.Equal(t, 3, engine["replicas"])
}

func TestLoadValuesFile_MissingFile(t *testing.T) {
	t.Parallel()
	_, err := loadValuesFile("/nonexistent/values.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot read")
}

func TestLoadValuesFile_InvalidYAML(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "bad.yaml")
	require.NoError(t, os.WriteFile(f, []byte(":\t:bad"), 0o600))
	_, err := loadValuesFile(f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot parse")
}

// ---- buildSpecOverrides -----------------------------------------------------

func TestBuildSpecOverrides_SetWinsOverFile(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(f, []byte("components:\n  engine:\n    replicas: 1\n"), 0o600))
	m, err := buildSpecOverrides(f, []string{"components.engine.replicas=5"})
	require.NoError(t, err)
	comps := m["components"].(map[string]any)
	engine := comps["engine"].(map[string]any)
	assert.Equal(t, int64(5), engine["replicas"])
}

func TestBuildSpecOverrides_FileOnly(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(f, []byte("backup:\n  enabled: true\n"), 0o600))
	m, err := buildSpecOverrides(f, nil)
	require.NoError(t, err)
	backup := m["backup"].(map[string]any)
	assert.Equal(t, true, backup["enabled"])
}

func TestBuildSpecOverrides_SetOnly(t *testing.T) {
	t.Parallel()
	m, err := buildSpecOverrides("", []string{"components.engine.replicas=3"})
	require.NoError(t, err)
	comps := m["components"].(map[string]any)
	engine := comps["engine"].(map[string]any)
	assert.Equal(t, int64(3), engine["replicas"])
}

// ---- validateServerURL / normalizeServerURL ---------------------------------

func TestValidateServerURL(t *testing.T) {
	t.Parallel()
	assert.NoError(t, cli.ValidateServerURL("http://localhost:8080"))
	assert.NoError(t, cli.ValidateServerURL("https://prod.example.com"))
	assert.Error(t, cli.ValidateServerURL("localhost:8080"))
	assert.Error(t, cli.ValidateServerURL("ftp://bad.example.com"))
}

func TestNormalizeServerURL(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "http://localhost:8080/v1", cli.NormalizeServerURL("http://localhost:8080"))
	assert.Equal(t, "http://localhost:8080/v1", cli.NormalizeServerURL("http://localhost:8080/"))
	assert.Equal(t, "http://localhost:8080/v1", cli.NormalizeServerURL("http://localhost:8080/v1"))
}

// ---- Run integration tests --------------------------------------------------

// newRunServer returns a test server that handles /v1/clusters/main/providers/{p}
// and /v1/clusters/main/namespaces/{ns}/instances with the provided handlers,
// and serves the cluster instance presets of clusterPresetJSON.
func newRunServer(t *testing.T, providerHandler, createHandler http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	serveClusterPresets(mux)
	mux.HandleFunc("/v1/clusters/main/providers/psmdb", providerHandler)
	mux.HandleFunc("/v1/clusters/main/namespaces/", createHandler)
	return httptest.NewServer(mux)
}

// respondCreated writes a minimal 201 instance body, as the real API does; the
// non-wait JSON path needs a parseable body to emit.
func respondCreated(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"metadata":{"name":"my-db"}}`))
}

// psmdbProvider marks every component optional, so Run tests about other
// behaviour need no --set; TestRun_MissingComponents covers required ones.
// It names psmdb-replicaset-small and psmdb-standalone-small, which
// clusterPresetJSON serves, as its default presets.
func psmdbProvider() *client.Provider {
	prov := buildProvider("psmdb", []struct {
		name      string
		isDefault bool
	}{{"8.0", true}}, map[string][]string{
		"replicaset": {"engine", "proxy"},
		"standalone": {"engine"},
	})
	for _, topo := range *prov.Spec.Topologies {
		for name, comp := range *topo.Components {
			comp.Optional = new(true)
			(*topo.Components)[name] = comp
		}
	}
	return withDefaultPresets(prov, map[string]string{
		"replicaset": "psmdb-replicaset-small",
		"standalone": "psmdb-standalone-small",
	})
}

func TestRun_HappyPath(t *testing.T) {
	t.Parallel()

	provHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(psmdbProvider())
	}
	createHandler := func(w http.ResponseWriter, _ *http.Request) {
		respondCreated(w)
	}

	srv := newRunServer(t, provHandler, createHandler)
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
	}, cfgPath)
	assert.NoError(t, err)
}

func TestRun_PrintsAPIWarnings(t *testing.T) {
	t.Parallel()

	createHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Warning", `299 - "secret \"db-creds\" named by spec.userSecretRef not found"`)
		respondCreated(w)
	}

	srv := newRunServer(t, okProviderHandler, createHandler)
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	core, logs := observer.New(zap.WarnLevel)
	opts := CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
	}
	err := NewInstanceCreator(Config{}, zap.New(core).Sugar()).Run(context.Background(), opts, cfgPath)
	require.NoError(t, err)
	assert.Equal(t, 1, logs.FilterMessage(`secret "db-creds" named by spec.userSecretRef not found`).Len())
}

func TestRun_ClientDryRunSendsNothing(t *testing.T) {
	t.Parallel()

	srv := newRunServer(t, okProviderHandler, func(w http.ResponseWriter, _ *http.Request) {
		assert.Fail(t, "a client dry run must not send the instance")
		w.WriteHeader(http.StatusInternalServerError)
	})
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	opts := CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		DryRun:    cli.DryRunClient,
	}
	err := NewInstanceCreator(Config{}, zap.NewNop().Sugar()).Run(context.Background(), opts, cfgPath)
	require.NoError(t, err)
}

func TestRun_ServerDryRunSendsDryRunAll(t *testing.T) {
	t.Parallel()

	var created atomic.Bool
	srv := newRunServer(t, okProviderHandler, func(w http.ResponseWriter, r *http.Request) {
		created.Store(true)
		assert.Equal(t, "All", r.URL.Query().Get("dryRun"))
		respondCreated(w)
	})
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	opts := CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		DryRun:    cli.DryRunServer,
	}
	err := NewInstanceCreator(Config{}, zap.NewNop().Sugar()).Run(context.Background(), opts, cfgPath)
	require.NoError(t, err)
	assert.True(t, created.Load())
}

func TestRun_UsesDeclaredDefaultTopology(t *testing.T) {
	t.Parallel()

	provider := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"spec":{"defaultTopology":"standalone","topologies":{
			"replicaset":{"defaultPreset":"psmdb-replicaset-small"},
			"standalone":{"defaultPreset":"psmdb-standalone-small"}
		}}}`))
	}
	var body []byte
	srv := newRunServer(t, provider, func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		respondCreated(w)
	})
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	opts := CreateOptions{Name: "my-db", Namespace: "everest", Provider: "psmdb", Cluster: "main"}
	require.NoError(t, NewInstanceCreator(Config{}, zap.NewNop().Sugar()).Run(context.Background(), opts, cfgPath))
	assert.Contains(t, string(body), `"topology":{"type":"standalone"}`)
}

// TestRun_MissingComponents covers a topology whose required components
// the user leaves unset: nothing fills them in, so the CLI fails before
// sending, naming the --set paths and that topology's presets.
func TestRun_MissingComponents(t *testing.T) {
	t.Parallel()

	presets := `
		{"metadata":{"name":"psmdb-rs"},"spec":{"providerRef":{"name":"psmdb"},"topology":{"type":"replicaset"}}},
		{"metadata":{"name":"psmdb-sharded"},"spec":{"providerRef":{"name":"psmdb"},"topology":{"type":"sharded"}}}`
	// The provider's default presets: the replicaset one sets no component,
	// the standalone one sizes the engine.
	defaults := map[string]string{
		"psmdb-default": `{"metadata":{"name":"psmdb-default"},
			"spec":{"providerRef":{"name":"psmdb"},"topology":{"type":"replicaset"}}}`,
		"psmdb-standalone-default": `{"metadata":{"name":"psmdb-standalone-default"},
			"spec":{"providerRef":{"name":"psmdb"},"topology":{"type":"standalone"},"components":{"engine":{"storage":{"size":"10Gi"}}}}}`,
	}
	clusterPresets := `{"items":[` + presets + `,` + defaults["psmdb-default"] + `,` + defaults["psmdb-standalone-default"] + `]}`
	namespacePresets := `{"items":[` + presets + `]}`
	tests := []struct {
		name       string
		set        []string
		file       string
		wantErr    []string
		notWant    []string
		wantPreset string
	}{
		{
			name: "components the default preset leaves unset are named, with the other presets",
			wantErr: []string{
				`requires component(s) engine, proxy, which the default preset "psmdb-default" does not set;`,
				"--set components.engine.<field>=<value>",
				"--set components.proxy.<field>=<value>",
				"or start from another preset:",
				"--clusterpreset psmdb-rs",
				"--preset psmdb-rs",
			},
			notWant: []string{"--clusterpreset psmdb-default"},
		},
		{
			name:    "only the unset component is named",
			set:     []string{"components.engine.replicas=3"},
			wantErr: []string{`requires component(s) proxy, which the default preset "psmdb-default" does not set;`},
		},
		{
			name: "with sizing given no default preset is applied, and every preset is offered",
			set:  []string{"components.engine.storage.size=10Gi"},
			wantErr: []string{
				`requires component(s) proxy;`,
				"or start from a preset:",
				"--clusterpreset psmdb-default",
				"--clusterpreset psmdb-rs",
			},
			notWant: []string{"which the default preset"},
		},
		{
			name:       "set components are sent",
			set:        []string{"components.engine.replicas=3", "components.proxy.replicas=2"},
			wantPreset: "psmdb-default",
		},
		{
			name:       "a topology from --set is the one checked, and its default preset applied",
			set:        []string{"topology.type=standalone", "components.engine.replicas=1"},
			wantPreset: "psmdb-standalone-default",
		},
		{
			name:       "a topology from -f is the one checked, and its default preset applied",
			file:       "topology:\n  type: standalone\n",
			wantPreset: "psmdb-standalone-default",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var (
				created atomic.Bool
				body    []byte
			)
			mux := http.NewServeMux()
			mux.HandleFunc("/v1/clusters/main/providers/psmdb", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				prov := withDefaultPresets(
					buildProvider("psmdb", nil, map[string][]string{"replicaset": {"engine", "proxy"}, "standalone": {"engine"}}),
					map[string]string{"replicaset": "psmdb-default", "standalone": "psmdb-standalone-default"},
				)
				if err := json.NewEncoder(w).Encode(prov); err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
				}
			})
			listPresets := func(list string) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(list))
				}
			}
			mux.HandleFunc("GET /v1/clusters/main/cluster-instance-presets", listPresets(clusterPresets))
			mux.HandleFunc("GET /v1/clusters/main/cluster-instance-presets/{name}", func(w http.ResponseWriter, r *http.Request) {
				preset, ok := defaults[r.PathValue("name")]
				if !ok {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(preset))
			})
			mux.HandleFunc("GET /v1/clusters/main/namespaces/everest/instance-presets", listPresets(namespacePresets))
			mux.HandleFunc("POST /v1/clusters/main/namespaces/everest/instances", func(w http.ResponseWriter, r *http.Request) {
				var err error
				body, err = io.ReadAll(r.Body)
				assert.NoError(t, err)
				created.Store(true)
				respondCreated(w)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

			opts := CreateOptions{Name: "my-db", Namespace: "everest", Provider: "psmdb", Cluster: "main", Set: tt.set}
			if tt.file != "" {
				opts.ValuesFile = filepath.Join(t.TempDir(), "values.yaml")
				require.NoError(t, os.WriteFile(opts.ValuesFile, []byte(tt.file), 0o600))
			}
			err := NewInstanceCreator(Config{}, zap.NewNop().Sugar()).Run(context.Background(), opts, cfgPath)
			if len(tt.wantErr) == 0 {
				require.NoError(t, err)
				require.True(t, created.Load())
				var sent struct {
					Metadata struct {
						Annotations map[string]string `json:"annotations"`
					} `json:"metadata"`
				}
				require.NoError(t, json.Unmarshal(body, &sent))
				assert.Equal(t, tt.wantPreset, sent.Metadata.Annotations[common.ClusterInstancePresetAnnotation])
				return
			}
			require.Error(t, err)
			for _, want := range tt.wantErr {
				assert.Contains(t, err.Error(), want)
			}
			for _, notWant := range append(tt.notWant, "psmdb-sharded") {
				assert.NotContains(t, err.Error(), notWant)
			}
			assert.False(t, created.Load(), "an Instance missing required components must not be sent")
		})
	}
}

func TestRun_DryRunWithWaitRejected(t *testing.T) {
	t.Parallel()

	opts := CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		DryRun:    cli.DryRunServer,
		Wait:      true,
	}
	err := NewInstanceCreator(Config{}, zap.NewNop().Sugar()).Run(context.Background(), opts, filepath.Join(t.TempDir(), "config.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--wait")
}

func TestRun_ProviderNotFound(t *testing.T) {
	t.Parallel()

	srv := newRunServer(t,
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
	)
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestRun_InstanceAlreadyExists(t *testing.T) {
	t.Parallel()

	provHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(psmdbProvider())
	}
	createHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}

	srv := newRunServer(t, provHandler, createHandler)
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
}

func TestRun_InvalidTopology(t *testing.T) {
	t.Parallel()

	provHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(psmdbProvider())
	}

	srv := newRunServer(t, provHandler, func(w http.ResponseWriter, _ *http.Request) {})
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		Topology:  "sharded",
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sharded")
	assert.Contains(t, err.Error(), "valid topologies")
}

func TestRun_InvalidComponent(t *testing.T) {
	t.Parallel()

	provHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(psmdbProvider())
	}

	srv := newRunServer(t, provHandler, func(w http.ResponseWriter, _ *http.Request) {})
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		Set:       []string{"components.mongos.replicas=3"},
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mongos")
	assert.Contains(t, err.Error(), "valid components")
}

func TestRun_NoActiveContext(t *testing.T) {
	t.Parallel()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, (&config.Config{
		APIVersion:     "config.openeverest.io/v1alpha1",
		Kind:           "ClientConfig",
		CurrentContext: "missing",
	}).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no active context")
}

func TestRun_ContextFlag(t *testing.T) {
	t.Parallel()

	provHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(psmdbProvider())
	}
	createHandler := func(w http.ResponseWriter, _ *http.Request) {
		respondCreated(w)
	}

	srv := newRunServer(t, provHandler, createHandler)
	defer srv.Close()

	// Config has two contexts; currentContext points to "other".
	host := srv.URL[len("http://"):]
	cfg := &config.Config{
		APIVersion:     "config.openeverest.io/v1alpha1",
		Kind:           "ClientConfig",
		CurrentContext: "other@other",
		Contexts: []config.NamedContext{
			{Name: "other@other", Context: config.Context{Server: "other", User: "other@other"}},
			{Name: "admin@" + host, Context: config.Context{Server: host, User: "admin@" + host}},
		},
		Servers: []config.NamedServer{
			{Name: host, Server: config.Server{URL: srv.URL}},
		},
		Users: []config.NamedUser{
			{Name: "admin@" + host, User: config.User{
				AccessToken: "test-token",
				ExpiresAt:   time.Now().Add(time.Hour),
			}},
		},
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, cfg.Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		Context:   "admin@" + host,
	}, cfgPath)
	assert.NoError(t, err)
}

func TestRun_UnknownContext(t *testing.T) {
	t.Parallel()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig("http://localhost:9999").Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	err := ic.Run(context.Background(), CreateOptions{
		Name:      "my-db",
		Namespace: "everest",
		Provider:  "psmdb",
		Cluster:   "main",
		Context:   "nonexistent",
	}, cfgPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent")
}

// ---- preset Run tests -------------------------------------------------------

// newRunServerWithPresets serves both preset kinds: clusterPresetHandler for
// ClusterInstancePreset get and presetHandler for InstancePreset get.
func newRunServerWithPresets(t *testing.T, providerHandler, createHandler, clusterPresetHandler, presetHandler http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/clusters/main/providers/psmdb", providerHandler)
	mux.HandleFunc("/v1/clusters/main/namespaces/", createHandler)
	mux.HandleFunc("/v1/clusters/main/namespaces/{namespace}/instance-presets/{name}", presetHandler)
	mux.HandleFunc("/v1/clusters/main/cluster-instance-presets/", clusterPresetHandler)
	return httptest.NewServer(mux)
}

// presetJSON returns a minimal InstancePreset JSON fixture for provider "psmdb"
// with version "8.0" and topology "replicaset" (matching psmdbProvider).
func presetJSON() []byte {
	return []byte(`{
		"spec": {
			"providerRef": {"name": "psmdb"},
			"version": "8.0",
			"topology": {"type": "replicaset"},
			"components": {"engine": {"replicas": 3}}
		}
	}`)
}

func okPresetHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(presetJSON())
}

func okProviderHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(psmdbProvider()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// TestRun_WithClusterInstancePreset_Payloads checks the full JSON payload submitted to the
// create endpoint for various preset + override combinations.
func TestRun_WithClusterInstancePreset_Payloads(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc        string
		opts        CreateOptions
		wantPayload string
	}{
		{
			desc: "happy path: annotation stamped, version and topology from preset",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "psmdb",
				Cluster:       "main",
				ClusterPreset: "my-preset",
			},
			wantPayload: `{
   "metadata":{
      "name":"my-db",
      "annotations":{
         "openeverest.io/cluster-instance-preset": "my-preset"
      }
   },
   "spec":{
      "providerRef":{"name":"psmdb"},
      "version":"8.0",
      "topology":{
         "type":"replicaset"
      },
      "components":{
         "engine":{
            "replicas":3
         }
      }
   }
}`,
		},
		{
			desc: "set overrides preset; annotation still stamped",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "psmdb",
				Cluster:       "main",
				ClusterPreset: "my-preset",
				Set:           []string{"components.engine.replicas=5"},
			},
			wantPayload: `{
   "metadata": {
      "name": "my-db",
      "annotations": {
         "openeverest.io/cluster-instance-preset": "my-preset"
      }
   },
   "spec": {
      "providerRef": {"name": "psmdb"},
      "version": "8.0",
      "topology": {
         "type": "replicaset"
      },
      "components": {
         "engine": {
            "replicas": 5
         }
      }
   }
}`,
		},
		{
			desc: "explicit version overrides preset version",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "psmdb",
				Cluster:       "main",
				ClusterPreset: "my-preset",
				Version:       "7.0",
			},
			wantPayload: `{
   "metadata": {
      "name": "my-db",
      "annotations": {
         "openeverest.io/cluster-instance-preset": "my-preset"
      }
   },
   "spec": {
      "providerRef": {"name": "psmdb"},
      "version": "7.0",
      "topology": {
         "type": "replicaset"
      },
      "components": {
         "engine": {
            "replicas": 3
         }
      }
   }
}`,
		},
		{
			desc: "provider derived from preset when omitted",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Cluster:       "main",
				ClusterPreset: "my-preset",
			},
			wantPayload: `{
   "metadata": {
      "name": "my-db",
      "annotations": {
         "openeverest.io/cluster-instance-preset": "my-preset"
      }
   },
   "spec": {
      "providerRef": {"name": "psmdb"},
      "version": "8.0",
      "topology": {
         "type": "replicaset"
      },
      "components": {
         "engine": {
            "replicas": 3
         }
      }
   }
}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			var (
				got     []byte
				readErr error
			)
			srv := newRunServerWithPresets(t, okProviderHandler,
				func(w http.ResponseWriter, r *http.Request) {
					got, readErr = io.ReadAll(r.Body)
					assert.NoError(t, readErr)
					respondCreated(w)
				},
				okPresetHandler,
				func(_ http.ResponseWriter, _ *http.Request) {
					t.Error("instance preset endpoint must not be called for --clusterpreset")
				},
			)
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

			ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
			require.NoError(t, ic.Run(context.Background(), tc.opts, cfgPath))
			assert.JSONEq(t, tc.wantPayload, string(got))
		})
	}
}

// TestRun_WithClusterInstancePreset_Errors checks that invalid preset usage returns the right errors.
func TestRun_WithClusterInstancePreset_Errors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc         string
		opts         CreateOptions
		presetStatus int
		wantErr      string
	}{
		{
			desc: "provider mismatch",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "postgresql",
				Cluster:       "main",
				ClusterPreset: "my-preset",
			},
			presetStatus: http.StatusOK,
			wantErr:      `does not match preset`,
		},
		{
			desc: "preset not found",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "psmdb",
				Cluster:       "main",
				ClusterPreset: "missing-preset",
			},
			presetStatus: http.StatusNotFound,
			wantErr:      "missing-preset",
		},
		{
			desc: "topology flag rejected with preset",
			opts: CreateOptions{
				Name:          "my-db",
				Namespace:     "everest",
				Provider:      "psmdb",
				Cluster:       "main",
				ClusterPreset: "my-preset",
				Topology:      "replicaset",
			},
			presetStatus: 0,
			wantErr:      "--topology cannot be combined with --preset or --clusterpreset",
		},
		{
			desc: "no provider and no preset",
			opts: CreateOptions{
				Name:      "my-db",
				Namespace: "everest",
				Cluster:   "main",
			},
			presetStatus: 0,
			wantErr:      "--provider is required",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			srv := newRunServerWithPresets(t, okProviderHandler,
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
				func(w http.ResponseWriter, _ *http.Request) {
					if tc.presetStatus != 0 && tc.presetStatus != http.StatusOK {
						w.WriteHeader(tc.presetStatus)
						return
					}
					okPresetHandler(w, nil)
				},
				func(_ http.ResponseWriter, _ *http.Request) {
					t.Error("instance preset endpoint must not be called for --clusterpreset")
				},
			)
			defer srv.Close()

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

			ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
			require.ErrorContains(t, ic.Run(context.Background(), tc.opts, cfgPath), tc.wantErr)
		})
	}
}

func TestRun_WithClusterInstancePreset(t *testing.T) {
	t.Parallel()

	var capturedURL string
	srv := newRunServerWithPresets(t, okProviderHandler,
		func(w http.ResponseWriter, _ *http.Request) { respondCreated(w) },
		func(w http.ResponseWriter, r *http.Request) {
			capturedURL = r.URL.String()
			okPresetHandler(w, r)
		},
		func(_ http.ResponseWriter, _ *http.Request) {
			t.Error("instance preset endpoint must not be called for --clusterpreset")
		},
	)
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	require.NoError(t, ic.Run(context.Background(), CreateOptions{
		Name:          "my-db",
		Namespace:     "prod",
		Provider:      "psmdb",
		Cluster:       "main",
		ClusterPreset: "my-preset",
	}, cfgPath))

	assert.Contains(t, capturedURL, "/v1/clusters/main/cluster-instance-presets/my-preset")
}

func TestRun_WithInstancePreset(t *testing.T) {
	t.Parallel()

	var (
		got        []byte
		presetPath string
	)
	srv := newRunServerWithPresets(
		t, okProviderHandler,
		func(w http.ResponseWriter, r *http.Request) {
			var err error
			got, err = io.ReadAll(r.Body)
			assert.NoError(t, err)
			respondCreated(w)
		},
		func(_ http.ResponseWriter, _ *http.Request) {
			t.Error("cluster preset endpoint must not be called for --preset")
		},
		func(w http.ResponseWriter, r *http.Request) {
			presetPath = r.URL.Path
			okPresetHandler(w, r)
		},
	)
	t.Cleanup(srv.Close)

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

	ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
	opts := CreateOptions{
		Name:      "my-db",
		Namespace: "prod",
		Cluster:   "main",
		Preset:    "my-preset",
	}
	require.NoError(t, ic.Run(context.Background(), opts, cfgPath))

	assert.Equal(t, "/v1/clusters/main/namespaces/prod/instance-presets/my-preset", presetPath)
	want := `{
   "metadata": {
      "name": "my-db",
      "annotations": {"openeverest.io/instance-preset": "my-preset"}
   },
   "spec": {
      "providerRef": {"name": "psmdb"},
      "version": "8.0",
      "topology": {"type": "replicaset"},
      "components": {"engine": {"replicas": 3}}
   }
}`
	assert.JSONEq(t, want, string(got))
}

func TestRun_WithInstancePreset_Errors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		opts    CreateOptions
		wantErr string
	}{
		{
			name: "not found",
			opts: CreateOptions{
				Name:      "my-db",
				Namespace: "prod",
				Cluster:   "main",
				Preset:    "missing-preset",
			},
			wantErr: `preset "missing-preset" not found in namespace "prod"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := newRunServerWithPresets(
				t, okProviderHandler,
				func(w http.ResponseWriter, _ *http.Request) { respondCreated(w) },
				okPresetHandler,
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
			)
			t.Cleanup(srv.Close)

			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, newTestConfig(srv.URL).Save(cfgPath))

			ic := NewInstanceCreator(Config{}, zap.NewNop().Sugar())
			require.ErrorContains(t, ic.Run(context.Background(), tc.opts, cfgPath), tc.wantErr)
		})
	}
}
