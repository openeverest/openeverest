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

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// errWrite is the error of a write to the cluster, which assess must never
// make.
var errWrite = errors.New("assess must not write to the cluster")

// readOnly wraps c so that every write fails the test.
//
//nolint:ireturn // the interceptor is only a client.WithWatch.
func readOnly(t *testing.T, c client.WithWatch, funcs interceptor.Funcs) client.WithWatch {
	t.Helper()
	write := func(verb string, obj client.Object) error {
		t.Errorf("%s %s %s/%s: %v", verb, obj.GetObjectKind().GroupVersionKind().Kind, obj.GetNamespace(), obj.GetName(), errWrite)
		return errWrite
	}
	funcs.Create = func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
		return write("create", obj)
	}
	funcs.Update = func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
		return write("update", obj)
	}
	funcs.Patch = func(_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption) error {
		return write("patch", obj)
	}
	funcs.Apply = func(_ context.Context, _ client.WithWatch, _ runtime.ApplyConfiguration, _ ...client.ApplyOption) error {
		t.Errorf("apply: %v", errWrite)
		return errWrite
	}
	funcs.Delete = func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.DeleteOption) error {
		return write("delete", obj)
	}
	funcs.DeleteAllOf = func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.DeleteAllOfOption) error {
		return write("delete all of", obj)
	}
	funcs.SubResourceCreate = func(_ context.Context, _ client.Client, _ string, obj, _ client.Object, _ ...client.SubResourceCreateOption) error {
		return write("create subresource of", obj)
	}
	funcs.SubResourceUpdate = func(_ context.Context, _ client.Client, _ string, obj client.Object, _ ...client.SubResourceUpdateOption) error {
		return write("update subresource of", obj)
	}
	funcs.SubResourcePatch = func(_ context.Context, _ client.Client, _ string, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
		return write("patch subresource of", obj)
	}
	funcs.SubResourceApply = func(_ context.Context, _ client.Client, _ string, _ runtime.ApplyConfiguration, _ ...client.SubResourceApplyOption) error {
		t.Errorf("apply subresource: %v", errWrite)
		return errWrite
	}
	return interceptor.NewClient(c, funcs)
}

// The Plugin Hub index and provider charts the providers package tests
// with. Every test of assess passes them, so that none reads the network.
const (
	indexFixture  = "../providers/testdata/index.json"
	chartsFixture = "../providers/testdata/charts"
)

// fixtureSources are the flags that read the fixtures.
func fixtureSources() []string {
	return []string{"--index", indexFixture, "--charts", chartsFixture}
}

// assessApp returns the tool, run against a read-only fake cluster with
// objs, its reads intercepted by funcs. It chooses provider releases for
// OpenEverest 2.0.0-alpha.1, which the fixture index's newest releases are
// stamped for, as if the fixes adoption needs had shipped.
func assessApp(t *testing.T, objs []client.Object, funcs interceptor.Funcs) *app {
	t.Helper()
	a := newApp()
	a.newClient = func(kube.Options) (client.Client, error) {
		return readOnly(t, v1test.NewClient(t, nil, objs...), funcs), nil
	}
	a.endpoint = testEndpoint
	a.selection = providers.Options{
		Window: &contract.Window{Min: "2.0.0-alpha.1", Current: "2.0.0-alpha.1"},
		Floors: map[providers.Extension]providers.Floor{
			providers.PXC:        {Version: "0.5.0"},
			providers.PSMDB:      {Version: "0.6.1"},
			providers.PostgreSQL: {Version: "0.7.2"},
			providers.PMM:        {Version: "0.1.0"},
		},
	}
	return a
}

// run runs a with args, and returns its output and errors apart.
func run(t *testing.T, a *app, args ...string) (string, string, error) {
	t.Helper()
	root := a.rootCommand()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return stdout.String(), stderr.String(), err
}

// set sets the field at path of the DatabaseCluster name of objs.
func set(t *testing.T, objs []client.Object, name string, value any, path ...string) []client.Object {
	t.Helper()
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseCluster" && u.GetName() == name {
			require.NoError(t, unstructured.SetNestedField(u.Object, value, path...))
		}
	}
	return objs
}

// ready is the installation of the fixtures, changed so that the fixture
// provider releases can take it over.
func ready(t *testing.T) []client.Object {
	t.Helper()
	objs := set(t, v1test.Installation(t), "mig-pg", "17.11.1-1", "spec", "engine", "version")
	return set(t, objs, "mig-psmdb", "600m", "spec", "engine", "resources", "cpu")
}

