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

package adopt

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/instance"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// patches counts the patches of c, and the dry runs among them; fail,
// when set, makes the patch fail with the error it returns.
type patches struct {
	all, dryRuns int
	fail         func(n int, dryRun bool) error
}

// client returns a fake client over objs that counts the patches.
//
//nolint:ireturn // the fake client is only a client.WithWatch.
func (p *patches) client(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	return interceptor.NewClient(v1test.NewClient(t, nil, objs...), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			po := &client.PatchOptions{}
			po.ApplyOptions(opts)
			dryRun := len(po.DryRun) > 0
			p.all++
			if dryRun {
				p.dryRuns++
			}
			if p.fail != nil {
				if err := p.fail(p.all, dryRun); err != nil {
					return err
				}
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
}

// admissionObjects returns the cluster and the Secret of the database
// orders, before adoption.
func admissionObjects() []client.Object {
	return []client.Object{newCR("orders"), secret("orders-encryption-v1", map[string]string{"encryption-key": "k1"})}
}

// changedError is the API server's answer to a patch whose test ops
// failed.
func changedError(name string) error {
	return apierrors.NewInvalid(schema.GroupKind{Group: psmdbGVK.Group, Kind: psmdbGVK.Kind}, name, nil)
}

func TestAdmissionRefusesAnInstanceTheToolDidntCreate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		annotations map[string]string
	}{
		{name: "no annotation"},
		{name: "another database's", annotations: map[string]string{"migration.openeverest.io/adopted-from-uid": "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			foreign := d.Instance.DeepCopy()
			foreign.SetAnnotations(tc.annotations)
			var p patches
			c := p.client(t, append(admissionObjects(), foreign)...)
			sc, _ := newContext(t, c)

			err := AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc)
			require.ErrorIs(t, err, report.ErrPrecondition, "exit 2")
			require.ErrorContains(t, err, "db-a/orders: an Instance db-a/orders exists that the tool didn't create")
			assert.Zero(t, p.all, "no handover is tried")

			prog, err := sc.Progress.Load(t.Context())
			require.NoError(t, err)
			assert.Equal(t, state.StateSwitched, prog.State, "nothing marks the migration adopting")
			assert.Nil(t, prog.Database(testNS, "orders"))
			assert.Empty(t, prog.PastPointOfNoReturn(), "rollback stays available")
			got, err := kube.Get(t.Context(), c, InstanceGVK(), testNS, "orders")
			require.NoError(t, err)
			assert.Equal(t, tc.annotations, got.GetAnnotations(), "the Instance is untouched")
		})
	}
}

func TestAdmissionResumesTheToolsInstance(t *testing.T) {
	t.Parallel()

	t.Run("not handed over yet", func(t *testing.T) {
		t.Parallel()
		d := newDatabase("orders")
		ours := d.Instance.DeepCopy()
		ours.SetUID("instance-uid")
		var p patches
		c := p.client(t, append(admissionObjects(), ours)...)
		sc, out := newContext(t, c)

		require.NoError(t, AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc))
		assert.Equal(t, 1, p.dryRuns, "the handover is dry-run")
		assert.Equal(t, p.all, p.dryRuns, "nothing is patched")
		assert.Contains(t, out.String(), "adoption resumes")
	})
	t.Run("handed over", func(t *testing.T) {
		t.Parallel()
		d := newDatabase("orders")
		ours := d.Instance.DeepCopy()
		ours.SetUID("instance-uid")
		objs := admissionObjects()
		objs[0].SetOwnerReferences([]metav1.OwnerReference{controllerRef(ours)})
		var p patches
		c := p.client(t, append(objs, ours)...)
		sc, _ := newContext(t, c)

		require.NoError(t, AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc))
		assert.Zero(t, p.all, "the Instance controls the cluster already")
	})
}

func TestAdmissionRefusesAHandoverListWithoutTheCluster(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	d.Plan.Handover = nil
	c := v1test.NewClient(t, nil, admissionObjects()...)
	sc, _ := newContext(t, c)

	err := AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc)
	require.ErrorIs(t, err, report.ErrPrecondition)
	require.ErrorContains(t, err, "the plan's handover list doesn't hold the PerconaServerMongoDB db-a/orders: run plan again")
}

func TestAdmissionRetriesAHandoverTheOperatorRaced(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	p := patches{fail: func(n int, _ bool) error {
		if n == 1 {
			return changedError("orders")
		}
		return nil
	}}
	c := p.client(t, admissionObjects()...)
	sc, _ := newContext(t, c)

	require.NoError(t, AdmissionStep([]*Database{d}, migration).Run(t.Context(), sc))
	assert.Equal(t, 2, p.dryRuns)
}

func TestHandoverRetriesWhenTheClusterChanged(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		fails int
		err   string
	}{
		{name: "changed once", fails: 1},
		{name: "changed on every attempt", fails: handoverAttempts, err: "hand PerconaServerMongoDB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newDatabase("orders")
			// The first patch gives the v1 fields to the provider; the
			// handover's follow.
			p := patches{fail: func(n int, _ bool) error {
				if n > 1 && n <= tc.fails+1 {
					return changedError("orders")
				}
				return nil
			}}
			c := p.client(t, adoptionClusterObjects(d)...)
			sc, _ := newContext(t, c)

			err := runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot, StepCreateInstance, StepHandover)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				assert.Equal(t, handoverAttempts+1, p.all)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 3, p.all)
			cr, err := kube.Get(t.Context(), c, psmdbGVK, testNS, "orders")
			require.NoError(t, err)
			assert.NotNil(t, metav1.GetControllerOf(cr))
		})
	}
}

