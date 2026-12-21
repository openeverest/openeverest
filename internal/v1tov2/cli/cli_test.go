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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/assess"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// execute runs a with args and returns its output.
func execute(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	root := a.rootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	return out.String(), err
}

func TestFlagDefaults(t *testing.T) {
	t.Parallel()

	root := NewRootCommand()
	want := map[string]string{
		"kubeconfig":     "",
		"context":        "",
		"namespace":      "everest-system",
		"release":        "",
		"workdir":        "",
		"ignore-blocker": "[]",
		"json":           "false",
	}
	for name, value := range want {
		f := root.PersistentFlags().Lookup(name)
		require.NotNil(t, f, name)
		assert.Equal(t, value, f.DefValue, name)
	}
}

func TestHelp(t *testing.T) {
	t.Parallel()

	out, err := execute(t, newApp(), "--help")
	require.NoError(t, err)
	assert.Contains(t, out, "upgrades an OpenEverest v1 installation to v2 in place")
	assert.Contains(t, out, "use the Migrations plugin")
	assert.Contains(t, out, "Phases, in order:")
	for _, p := range []string{"assess", "plan", "prepare", "switch", "adopt", "finalize", "run"} {
		assert.Regexp(t, `(?m)^  `+p+` +\S`, out, p)
	}
	assert.Contains(t, out, "./everest-v1-to-v2-<context>")
}

func TestPhasesNotImplemented(t *testing.T) {
	t.Parallel()

	implemented := []string{"assess"}
	testCases := []struct {
		phase string
		issue int
	}{
		{phase: "plan", issue: 3907},
		{phase: "prepare", issue: 3917},
		{phase: "switch", issue: 3918},
		{phase: "adopt", issue: 3920},
		{phase: "finalize", issue: 3921},
		{phase: "run", issue: 3921},
		{phase: "rollback", issue: 3919},
	}
	require.Len(t, phases(), len(implemented)+len(testCases), "every phase is tested")
	for _, p := range phases() {
		assert.Equal(t, slices.Contains(implemented, p.name), p.run != nil, p.name)
	}
	for _, tc := range testCases {
		t.Run(tc.phase, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")
			a := newApp()
			a.newClient = func(kube.Options) (client.Client, error) {
				return nil, errors.New("a stub must not connect to the cluster")
			}
			a.restConfig = func(kube.Options) (*rest.Config, error) {
				return nil, errors.New("a stub must not connect to the cluster")
			}

			_, err := execute(t, a, tc.phase, "--workdir", workdir)
			var notImplemented *notImplementedError
			require.ErrorAs(t, err, &notImplemented)
			assert.Equal(t, tc.issue, notImplemented.issue)
			require.EqualError(t, err, fmt.Sprintf(
				"%s is not implemented yet: see https://github.com/openeverest/openeverest/issues/%d", tc.phase, tc.issue))
			assert.NoDirExists(t, workdir)

			out, err := execute(t, newApp(), tc.phase, "--help")
			require.NoError(t, err)
			assert.Contains(t, out, fmt.Sprintf("Not implemented yet: see https://github.com/openeverest/openeverest/issues/%d.", tc.issue))
		})
	}
}

// testEndpoint stands for the kubeconfig in tests that have none.
func testEndpoint(kube.Options) (kube.Endpoint, error) {
	return kube.Endpoint{Context: "k3d-everest", Server: "https://0.0.0.0:6443"}, nil
}

// testCluster is what the reports of the tests that use testEndpoint and
// the fixtures' cluster record, with the default --namespace, and no v1
// release.
func testCluster() report.Cluster {
	return report.Cluster{
		Context:   "k3d-everest",
		Server:    "https://0.0.0.0:6443",
		UID:       v1test.ClusterUID,
		Namespace: defaultNamespace,
		Release:   "",
	}
}

// fakePayload is the payload of the phase testApp runs.
type fakePayload struct {
	Namespace      string        `json:"namespace"`
	IgnoreBlockers []assess.Code `json:"ignoreBlockers"`
}

// testApp returns the tool with a single phase, assess, which reports the
// options it got, fails with runErr, and runs against a fake cluster.
func testApp(runErr error) *app {
	a := newApp()
	a.phases = []phase{{
		name: "assess",
		run: func(_ context.Context, env *Env) (any, error) {
			if env.Client == nil {
				return nil, errors.New("no client")
			}
			fmt.Fprintln(env.Out, "assessing")
			return fakePayload{Namespace: env.Options.Namespace, IgnoreBlockers: env.IgnoreBlockers}, runErr
		},
	}}
	a.newClient = func(kube.Options) (client.Client, error) {
		return fake.NewClientBuilder().WithObjects(v1test.NewKubeSystem()).Build(), nil
	}
	a.endpoint = testEndpoint
	start := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	a.now = func() time.Time {
		start = start.Add(time.Second)
		return start
	}
	return a
}

func TestRunPhase(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		runErr     error
		wantResult report.Result
	}{
		{name: "succeeded", wantResult: report.Succeeded},
		{name: "failed", runErr: errors.New("blocked"), wantResult: report.Failed},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workdir := filepath.Join(t.TempDir(), "workdir")

			code := string(assess.PMM2Monitoring)
			out, err := execute(t, testApp(tc.runErr), "assess", "--workdir", workdir, "--namespace", "everest-v1", "--ignore-blocker", code)
			if tc.runErr != nil {
				require.ErrorIs(t, err, tc.runErr)
			} else {
				require.NoError(t, err)
			}
			assert.Contains(t, out, "assessing")
			assert.Contains(t, out, "Wrote the assess report to "+filepath.Join(workdir, "assess.json"))

			var payload fakePayload
			cluster := testCluster()
			cluster.Namespace = "everest-v1"
			r, err := report.Read(workdir, "assess", cluster, &payload)
			require.NoError(t, err)
			assert.Equal(t, "assess", r.Phase)
			assert.Equal(t, cluster, r.Cluster)
			assert.Equal(t, Name, r.Tool.ProjectName)
			assert.Equal(t, tc.wantResult, r.Result)
			assert.Equal(t, time.Second, r.EndTime.Sub(r.StartTime))
			assert.Equal(t, fakePayload{Namespace: "everest-v1", IgnoreBlockers: []assess.Code{assess.PMM2Monitoring}}, payload)
		})
	}
}

