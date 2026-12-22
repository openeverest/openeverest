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
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

//nolint:gochecknoglobals // a test flag
var update = flag.Bool("update", false, "update the golden files in testdata")

func at(hhmm string) *metav1.Time {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		panic(err)
	}
	return &metav1.Time{Time: testNow.Truncate(24 * time.Hour).Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute)}
}

func donePhase(start, end string) *state.PhaseProgress {
	return &state.PhaseProgress{State: state.StepDone, Attempts: 1, StartedAt: at(start), EndedAt: at(end)}
}

func dbs(states ...state.DBState) []state.DatabaseProgress {
	names := []string{"orders", "users", "carts"}
	out := make([]state.DatabaseProgress, len(states))
	for i, s := range states {
		out[i] = state.DatabaseProgress{Namespace: "db-a", Name: names[i], Engine: "pxc", State: s}
	}
	return out
}

func adoptScope(p *state.Progress, name string, steps ...state.StepProgress) {
	ph := p.Phase(state.AdoptScope("db-a", name))
	ph.State, ph.StartedAt, ph.Steps = state.StepRunning, at("14:10"), steps
}

// instance returns the Instance of db-a/name and its PerconaXtraDBCluster,
// controlled by it if controlled, Ready if ready.
func instance(name string, controlled, ready bool) []client.Object {
	uid := types.UID("uid-" + name)
	inst := &unstructured.Unstructured{}
	inst.SetGroupVersionKind(corev1alpha1.GroupVersion.WithKind("Instance"))
	inst.SetNamespace("db-a")
	inst.SetName(name)
	inst.SetUID(uid)
	status := "False"
	if ready {
		status = "True"
	}
	conditions := []any{map[string]any{
		"type": "Ready", "status": status, "reason": "Test", "message": "", "lastTransitionTime": "2026-12-14T14:00:00Z",
	}}
	_ = unstructured.SetNestedSlice(inst.Object, conditions, "status", "conditions")

	cr := &unstructured.Unstructured{}
	cr.SetGroupVersionKind(kube.ObjRef{APIVersion: "pxc.percona.com/v1", Kind: "PerconaXtraDBCluster"}.GroupVersionKind())
	cr.SetNamespace("db-a")
	cr.SetName(name)
	if controlled {
		cr.SetOwnerReferences([]metav1.OwnerReference{{
			APIVersion: corev1alpha1.GroupVersion.String(), Kind: "Instance", Name: name, UID: uid, Controller: new(true),
		}})
	}
	return []client.Object{inst, cr}
}