func paused(t *testing.T) []client.Object {
	t.Helper()
	return set(t, ready(t), "mig-psmdb", true, "spec", "paused")
}

func TestAssess(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		objects     func(t *testing.T) []client.Object
		args        []string
		wantResult  report.Result
		wantError   string
		wantStatus  int
		wantBlocked bool
		wantStdout  string
		// wantProviders are the releases chosen, by engine.
		wantProviders map[inventory.Engine]string
	}{
		{
			name:       "nothing blocks",
			objects:    ready,
			wantResult: report.Succeeded,
			wantStdout: "Result: nothing blocks the upgrade.\n",
			wantProviders: map[inventory.Engine]string{
				inventory.EnginePXC: "0.5.1", inventory.EnginePSMDB: "0.6.1", inventory.EnginePostgreSQL: "0.7.3",
			},
		},
		{
			name:       "a pin below the floor",
			objects:    ready,
			args:       []string{"--provider", "psmdb=0.6.0", "--provider", "pxc=0.5.0"},
			wantResult: report.Succeeded,
			wantStdout: "Result: nothing blocks the upgrade (0 blockers, 1 warning).\n",
			wantProviders: map[inventory.Engine]string{
				inventory.EnginePXC: "0.5.0", inventory.EnginePSMDB: "0.6.0", inventory.EnginePostgreSQL: "0.7.3",
			},
		},
		{
			name:        "no provider release",
			objects:     v1test.Installation,
			wantResult:  report.Blocked,
			wantError:   "the upgrade is blocked (3 blockers, 0 warnings)",
			wantStatus:  ExitBlocked,
			wantBlocked: true,
			wantStdout:  "Result: the upgrade is blocked (3 blockers, 0 warnings).\n",
			wantProviders: map[inventory.Engine]string{
				inventory.EnginePXC: "0.5.1", inventory.EnginePSMDB: "0.6.1",
			},
		},
		{
			name:        "blocked",
			objects:     paused,
			wantResult:  report.Blocked,
			wantError:   "the upgrade is blocked (1 blocker, 0 warnings)",
			wantStatus:  ExitBlocked,
			wantBlocked: true,
			wantStdout:  "Result: the upgrade is blocked (1 blocker, 0 warnings).\n",
			wantProviders: map[inventory.Engine]string{
				inventory.EnginePXC: "0.5.1", inventory.EnginePSMDB: "0.6.1", inventory.EnginePostgreSQL: "0.7.3",
			},
		},
		{
			name:        "blocked, as JSON",
			objects:     paused,
			args:        []string{"--json"},
			wantResult:  report.Blocked,
			wantError:   "the upgrade is blocked (1 blocker, 0 warnings)",
			wantStatus:  ExitBlocked,
			wantBlocked: true,
			wantStdout:  "}\n",
			wantProviders: map[inventory.Engine]string{
				inventory.EnginePXC: "0.5.1", inventory.EnginePSMDB: "0.6.1", inventory.EnginePostgreSQL: "0.7.3",
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")

			args := append(append([]string{"assess", "--workdir", workdir}, fixtureSources()...), tc.args...)
			stdout, stderr, err := run(t, assessApp(t, tc.objects(t), interceptor.Funcs{}), args...)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantError)
				require.ErrorIs(t, err, report.ErrBlocked)
				assert.Equal(t, tc.wantStatus, ExitStatus(err))
			}
			assert.True(t, len(stdout) > 0 && stdout[len(stdout)-len(tc.wantStdout):] == tc.wantStdout, "stdout ends with %q:\n%s", tc.wantStdout, stdout)
			assert.Equal(t, "Wrote the assess report to "+filepath.Join(workdir, "assess.json")+"\n", stderr)

			var payload assess.Assessment
			r, err := report.Read(workdir, "assess", testCluster(), &payload)
			require.NoError(t, err)
			assert.Equal(t, tc.wantResult, r.Result)
			assert.Equal(t, tc.wantError, r.Error)
			assert.Equal(t, tc.wantBlocked, payload.Blocked)
			require.NotNil(t, payload.Inventory)
			assert.Len(t, payload.Databases, 3)

			for _, d := range payload.Databases {
				if v := tc.wantProviders[d.Engine]; v != "" {
					require.NotNil(t, d.Provider, d.Key())
					assert.Equal(t, v, d.Provider.Version, d.Key())
				} else {
					assert.Nil(t, d.Provider, d.Key())
				}
			}
			require.NotNil(t, payload.Providers)

			if slices.Contains(tc.args, "--json") {
				var printed assess.Assessment
				require.NoError(t, json.Unmarshal([]byte(stdout), &printed), "--json prints JSON only")
				assert.Equal(t, payload, printed, "--json prints the report's payload")
			}
		})
	}
}

