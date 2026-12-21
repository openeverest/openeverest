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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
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

// assessApp returns the tool, run against a read-only fake cluster with
// objs, its reads intercepted by funcs.
func assessApp(t *testing.T, objs []client.Object, funcs interceptor.Funcs) *app {
	t.Helper()
	a := newApp()
	a.newClient = func(kube.Options) (client.Client, error) {
		return readOnly(t, v1test.NewClient(t, nil, objs...), funcs), nil
	}
	a.endpoint = testEndpoint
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

func paused(t *testing.T) []client.Object {
	t.Helper()
	objs := v1test.Installation(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "DatabaseCluster" && u.GetName() == "mig-psmdb" {
			require.NoError(t, unstructured.SetNestedField(u.Object, true, "spec", "paused"))
		}
	}
	return objs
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
	}{
		{
			name:       "nothing blocks",
			objects:    v1test.Installation,
			wantResult: report.Succeeded,
			wantStdout: "Result: nothing blocks the upgrade.\n",
		},
		{
			name:        "blocked",
			objects:     paused,
			wantResult:  report.Blocked,
			wantError:   "the upgrade is blocked (1 blocker, 0 warnings)",
			wantStatus:  ExitBlocked,
			wantBlocked: true,
			wantStdout:  "Result: the upgrade is blocked (1 blocker, 0 warnings).\n",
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
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")

			args := append([]string{"assess", "--workdir", workdir}, tc.args...)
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

			if len(tc.args) > 0 {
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

	stdout, _, err := run(t, a, "assess", "--workdir", workdir)
	require.ErrorIs(t, err, forbidden)
	require.NotErrorIs(t, err, report.ErrBlocked)
	assert.Equal(t, ExitFailed, ExitStatus(err))
	assert.Empty(t, stdout)

	r, err := report.Read(workdir, "assess", testCluster(), nil)
	require.NoError(t, err)
	assert.Equal(t, report.Failed, r.Result)
	assert.Contains(t, r.Error, forbidden.Error())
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
	assert.Contains(t, out, "It exits with status 0 when nothing blocks the upgrade, 2 when something\ndoes, and 1 when it can't assess the installation.")
	assert.NotContains(t, out, "Not implemented yet")
}