func TestStatus(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		progress func(p *state.Progress)
		objects  []client.Object
	}{
		{name: "none"},
		{
			name: "prepared",
			progress: func(p *state.Progress) {
				p.State = state.StatePrepared
				p.Phases = map[string]*state.PhaseProgress{state.PhasePrepare: donePhase("13:50", "13:58")}
				p.Databases = dbs(state.DBv1, state.DBv1)
			},
		},
		{
			name: "switch-failed",
			progress: func(p *state.Progress) {
				p.State = state.StateSwitching
				sw := &state.PhaseProgress{
					State: state.StepFailed, Attempts: 1, StartedAt: at("14:02"), EndedAt: at("14:04"),
					Steps: []state.StepProgress{
						{ID: "check-backups", State: state.StepDone},
						{ID: "remove-olm", State: state.StepFailed, Error: "boom"},
					},
					Failure: &report.Failure{
						Phase: "switch", Step: "remove-olm", What: "delete Subscription db-a/percona-xtradb-cluster-operator: boom",
						RerunSafe: true, Next: "everest-v1-to-v2 switch",
					},
				}
				p.Phases = map[string]*state.PhaseProgress{state.PhasePrepare: donePhase("13:50", "13:58"), state.PhaseSwitch: sw}
				p.Databases = dbs(state.DBv1, state.DBv1)
			},
		},
		{
			name: "switch-failed-unsafe",
			progress: func(p *state.Progress) {
				p.State = state.StateSwitching
				sw := &state.PhaseProgress{
					State: state.StepFailed, Attempts: 1, StartedAt: at("14:02"), EndedAt: at("14:04"),
					Steps: []state.StepProgress{{ID: "install-core", State: state.StepFailed, Error: "boom"}},
					Failure: &report.Failure{
						Phase: "switch", Step: "install-core", What: "install openeverest 2.0.0: boom",
						Next: "keep the cluster as it is, collect the work directory, and open an issue",
					},
				}
				p.Phases = map[string]*state.PhaseProgress{state.PhasePrepare: donePhase("13:50", "13:58"), state.PhaseSwitch: sw}
				p.Databases = dbs(state.DBv1)
			},
		},
		{
			name: "adopting",
			progress: func(p *state.Progress) {
				p.State = state.StateAdopting
				p.Phases = map[string]*state.PhaseProgress{
					state.PhasePrepare: donePhase("13:50", "13:58"),
					state.PhaseSwitch:  donePhase("14:03", "14:05"),
				}
				p.AddNote("switch deleted the object of pod everest/percona-xtradb-cluster-operator-7d9-x (pxc), which the kubelet on node-1 " +
					"didn't stop once deleted at 2026-12-14T14:04:00Z: its bound token is now rejected, so the operator can't act even if its process lingers")
				p.Databases = dbs(state.DBAdopted, state.DBAdopting, state.DBv1)
				p.Databases[0].HandoverAt, p.Databases[0].FirstV2BackupAt = at("14:07"), at("14:09")
				p.Databases[1].Step = "wait-ready"
				p.Databases[1].HandoverAt = at("14:10")
				adoptScope(p, "orders", state.StepProgress{ID: state.CreateInstanceStep, State: state.StepDone})
				adoptScope(p, "users", state.StepProgress{ID: state.CreateInstanceStep, State: state.StepDone})
			},
			objects: append(instance("orders", true, true), instance("users", true, false)...),
		},
		{
			name: "verification-failed",
			progress: func(p *state.Progress) {
				p.State = state.StateAdopting
				p.Phases = map[string]*state.PhaseProgress{
					state.PhasePrepare: donePhase("13:50", "13:58"),
					state.PhaseSwitch:  donePhase("14:03", "14:05"),
				}
				p.Databases = dbs(state.DBVerificationFailed)
				adoptScope(p, "orders", state.StepProgress{ID: state.CreateInstanceStep, State: state.StepDone})
				p.Phases[state.AdoptScope("db-a", "orders")].Failure = &report.Failure{
					Phase: "adopt", Step: "verify", What: "the PVC db-a/datadir-orders-pxc-0 was replaced",
					Databases: "db-a/orders", Next: "keep the cluster as it is, and open an issue",
				}
			},
			objects: instance("orders", false, true),
		},
		{
			name: "adopted",
			progress: func(p *state.Progress) {
				p.State = state.StateAdopted
				p.Phases = map[string]*state.PhaseProgress{
					state.PhasePrepare: donePhase("13:50", "13:58"),
					state.PhaseSwitch:  donePhase("14:03", "14:05"),
				}
				p.Databases = dbs(state.DBAdopted, state.DBDropped)
				adoptScope(p, "orders", state.StepProgress{ID: state.CreateInstanceStep, State: state.StepDone})
			},
			objects: instance("orders", true, true)[1:],
		},
		{
			name: "rolled-back",
			progress: func(p *state.Progress) {
				p.State = state.StateRolledBack
				p.Phases = map[string]*state.PhaseProgress{
					state.PhasePrepare:  donePhase("13:50", "13:58"),
					state.PhaseSwitch:   {State: state.StepFailed, StartedAt: at("14:02"), EndedAt: at("14:04")},
					state.PhaseRollback: donePhase("14:20", "14:31"),
				}
				p.Databases = dbs(state.DBv1)
			},
		},
		{
			name: "done",
			progress: func(p *state.Progress) {
				p.State = state.StateDone
				p.Phases = map[string]*state.PhaseProgress{
					state.PhaseSwitch:   donePhase("14:03", "14:05"),
					state.PhaseFinalize: donePhase("15:00", "15:02"),
				}
				p.Databases = dbs(state.DBAdopted)
				adoptScope(p, "orders", state.StepProgress{ID: state.CreateInstanceStep, State: state.StepDone})
			},
			objects: instance("orders", true, true),
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := append([]client.Object{v1test.NewKubeSystem(), liveLease()}, tc.objects...)
			c := v1test.NewClient(t, nil, objs...)
			if tc.progress != nil {
				_, err := state.NewStore(c, defaultNamespace).Update(t.Context(), func(p *state.Progress) error {
					p.MigrationID = "7c1d2e3f"
					p.Cluster = testCluster()
					tc.progress(p)
					return nil
				})
				require.NoError(t, err)
			}
			a := newApp()
			a.newClient = func(kube.Options) (client.Client, error) { return c, nil }
			a.now = func() time.Time { return testNow }

			out, err := execute(t, a, "status")
			require.NoError(t, err)
			golden(t, filepath.Join("testdata", "status", tc.name+".txt"), out)

			out, err = execute(t, a, "status", "--json")
			require.NoError(t, err)
			var s Status
			require.NoError(t, json.Unmarshal([]byte(out), &s), "--json prints JSON only")
			golden(t, filepath.Join("testdata", "status", tc.name+".json"), out)
		})
	}
}

func TestStatusLock(t *testing.T) {
	t.Parallel()

	lease := liveLease()
	expired := metav1.NewMicroTime(testNow.Add(-5 * time.Minute))
	lease.Spec.RenewTime = &expired
	c := v1test.NewClient(t, nil, v1test.NewKubeSystem(), lease)
	s, err := readStatus(t.Context(), c, defaultNamespace, testNow)
	require.NoError(t, err)
	var b bytes.Buffer
	s.write(&b)
	assert.Contains(t, b.String(), "Lock      free (host-b/4121/abcd held it until 17:55 UTC, and is gone)\n")
}

func TestStatusUnreadable(t *testing.T) {
	t.Parallel()

	c := v1test.NewClient(t, nil, v1test.NewKubeSystem())
	require.NoError(t, c.Create(t.Context(), progressConfigMap("not json")))
	a := newApp()
	a.newClient = func(kube.Options) (client.Client, error) { return c, nil }
	_, err := execute(t, a, "status")
	require.Error(t, err)
	assert.Equal(t, ExitFailed, ExitStatus(err))
}

// golden compares got with the golden file path, or updates it with
// -update.
func golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
	}
	want, err := os.ReadFile(path) //nolint:gosec // the test's own file.
	require.NoError(t, err)
	assert.Equal(t, string(want), got)
}

func progressConfigMap(data string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: defaultNamespace, Name: state.ProgressName},
		Data:       map[string]string{state.ProgressKey: data},
	}
}
