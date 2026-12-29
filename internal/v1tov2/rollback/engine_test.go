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

package rollback

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

type crashed int

// TestResumeAfterFaults interrupts rollback with a failure, then with a
// crash, and has it resume each time where it stopped, until v1 is back.
func TestResumeAfterFaults(t *testing.T) {
	t.Parallel()

	ready := func(name string) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Namespace: sysNS, Name: name},
			Status: appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue},
			}},
		}
	}
	creds := secret("db", "s3", "s-1", nil)
	l := &state.Ledger{
		SystemNamespaceUID: "sys-uid",
		StrippedFinalizers: []state.FinalizerRecord{{Object: kube.ObjRef{APIVersion: "v1", Kind: "Secret", Namespace: "db", Name: "s3", UID: "s-1"}, Finalizers: []string{"everest.percona.com/in-use"}}},
	}
	f := newFixture(t, l, ready("everest-operator"), ready("everest-server"), creds)
	h := &fakeHelm{}
	run := func(faults string) (err error) {
		fs, err := steps.ParseFaults(faults)
		require.NoError(t, err)
		e := &steps.Engine{
			Context: f.sc, Faults: fs, Host: "host-a/1", Stderr: f.out,
			Exit: func(code int) { panic(crashed(code)) },
		}
		defer func() {
			if r := recover(); r != nil {
				code, ok := r.(crashed)
				require.True(t, ok, "%v", r)
				assert.Equal(t, crashed(steps.ExitCrash), code)
				err = nil
			}
		}()
		return e.Run(t.Context(), state.PhaseRollback, Steps(h.options(Options{ReadyTimeout: time.Minute})))
	}
	finalizers := func() []string {
		s := &corev1.Secret{}
		require.NoError(t, f.c.Get(t.Context(), client.ObjectKeyFromObject(creds), s))
		return s.Finalizers
	}

	err := run("fail-before:rollback/" + StepRestoreOwnership)
	var failure *steps.Failure
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, StepRestoreOwnership, failure.Step)
	assert.True(t, failure.RerunSafe)
	assert.Equal(t, "openeverest-v1-to-v2 rollback", failure.Next)
	assert.Empty(t, finalizers())

	require.NoError(t, run("crash-after:rollback/"+StepRestoreOwnership))
	assert.Equal(t, []string{"everest.percona.com/in-use"}, finalizers())
	p, err := f.sc.Progress.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.StepRunning, p.Phases[state.PhaseRollback].State)

	f.out.Reset()
	require.NoError(t, run(""))
	assert.Contains(t, f.out.String(), "Resuming rollback at step 4/11 (delete-v2-leftovers); steps 1-3 done")
	assert.Contains(t, f.out.String(), "Delete what v2 left behind: its operators' webhooks, its CRDs\n  done", "it runs on every run")
	assert.Contains(t, f.out.String(), "Restore the owner references and finalizers of v1: done earlier")
	p, err = f.sc.Progress.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, state.StepDone, p.Phases[state.PhaseRollback].State)
	assert.Equal(t, []string{"everest.percona.com/in-use"}, finalizers())
}