func TestAssessFails(t *testing.T) {
	t.Parallel()

	workdir := filepath.Join(t.TempDir(), "workdir")
	forbidden := errors.New(`databaseclusters.everest.percona.com is forbidden`)
	a := assessApp(t, v1test.Installation(t), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if list.GetObjectKind().GroupVersionKind().Kind == inventory.DatabaseClusterGVK().Kind+"List" {
				return forbidden
			}
			return c.List(ctx, list, opts...)
		},
	})

	stdout, _, err := run(t, a, append([]string{"assess", "--workdir", workdir}, fixtureSources()...)...)
	require.ErrorIs(t, err, forbidden)
	require.NotErrorIs(t, err, report.ErrBlocked)
	assert.Equal(t, ExitFailed, ExitStatus(err))
	assert.Empty(t, stdout)

	r, err := report.Read(workdir, "assess", testCluster(), nil)
	require.NoError(t, err)
	assert.Equal(t, report.Failed, r.Result)
	assert.Contains(t, r.Error, forbidden.Error())
}

func TestAssessCannotChooseProviders(t *testing.T) {
	t.Parallel()

	unreachable := filepath.Join(t.TempDir(), "index.json")
	fixture, err := os.ReadFile(indexFixture)
	require.NoError(t, err)
	// The registry of every chart is a port nothing listens on.
	charts := bytes.ReplaceAll(fixture, []byte("oci://ghcr.io/"), []byte("oci://127.0.0.1:1/"))
	require.NoError(t, os.WriteFile(unreachable, charts, 0o600)) //nolint:gosec // a file of the test's temporary directory

	testCases := []struct {
		name      string
		args      []string
		wantError string
		wantHint  bool
	}{
		{
			name:      "no index",
			args:      []string{"--index", filepath.Join(t.TempDir(), "missing.json"), "--charts", chartsFixture},
			wantError: "read the index: open ",
			wantHint:  true,
		},
		{
			name:      "a chart missing from --charts",
			args:      []string{"--index", indexFixture, "--charts", t.TempDir()},
			wantError: "choose a release of percona-xtradb-cluster: no chart oci://ghcr.io/openeverest/charts/provider-percona-xtradb-cluster 0.5.1 in ",
			wantHint:  true,
		},
		{
			name:      "an unreachable registry",
			args:      []string{"--index", unreachable},
			wantError: "choose a release of percona-xtradb-cluster: pull oci://127.0.0.1:1/openeverest/charts/provider-percona-xtradb-cluster 0.5.1: ",
			wantHint:  true,
		},
		{
			name:      "a pin of an unknown engine",
			args:      []string{"--index", indexFixture, "--charts", chartsFixture, "--provider", "mysql=0.5.1"},
			wantError: `--provider "mysql=0.5.1": unknown engine "mysql"`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")

			stdout, _, err := run(t, assessApp(t, ready(t), interceptor.Funcs{}), append([]string{"assess", "--workdir", workdir}, tc.args...)...)
			require.ErrorContains(t, err, tc.wantError)
			assert.Equal(t, tc.wantHint, strings.Contains(err.Error(), "--index") && strings.Contains(err.Error(), "--charts"))
			assert.Equal(t, ExitFailed, ExitStatus(err))
			assert.Empty(t, stdout)

			r, err := report.Read(workdir, "assess", testCluster(), nil)
			require.NoError(t, err)
			assert.Equal(t, report.Failed, r.Result)
		})
	}
}

func TestExitStatus(t *testing.T) {
	t.Parallel()

	assert.Equal(t, ExitFailed, ExitStatus(errors.New("load kubeconfig")))
	assert.Equal(t, ExitBlocked, ExitStatus(fmt.Errorf("%w (1 blocker, 0 warnings)", report.ErrBlocked)))
}

func TestAssessHelp(t *testing.T) {
	t.Parallel()

	out, err := execute(t, newApp(), "assess", "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "--json")
	for _, phase := range []string{"assess", "plan"} {
		out, err := execute(t, newApp(), phase, "--help")
		require.NoError(t, err)
		for _, flag := range []string{"--provider stringArray", "--index string", "--charts string"} {
			assert.Contains(t, out, flag, phase)
		}
	}
	assert.Contains(t, out, "It exits with status 0 when nothing blocks the upgrade, 2 when something\ndoes, and 1 when it can't assess the installation.")
	assert.NotContains(t, out, "Not implemented yet")
}