func TestRunPhaseWithoutCluster(t *testing.T) {
	t.Parallel()

	workdir := filepath.Join(t.TempDir(), "workdir")
	a := testApp(nil)
	a.newClient = func(kube.Options) (client.Client, error) {
		return nil, errors.New("no cluster")
	}
	_, err := execute(t, a, "assess", "--workdir", workdir)
	require.EqualError(t, err, "no cluster")
	assert.NoDirExists(t, workdir)
}

func TestRunPhaseNotAKubernetesCluster(t *testing.T) {
	t.Parallel()

	workdir := filepath.Join(t.TempDir(), "workdir")
	a := testApp(nil)
	a.newClient = func(kube.Options) (client.Client, error) {
		return fake.NewClientBuilder().Build(), nil
	}
	_, err := execute(t, a, "assess", "--workdir", workdir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read namespace kube-system, to tell which cluster this is")
	assert.NoDirExists(t, workdir)

	a = testApp(nil)
	a.endpoint = func(kube.Options) (kube.Endpoint, error) {
		return kube.Endpoint{}, errors.New("load kubeconfig")
	}
	_, err = execute(t, a, "assess", "--workdir", workdir)
	require.EqualError(t, err, "load kubeconfig")
	assert.NoDirExists(t, workdir)
}

func TestRunPhaseReportNotWritten(t *testing.T) {
	t.Parallel()

	notADir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(notADir, nil, 0o600))
	runErr := errors.New("blocked")
	_, err := execute(t, testApp(runErr), "assess", "--workdir", notADir)
	require.ErrorIs(t, err, runErr)
	assert.Contains(t, err.Error(), "create the work directory")
}

func writeKubeconfig(t *testing.T, currentContext string) string {
	t.Helper()
	cfg := clientcmdapi.NewConfig()
	for _, name := range []string{"k3d-everest", "arn:aws:eks:eu-west-1:123456789012:cluster/prod"} {
		cfg.Clusters[name] = &clientcmdapi.Cluster{Server: "https://example.com"}
		cfg.AuthInfos[name] = &clientcmdapi.AuthInfo{Token: "token"}
		cfg.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	}
	cfg.CurrentContext = currentContext
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))
	return path
}

func TestWorkdir(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		args []string
		// currentContext is the kubeconfig's current context.
		currentContext string
		want           string
	}{
		{
			name:           "the current context",
			currentContext: "k3d-everest",
			want:           "everest-v1-to-v2-k3d-everest",
		},
		{
			name:           "--context",
			args:           []string{"--context", "arn:aws:eks:eu-west-1:123456789012:cluster/prod"},
			currentContext: "k3d-everest",
			want:           "everest-v1-to-v2-arn_aws_eks_eu-west-1_123456789012_cluster_prod",
		},
		{
			name: "no current context",
			want: "everest-v1-to-v2-in-cluster",
		},
		{
			name:           "--workdir",
			args:           []string{"--workdir", "upgrade"},
			currentContext: "k3d-everest",
			want:           "upgrade",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := newApp()
			a.newClient = func(kube.Options) (client.Client, error) {
				return fake.NewClientBuilder().WithObjects(v1test.NewKubeSystem()).Build(), nil
			}
			if tc.currentContext == "" {
				// Without a current context, the kubeconfig selects no
				// cluster, as when the tool runs in a Pod.
				a.endpoint = func(o kube.Options) (kube.Endpoint, error) {
					kubeContext, err := kube.CurrentContext(o)
					return kube.Endpoint{Context: kubeContext, Server: "https://10.43.0.1:443"}, err
				}
			}
			root := a.rootCommand()
			args := append([]string{"--kubeconfig", writeKubeconfig(t, tc.currentContext)}, tc.args...)
			require.NoError(t, root.ParseFlags(args))

			env, err := a.env(root, phase{name: "assess"}, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, env.Options.Workdir)
			assert.Equal(t, v1test.ClusterUID, env.Cluster.UID)
			if tc.currentContext != "" {
				assert.Equal(t, "https://example.com", env.Cluster.Server)
			}
			if !slices.Contains(tc.args, "--workdir") {
				assert.Empty(t, a.opts.Workdir, "resolving the default leaves the flag unset")
			}
		})
	}
}

func TestWorkdirFor(t *testing.T) {
	t.Parallel()

	testCases := map[string]string{
		"kind-kind":           "everest-v1-to-v2-kind-kind",
		"gke_proj_zone_name":  "everest-v1-to-v2-gke_proj_zone_name",
		"admin@cluster.local": "everest-v1-to-v2-admin_cluster.local",
		"../..":               "everest-v1-to-v2-.._..",
		"ünïcode":             "everest-v1-to-v2-_n_code",
	}
	for kubeContext, want := range testCases {
		assert.Equal(t, want, workdirFor(kubeContext), kubeContext)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()

	out, err := execute(t, newApp(), "version")
	require.NoError(t, err)
	assert.Contains(t, out, "ProjectName: "+Name)
	assert.Contains(t, out, "Version: ")
}
