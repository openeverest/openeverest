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

package steps

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kubetest"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
)

func TestMain(m *testing.M) {
	kubetest.Main(m)
}

const namespaceEnv = "V1TOV2_TEST_NAMESPACE"

// createSteps returns steps that each create the ConfigMaps named after
// them, if missing: they converge.
func createSteps(namespace string, steps map[string][]string, order ...string) []Step {
	out := make([]Step, 0, len(order))
	for _, id := range order {
		out = append(out, Step{
			ID:    id,
			Title: "Create " + id,
			Run: func(ctx context.Context, sc *Context) error {
				for _, name := range steps[id] {
					cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
					if err := sc.Client.Create(ctx, cm); err != nil && !apierrors.IsAlreadyExists(err) {
						return err
					}
				}
				return nil
			},
		})
	}
	return out
}

// realEngine returns an engine over cfg, through a Transport, that exits
// for real.
func realEngine(t *testing.T, cfg *rest.Config, namespace string, faults Faults) *Engine {
	t.Helper()
	tr := NewTransport(faults, nil, os.Exit, os.Stderr)
	c := kubetest.Client(t, tr.Wrap(cfg))
	return &Engine{
		Context: &Context{
			Client:   c,
			Progress: state.NewStore(c, namespace),
			Out:      NewPrinter(os.Stdout, false, nil),
		},
		Faults:    faults,
		Transport: tr,
		Host:      "child/1",
	}
}

func exists(t *testing.T, c client.Client, namespace, name string) bool {
	t.Helper()
	err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &corev1.ConfigMap{})
	if apierrors.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return true
}

func crashSteps(namespace string) []Step {
	return createSteps(namespace, map[string][]string{"one": {"one"}, "two": {"two-a", "two-b", "two-c"}, "three": {"three"}}, "one", "two", "three")
}

func TestCrashAfter(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	if kubetest.IsSubprocess(t) {
		faults, err := FaultsFromEnv()
		require.NoError(t, err)
		ns := os.Getenv(namespaceEnv)
		e := realEngine(t, cfg, ns, faults)
		_ = e.Run(t.Context(), "switch", crashSteps(ns))
		t.Fatal("the fault didn't crash")
	}
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)

	code, out := kubetest.Subprocess(t, cfg, FaultEnv+"=crash-after:switch/two", namespaceEnv+"="+ns)
	require.Equal(t, ExitCrash, code, out)
	assert.Contains(t, out, "fault injection: crash after switch/two")

	p, err := state.NewStore(c, ns).Load(t.Context())
	require.NoError(t, err)
	ph := p.Phases["switch"]
	assert.Equal(t, state.StepRunning, ph.State)
	assert.Equal(t, state.StepDone, ph.Step("two").State)
	assert.Equal(t, state.StepPending, ph.Step("three").State)
	assert.True(t, exists(t, c, ns, "two-c"))
	assert.False(t, exists(t, c, ns, "three"))

	// Resuming runs only the step left.
	e := realEngine(t, cfg, ns, nil)
	require.NoError(t, e.Run(t.Context(), "switch", crashSteps(ns)))
	assert.True(t, exists(t, c, ns, "three"))
}