// usersCopy has d copy its users Secret, everest-secrets-<db>, to
// <db>-credentials, as for MySQL and MongoDB, and no other Secret.
func usersCopy(d *Database) planfile.SecretCopy {
	cp := planfile.SecretCopy{SecretCopy: instance.SecretCopy{
		Namespace: testNS, Source: "everest-secrets-" + d.Plan.Name, Target: d.Plan.Name + "-credentials", Holds: "the users' credentials",
	}}
	d.Copies = []planfile.SecretCopy{cp}
	return cp
}

// TestAdmissionLeavesTheCopiesOfAnAdoptionThatStarted is the case of an
// adoption that stopped once the Instance existed, as on a timeout of the
// wait for the provider: the cluster may read its copies, and change
// them, since. Adopt resumes it, and adopts a database not adopted yet in
// the same run.
func TestAdmissionLeavesTheCopiesOfAnAdoptionThatStarted(t *testing.T) {
	t.Parallel()

	users := map[string]string{"MONGODB_DATABASE_ADMIN_USER": "databaseAdmin", "MONGODB_DATABASE_ADMIN_PASSWORD": "s3cret"}
	for _, tc := range []struct {
		name   string
		change func(source, copied *corev1.Secret)
	}{
		{name: "nothing changed", change: func(_, _ *corev1.Secret) {}},
		{name: "a password changed in the copy", change: func(_, copied *corev1.Secret) {
			copied.Data["MONGODB_DATABASE_ADMIN_PASSWORD"] = []byte("rotated")
		}},
		{name: "a user added to the copy", change: func(_, copied *corev1.Secret) {
			copied.Data["MONGODB_BACKUP_USER"] = []byte("backup")
			copied.Data["MONGODB_BACKUP_PASSWORD"] = []byte("b4ckup")
		}},
		{name: "a password changed in the source", change: func(source, _ *corev1.Secret) {
			source.Data["MONGODB_DATABASE_ADMIN_PASSWORD"] = []byte("rotated")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			orders, other := newDatabase("orders"), newDatabase("other")
			ordersCopy, otherCopy := usersCopy(orders), usersCopy(other)
			ours := orders.Instance.DeepCopy()
			markCreated(ours, migration)
			ours.SetUID("instance-uid")
			source, copied := secret(ordersCopy.Source, users), secret(ordersCopy.Target, users)
			copied.Labels = map[string]string{state.ManagedByLabel: state.ManagedBy}
			copied.Annotations = map[string]string{state.CreatedByAnnotation: migration, CopiedFromAnnotation: ordersCopy.Source}
			tc.change(source, copied)
			objs := []client.Object{
				newCR("orders"), ours, source, copied,
				newCR("other"), secret(otherCopy.Source, users),
			}
			c := v1test.NewClient(t, nil, objs...)
			sc, out := newContext(t, c)

			require.NoError(t, AdmissionStep([]*Database{orders, other}, migration).Run(t.Context(), sc))
			assert.Contains(t, out.String(), "db-a/orders: its Instance exists; adoption resumes")
			assert.Contains(t, out.String(), "db-a/orders: admitted")
			assert.Contains(t, out.String(), "db-a/other: admitted")

			got := &corev1.Secret{}
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(copied), got))
			assert.Equal(t, copied.Data, got.Data, "the copy the cluster may read is left as it is")
			err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: otherCopy.Target}, &corev1.Secret{})
			assert.True(t, apierrors.IsNotFound(err), "admission copies nothing")

			// copy-secrets, which runs again on every adopt, leaves them
			// too.
			res := &Result{}
			require.NoError(t, runSteps(t, sc, orders, res, StepCopySecrets))
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(copied), got))
			assert.Equal(t, copied.Data, got.Data)
			assert.Contains(t, out.String(), "its Instance exists: the copies were checked before it was created")
		})
	}
}

func TestCopySecretsRunsUntilTheInstanceExists(t *testing.T) {
	t.Parallel()

	d := newDatabase("orders")
	cp := usersCopy(d)
	step := Steps(d, testOptions(), &Result{})[0]
	require.Equal(t, StepCopySecrets, step.ID)
	assert.True(t, step.AlwaysRun, "a run after an earlier one checks the copies again")

	c := adoptionCluster(t, d)
	sc, _ := newContext(t, c)
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets, StepSnapshot))
	copied := &corev1.Secret{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: cp.Target}, copied))

	// Deleted before the Instance exists: the next run copies it again,
	// so that the provider never reads a Secret that is gone.
	require.NoError(t, c.Delete(t.Context(), copied))
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets))
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: cp.Target}, &corev1.Secret{}))

	// Changed before the Instance exists: refused, as nothing reads it yet.
	copied = &corev1.Secret{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: cp.Target}, copied))
	copied.Data["MONGODB_DATABASE_ADMIN_PASSWORD"] = []byte("rotated")
	require.NoError(t, c.Update(t.Context(), copied))
	err := runSteps(t, sc, d, &Result{}, StepCopySecrets)
	require.ErrorIs(t, err, errDifferentData)
	require.ErrorContains(t, err, "adopt copied everest-secrets-orders to it in an earlier run")

	// Once the Instance exists, the copy is the cluster's: left as it is.
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCreateInstance))
	require.NoError(t, runSteps(t, sc, d, &Result{}, StepCopySecrets))
	got := &corev1.Secret{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(copied), got))
	assert.Equal(t, []byte("rotated"), got.Data["MONGODB_DATABASE_ADMIN_PASSWORD"])
}