func TestCrashMid(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	if kubetest.IsSubprocess(t) {
		faults, err := FaultsFromEnv()
		require.NoError(t, err)
		ns := os.Getenv(namespaceEnv)
		e := realEngine(t, cfg, ns, faults)
		_ = e.Run(t.Context(), "switch", crashSteps(ns))
		t.Fatal("the fault didn't crash")
	}
	c := kubetest.Client(t, cfg)
	ns := kubetest.Namespace(t, c)

	code, out := kubetest.Subprocess(t, cfg, FaultEnv+"=crash-mid:switch/two:2", namespaceEnv+"="+ns)
	require.Equal(t, ExitCrash, code, out)
	assert.Contains(t, out, "fault injection: crash in switch/two after mutating request 2 (POST ")

	p, err := state.NewStore(c, ns).Load(t.Context())
	require.NoError(t, err)
	ph := p.Phases["switch"]
	assert.Equal(t, state.StepDone, ph.Step("one").State)
	assert.Equal(t, state.StepRunning, ph.Step("two").State, "the crash comes before the step is recorded done")
	assert.True(t, exists(t, c, ns, "two-a"))
	assert.True(t, exists(t, c, ns, "two-b"), "the second request got its response")
	assert.False(t, exists(t, c, ns, "two-c"))

	e := realEngine(t, cfg, ns, nil)
	require.NoError(t, e.Run(t.Context(), "switch", crashSteps(ns)))
	ph = func() *state.PhaseProgress {
		p, err := state.NewStore(c, ns).Load(t.Context())
		require.NoError(t, err)
		return p.Phases["switch"]
	}()
	assert.Equal(t, state.StepDone, ph.State)
	assert.Equal(t, 2, ph.Step("two").Attempts, "the interrupted step runs again")
	assert.Equal(t, 1, ph.Step("one").Attempts)
	assert.True(t, exists(t, c, ns, "two-c"))
}

func TestTransportCounts(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	tr := NewTransport(nil, nil, func(int) { t.Fatal("no fault, no exit") }, os.Stderr)
	c := kubetest.Client(t, tr.Wrap(cfg))
	ns := kubetest.Namespace(t, c)
	ctx := t.Context()

	// The engine creates the progress record before the first step.
	_, err := state.NewStore(c, ns).Update(ctx, func(*state.Progress) error { return nil })
	require.NoError(t, err)

	tr.SetStep("switch/x")
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "a"}}
	require.NoError(t, c.Create(ctx, cm, client.DryRunAll))
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(cm), &corev1.ConfigMap{})))
	assert.Equal(t, 0, tr.Mutations(), "dry runs and reads don't count")
	require.NoError(t, c.Create(ctx, cm))
	cm.Data = map[string]string{"k": "v"}
	require.NoError(t, c.Update(ctx, cm))
	require.Error(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "a"}}))
	assert.Equal(t, 2, tr.Mutations(), "failed requests don't count")

	// The tool's bookkeeping doesn't count.
	_, err = state.NewStore(c, ns).Update(ctx, func(*state.Progress) error { return nil })
	require.NoError(t, err)
	l, _, err := state.AcquireLease(ctx, c, ns, state.LeaseOptions{})
	require.NoError(t, err)
	require.NoError(t, l.Release(ctx))
	assert.Equal(t, 2, tr.Mutations())

	tr.SetStep("")
	require.NoError(t, c.Delete(ctx, cm))
	assert.Equal(t, 0, tr.Mutations())
}

func TestTransportFence(t *testing.T) {
	t.Parallel()
	cfg := kubetest.Config(t)
	tr := NewTransport(nil, nil, func(int) { t.Fatal("no fault, no exit") }, os.Stderr)
	c := kubetest.Client(t, tr.Wrap(cfg))
	ns := kubetest.Namespace(t, c)
	ctx := t.Context()
	l, _, err := state.AcquireLease(ctx, c, ns, state.LeaseOptions{})
	require.NoError(t, err)

	var lost error
	tr.SetFence(func() error { return lost })
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "a"}}
	require.NoError(t, c.Create(ctx, cm), "the fence is open while the lock is held")

	lost = fmt.Errorf("%w: taken over", state.ErrLockLost)
	cm.Data = map[string]string{"k": "v"}
	err = c.Update(ctx, cm)
	require.ErrorIs(t, err, state.ErrLockLost)
	require.ErrorContains(t, err, "refused PUT")
	_, err = state.NewStore(c, ns).Update(ctx, func(*state.Progress) error { return nil })
	require.ErrorIs(t, err, state.ErrLockLost, "nor the progress record")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cm), &corev1.ConfigMap{}), "reads pass")
	require.NoError(t, c.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "b"}}, client.DryRunAll), "dry runs pass")
	require.NoError(t, l.Release(ctx), "the Lease's own writes pass")
}
