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

package rbac

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// presetReviewPolicy is the policy the preset tests ask about: alice may
// create instances in prod/presets only from a preset, and may read some
// of the presets there, every preset of prod/team and every cluster preset
// of prod. She may create any instance in prod/dev, and read its standard
// and monitored presets. In prod/full she may create instances, backups
// and restores, and read every preset.
//
//nolint:gochecknoglobals // a constant policy
var presetReviewPolicy = newPolicy(
	"p, role:preset, instances, create-from-preset, prod/presets/*",
	"p, role:preset, instance-presets, read, prod/presets/small",
	"p, role:preset, instance-presets, read, prod/presets/monitored",
	"p, role:preset, instance-presets, read, prod/presets/seeded",
	"p, role:preset, instance-presets, read, prod/presets/gone",
	"p, role:preset, cluster-instance-presets, read, prod/*",
	"p, role:preset, monitoring-destinations, read, prod/presets/pmm",
	"p, role:preset, backup-storages, read, prod/presets/s3",
	"p, role:preset, backups, read, prod/presets/db1",
	"p, role:preset, instances, read-connection, prod/presets/db1",
	"p, role:preset, instances, create-from-preset, prod/team/*",
	"p, role:preset, instance-presets, read, prod/team/*",
	"p, role:preset, instances, create-from-preset, elsewhere/presets/*",
	"p, role:preset, instance-presets, read, elsewhere/presets/*",
	"p, role:dev, instances, create, prod/dev/*",
	"p, role:dev, instance-presets, read, prod/dev/standard",
	"p, role:dev, instance-presets, read, prod/dev/monitored",
	"p, role:dev, instances, create, prod/full/*",
	"p, role:dev, backups, create, prod/full/*",
	"p, role:dev, restores, create, prod/full/*",
	"p, role:dev, instance-presets, read, prod/full/*",
	"g, alice, role:preset",
	"g, alice, role:dev",
)

// fakePresets lists fixed presets of the prod cluster, and counts its
// lists. Any other cluster does not exist.
type fakePresets struct {
	instancePresets []corev1alpha1.InstancePreset
	clusterPresets  []corev1alpha1.ClusterInstancePreset
	// err fails every list.
	err error
	// anyCluster serves the presets on every cluster, rather than on prod
	// only.
	anyCluster bool

	instanceLists, clusterLists atomic.Int32

	mu sync.Mutex
	// listed are the cluster/namespace of every list of instance presets,
	// with an empty namespace for a list of every namespace.
	listed []string
}

func (f *fakePresets) ListInstancePresets(_ context.Context, cluster, namespace, provider string) (*corev1alpha1.InstancePresetList, error) {
	f.instanceLists.Add(1)
	f.mu.Lock()
	f.listed = append(f.listed, cluster+"/"+namespace)
	f.mu.Unlock()
	switch {
	case f.err != nil:
		return nil, f.err
	case cluster != "prod" && !f.anyCluster:
		return nil, handlers.NewClusterNotFound(cluster)
	case provider != "":
		return nil, fmt.Errorf("a review lists every preset, not those of provider %s", provider)
	}
	list := &corev1alpha1.InstancePresetList{}
	for _, p := range f.instancePresets {
		if namespace == "" || p.GetNamespace() == namespace {
			list.Items = append(list.Items, p)
		}
	}
	return list, nil
}

func (f *fakePresets) ListClusterInstancePresets(_ context.Context, cluster, provider string) (*corev1alpha1.ClusterInstancePresetList, error) {
	f.clusterLists.Add(1)
	switch {
	case f.err != nil:
		return nil, f.err
	case cluster != "prod" && !f.anyCluster:
		return nil, handlers.NewClusterNotFound(cluster)
	case provider != "":
		return nil, fmt.Errorf("a review lists every preset, not those of provider %s", provider)
	}
	return &corev1alpha1.ClusterInstancePresetList{Items: f.clusterPresets}, nil
}

// newFakePresets returns the presets of the preset tests:
//
//   - in prod/presets, small pins nothing to check, monitored sends to a
//     destination alice may read and one she may not, seeded seeds from a
//     secret she may not read, and large is one she may not read at all;
//   - in prod/team, gone pins nothing to check, and has the name of a
//     preset prod/presets does not have;
//   - in prod/dev, standard pins nothing to check, and monitored sends to
//     destinations alice may not read;
//   - in prod/full, standard pins nothing to check, and seeded seeds from a
//     secret alice may not read;
//   - in prod, the cluster preset standard pins nothing to check, pitr
//     recovers an instance's stream alice may not read, and restored
//     seeds from a backup.
func newFakePresets() *fakePresets {
	mysql := corev1alpha1.InstanceSpec{ProviderRef: apicommon.ObjectRef{Name: "mysql"}, Version: "8.0"}
	monitored := *mysql.DeepCopy()
	monitored.Monitoring = &corev1alpha1.InstanceMonitoringSpec{Destinations: []corev1alpha1.InstanceMonitoringDestination{
		{Name: "pmm", DestinationRef: apicommon.MonitoringDestinationRef{Name: "pmm"}},
		{Name: "grafana", DestinationRef: apicommon.MonitoringDestinationRef{Name: "grafana"}},
	}}
	seeded := *mysql.DeepCopy()
	seeded.UserSecretRef = &apicommon.SecretRef{Name: "admin"}
	pitr := *mysql.DeepCopy()
	pitr.DataSource = &backupv1alpha1.DataSource{
		Type: backupv1alpha1.DataSourceTypePointInTime,
		PointInTime: &backupv1alpha1.DataSourcePointInTime{
			Source:         backupv1alpha1.StreamSource{InstanceRef: &apicommon.ObjectRef{Name: "db2"}, StorageRef: apicommon.ObjectRef{Name: "s3"}},
			RecoveryTarget: backupv1alpha1.RecoveryTargetLatest,
		},
	}
	restored := *mysql.DeepCopy()
	restored.DataSource = &backupv1alpha1.DataSource{
		Type:   backupv1alpha1.DataSourceTypeBackup,
		Backup: &backupv1alpha1.DataSourceBackup{BackupRef: apicommon.ObjectRef{Name: "nightly"}},
	}

	instancePreset := func(namespace, name string, spec corev1alpha1.InstanceSpec) corev1alpha1.InstancePreset {
		return corev1alpha1.InstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
			Spec:       corev1alpha1.InstancePresetSpec{InstanceSpec: spec},
		}
	}
	clusterPreset := func(name string, spec corev1alpha1.InstanceSpec) corev1alpha1.ClusterInstancePreset {
		return corev1alpha1.ClusterInstancePreset{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       corev1alpha1.ClusterInstancePresetSpec{InstanceSpec: spec},
		}
	}
	return &fakePresets{
		instancePresets: []corev1alpha1.InstancePreset{
			instancePreset("presets", "small", mysql),
			instancePreset("presets", "monitored", monitored),
			instancePreset("presets", "seeded", seeded),
			instancePreset("presets", "large", mysql),
			instancePreset("team", "gone", mysql),
			instancePreset("dev", "standard", mysql),
			instancePreset("dev", "monitored", monitored),
			instancePreset("full", "standard", mysql),
			instancePreset("full", "seeded", seeded),
		},
		clusterPresets: []corev1alpha1.ClusterInstancePreset{
			clusterPreset("standard", mysql),
			clusterPreset("pitr", pitr),
			clusterPreset("restored", restored),
		},
	}
}

// notFound is the cause of an object at field that does not exist or the
// caller may not see.
func notFound(field string) handlers.Cause {
	return handlers.Cause{Reason: handlers.ReasonNotFoundOrDenied, Message: "not found, or not permitted", Field: field}
}

// TestReview_PresetCopy checks the answers to items that ask to create an
// exact copy of a preset.
func TestReview_PresetCopy(t *testing.T) {
	t.Parallel()

	const (
		presetField        = "metadata.annotations[openeverest.io/instance-preset]"
		clusterPresetField = "metadata.annotations[openeverest.io/cluster-instance-preset]"
	)
	// editNeedsCreate is the condition of an exact copy of x: an edit, to
	// any part of it, needs instances:create.
	editNeedsCreate := func(object string) wantAnswer {
		return conditional(missing("", "instances", "create", object))
	}
	tests := []struct {
		name   string
		params map[string]string
		want   wantAnswer
		// wantLists are the instance and cluster preset lists made.
		wantLists [2]int32
	}{
		{
			name:      "an exact copy is allowed, and an edit needs create",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "small"),
			want:      editNeedsCreate("prod/presets/x"),
			wantLists: [2]int32{1, 0},
		},
		{
			name:   "a preset the caller may not read is denied without a read",
			params: params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "large"),
			want:   denied(refDenied(presetField, "instance-presets", "read", "prod/presets/large")),
		},
		{
			name:      "a preset that does not exist is denied",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "gone"),
			want:      denied(notFound(presetField)),
			wantLists: [2]int32{1, 0},
		},
		{
			name:      "a preset on a cluster that does not exist is denied",
			params:    params("cluster", "elsewhere", "namespace", "presets", "name", "x", "instancePreset", "small"),
			want:      denied(notFound(presetField)),
			wantLists: [2]int32{1, 0},
		},
		{
			name:   "a copy without create-from-preset is denied without a read",
			params: params("cluster", "prod", "namespace", "staging", "name", "x", "instancePreset", "small"),
			want:   denied(missing("", "instances", "create-from-preset", "prod/staging/x")),
		},
		{
			name:   "a copy the create checks deny falls back to the preset",
			params: params("cluster", "prod", "namespace", "dev", "name", "x", "instancePreset", "standard", "sourceInstance", "db1"),
			want: conditional(
				refDenied(dataSourceField, "backups", "read", "prod/dev/db1"),
				refDenied(dataSourceField, "instances", "read-connection", "prod/dev/db1"),
				missing(dataSourceField, "restores", "create", "prod/dev/x"),
				missing("spec.backup.storages", "backups", "create", "prod/dev/x"),
				missing("spec.backup.volumeSnapshot", "backups", "create", "prod/dev/x"),
			),
			wantLists: [2]int32{1, 0},
		},
		{
			// As the handler tells, the copy is denied by the create checks.
			name:   "a copy the create checks and the preset deny is denied as the create checks deny it",
			params: params("cluster", "prod", "namespace", "dev", "name", "x", "instancePreset", "monitored"),
			want: denied(
				refDenied("spec.monitoring.destinations[0].destinationRef.name", "monitoring-destinations", "read", "prod/dev/pmm"),
				refDenied("spec.monitoring.destinations[1].destinationRef.name", "monitoring-destinations", "read", "prod/dev/grafana"),
				refDenied("spec.providerRef.name", "providers", "read", "prod/mysql"),
			),
			wantLists: [2]int32{1, 0},
		},
		{
			name:   "a copy the create checks deny is denied for an unreadable preset, which it names",
			params: params("cluster", "prod", "namespace", "dev", "name", "x", "instancePreset", "small", "sourceInstance", "db1"),
			want: denied(
				refDenied(dataSourceField, "backups", "read", "prod/dev/db1"),
				refDenied(dataSourceField, "instances", "read-connection", "prod/dev/db1"),
				missing(dataSourceField, "restores", "create", "prod/dev/x"),
				refDenied(presetField, "instance-presets", "read", "prod/dev/small"),
			),
		},
		{
			name:   "a caller with create may not copy a preset it can't read",
			params: params("cluster", "prod", "namespace", "dev", "name", "x", "instancePreset", "small"),
			want:   denied(refDenied(presetField, "instance-presets", "read", "prod/dev/small")),
		},
		{
			name:      "a caller with create reads the preset it copies",
			params:    params("cluster", "prod", "namespace", "full", "name", "x", "instancePreset", "standard"),
			want:      allowed(),
			wantLists: [2]int32{1, 0},
		},
		{
			// openeverest#3890: the create checks allow the instance
			// outright, but not the copy, which seeds from a secret the
			// caller may not read; nor does the preset path. The copy is
			// denied as the create checks deny it, provider included.
			name:   "a caller with create is denied a copy its create checks deny",
			params: params("cluster", "prod", "namespace", "full", "name", "x", "instancePreset", "seeded"),
			want: denied(
				refDenied("spec.providerRef.name", "providers", "read", "prod/mysql"),
				refDenied("spec.userSecretRef.name", "secrets", "read", "prod/full/admin"),
			),
			wantLists: [2]int32{1, 0},
		},

		// What a copy pins.
		{
			name:      "a pinned monitoring destination the caller may not read",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "monitored"),
			want:      denied(refDenied("spec.monitoring.destinations[1].destinationRef.name", "monitoring-destinations", "read", "prod/presets/grafana")),
			wantLists: [2]int32{1, 0},
		},
		{
			name:      "a pinned user secret the caller may not read",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "seeded"),
			want:      denied(refDenied("spec.userSecretRef.name", "secrets", "read", "prod/presets/admin")),
			wantLists: [2]int32{1, 0},
		},
		{
			name:      "an instance preset is copied rather than a cluster preset",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "small", "clusterInstancePreset", "pitr"),
			want:      editNeedsCreate("prod/presets/x"),
			wantLists: [2]int32{1, 0},
		},

		// Cluster presets.
		{
			name:      "an exact copy of a cluster preset",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "standard"),
			want:      editNeedsCreate("prod/presets/x"),
			wantLists: [2]int32{0, 1},
		},
		{
			name:      "a cluster preset that does not exist",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "gone"),
			want:      denied(notFound(clusterPresetField)),
			wantLists: [2]int32{0, 1},
		},
		{
			name:   "a cluster preset recovering a stream the caller may not read",
			params: params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "pitr"),
			want: denied(
				refDenied(dataSourceField+".pointInTime.source.instanceRef.name", "instances", "read-connection", "prod/presets/db2"),
				refDenied(dataSourceField+".pointInTime.source.instanceRef.name", "backups", "read", "prod/presets/db2"),
			),
			wantLists: [2]int32{0, 1},
		},
		{
			name:      "a cluster preset seeding from a backup is not answered without the backup's source",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "restored"),
			want:      itemError(reviewNotImplemented, "params.sourceInstance"),
			wantLists: [2]int32{0, 1},
		},
		{
			name:      "a cluster preset seeding from a backup of a readable source",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "restored", "sourceInstance", "db1"),
			want:      editNeedsCreate("prod/presets/x"),
			wantLists: [2]int32{0, 1},
		},
		{
			name:      "a cluster preset seeding from a backup the caller may not read",
			params:    params("cluster", "prod", "namespace", "presets", "name", "x", "clusterInstancePreset", "restored", "sourceInstance", "db2"),
			want:      denied(notFound(dataSourceField + ".backup.backupRef.name")),
			wantLists: [2]int32{0, 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			presets := newFakePresets()
			r := newReviewer(t, presetReviewPolicy, rbac.User{Subject: "alice"})
			r.presets = presets
			got := r.review(t.Context(), api.SelfAccessReviewItem{Id: "item", Operation: "createInstance", Params: &tt.params})
			assert.Equal(t, tt.want, gotAnswer(t, got.answer))
			assert.Equal(t, tt.wantLists, [2]int32{presets.instanceLists.Load(), presets.clusterLists.Load()}, "instance and cluster preset lists")
		})
	}
}

// TestReview_PresetsReadOnce checks that a request reads its presets with
// one list per preset kind and cluster, whatever the number of items, and
// reads none it does not need.
func TestReview_PresetsReadOnce(t *testing.T) {
	t.Parallel()

	copyOf := func(id, name, presetParam, preset string) api.SelfAccessReviewItem {
		return api.SelfAccessReviewItem{
			Id:        id,
			Operation: "createInstance",
			Params:    paramsRef("cluster", "prod", "namespace", "presets", "name", name, presetParam, preset),
		}
	}
	t.Run("many copies", func(t *testing.T) {
		t.Parallel()

		items := make([]api.SelfAccessReviewItem, 0, 120)
		for i := range 100 {
			preset := []string{"small", "monitored", "gone", "large"}[i%4]
			items = append(items, copyOf(fmt.Sprintf("i%d", i), fmt.Sprintf("db%d", i), "instancePreset", preset))
		}
		for i := range 20 {
			items = append(items, copyOf(fmt.Sprintf("c%d", i), fmt.Sprintf("db%d", i), "clusterInstancePreset", "standard"))
		}
		presets := newFakePresets()
		r := newReviewer(t, presetReviewPolicy, rbac.User{Subject: "alice"})
		r.presets = presets
		results := r.reviewAll(t.Context(), items)

		require.Len(t, results, len(items))
		assert.Equal(t, []string{"prod/presets"}, presets.listed, "one list of instance presets, in their namespace")
		assert.Equal(t, int32(1), presets.clusterLists.Load(), "one list of cluster presets")
		for i, res := range results {
			assert.Equal(t, items[i].Id, res.answer.Id, "answers keep the order of the items")
		}
		assert.Equal(t, api.SelfAccessReviewAnswerDecisionConditional, *results[0].answer.Decision, "small")
		assert.Equal(t, api.SelfAccessReviewAnswerDecisionDenied, *results[1].answer.Decision, "monitored")
		assert.Equal(t, api.SelfAccessReviewAnswerDecisionDenied, *results[2].answer.Decision, "gone")
		assert.Equal(t, api.SelfAccessReviewAnswerDecisionDenied, *results[3].answer.Decision, "large")
		assert.Equal(t, api.SelfAccessReviewAnswerDecisionConditional, *results[100].answer.Decision, "standard")
	})

	t.Run("many namespaces", func(t *testing.T) {
		t.Parallel()

		inNamespace := func(id, cluster, namespace, preset string) api.SelfAccessReviewItem {
			return api.SelfAccessReviewItem{
				Id:        id,
				Operation: "createInstance",
				Params:    paramsRef("cluster", cluster, "namespace", namespace, "name", "x", "instancePreset", preset),
			}
		}
		presets := newFakePresets()
		r := newReviewer(t, presetReviewPolicy, rbac.User{Subject: "alice"})
		r.presets = presets
		results := r.reviewAll(t.Context(), []api.SelfAccessReviewItem{
			inNamespace("presets", "prod", "presets", "small"),
			inNamespace("team", "prod", "team", "gone"),
			inNamespace("not-in-presets", "prod", "presets", "gone"),
			inNamespace("elsewhere", "elsewhere", "presets", "small"),
		})

		require.Len(t, results, 4)
		assert.ElementsMatch(t, []string{"prod/", "elsewhere/presets"}, presets.listed, "every namespace of prod in one list")
		assert.Equal(t, conditional(missing("", "instances", "create", "prod/presets/x")), gotAnswer(t, results[0].answer))
		assert.Equal(t, conditional(missing("", "instances", "create", "prod/team/x")), gotAnswer(t, results[1].answer))
		assert.Equal(t, denied(notFound("metadata.annotations[openeverest.io/instance-preset]")), gotAnswer(t, results[2].answer), "a preset of another namespace")
		assert.Equal(t, denied(notFound("metadata.annotations[openeverest.io/instance-preset]")), gotAnswer(t, results[3].answer))
	})

	t.Run("no preset to read", func(t *testing.T) {
		t.Parallel()

		presets := newFakePresets()
		r := newReviewer(t, presetReviewPolicy, rbac.User{Subject: "alice"})
		r.presets = presets
		r.reviewAll(t.Context(), []api.SelfAccessReviewItem{
			copyOf("unreadable", "x", "instancePreset", "large"),
			copyOf("unbound", "", "instancePreset", "small"),
			{Id: "create", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "dev", "name", "x", "instancePreset", "small")},
		})
		assert.Zero(t, presets.instanceLists.Load()+presets.clusterLists.Load(), "no list")
	})
}

// TestReview_PresetReadFails checks that the copies a failed read leaves
// undecided are answered with an error a client may retry, and the other
// items as usual.
func TestReview_PresetReadFails(t *testing.T) {
	t.Parallel()

	presets := newFakePresets()
	presets.err = errors.New("the cluster is unreachable")
	r := newReviewer(t, presetReviewPolicy, rbac.User{Subject: "alice"})
	r.presets = presets
	results := r.reviewAll(t.Context(), []api.SelfAccessReviewItem{
		{Id: "a", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "small")},
		{Id: "b", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "presets", "name", "y", "instancePreset", "monitored")},
		{Id: "c", Operation: "createInstance", Params: paramsRef("cluster", "prod", "namespace", "presets", "name", "z", "instancePreset", "large")},
	})
	require.Len(t, results, 3)
	assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[0].answer))
	assert.Contains(t, results[0].answer.Error.Message, "the cluster is unreachable")
	assert.Equal(t, itemError(reviewUnavailable, ""), gotAnswer(t, results[1].answer))
	assert.Equal(t, denied(refDenied("metadata.annotations[openeverest.io/instance-preset]", "instance-presets", "read", "prod/presets/large")), gotAnswer(t, results[2].answer))
	assert.Equal(t, int32(1), presets.instanceLists.Load())
}

// TestReviewCopiesEveryPresetHook checks that a review of a preset copy
// runs a check for every hook on an operation's preset path and, when the
// own grant falls back to it, on its own path.
func TestReviewCopiesEveryPresetHook(t *testing.T) {
	t.Parallel()

	for _, op := range rbac.Operations {
		if op.Alternative == nil {
			continue
		}
		for _, name := range op.Alternative.Hooks {
			assert.Contains(t, copyChecks, name, "operation %s's preset path names hook %s, which a review of a copy does not run", op.ID, name)
		}
		if !op.Alternative.Fallback {
			continue
		}
		for _, name := range op.Hooks {
			assert.Contains(t, copyChecks, name, "operation %s falls back to its preset path from hook %s, which a review of a copy does not run", op.ID, name)
		}
	}
}

// TestRBAC_CreateSelfAccessReview_Presets checks that the handler lists
// the presets a request's items ask to copy through the next handler,
// once, and logs nothing for items it answers.
func TestRBAC_CreateSelfAccessReview_Presets(t *testing.T) {
	t.Parallel()

	presets := newFakePresets()
	items := make([]api.SelfAccessReviewItem, 0, 10)
	for i := range 10 {
		items = append(items, api.SelfAccessReviewItem{
			Id:        fmt.Sprintf("%d", i),
			Operation: "createInstance",
			Params:    paramsRef("cluster", "prod", "namespace", "presets", "name", fmt.Sprintf("db%d", i), "instancePreset", "small"),
		})
	}
	review := &api.SelfAccessReviewRequest{Items: items}
	next := &handlers.MockHandler{}
	next.On("CreateSelfAccessReview", mock.Anything, review).Return(&api.SelfAccessReview{Items: []api.SelfAccessReviewAnswer{}}, nil).Once()
	next.On("ListInstancePresets", mock.Anything, "prod", "presets", "").
		Return(&corev1alpha1.InstancePresetList{Items: presets.instancePresets}, nil).Once()
	h, ctx := newDenialHandler(t, presetReviewPolicy, next, rbac.User{Subject: "alice"})

	got, err := h.CreateSelfAccessReview(ctx, review)
	require.NoError(t, err)
	require.Len(t, got.Items, len(items))
	for _, answer := range got.Items {
		assert.Equal(t, conditional(missing("", "instances", "create", "prod/presets/db"+answer.Id)), gotAnswer(t, answer))
	}
	next.AssertExpectations(t)
	next.AssertNumberOfCalls(t, "ListInstancePresets", 1)
}

// TestRBAC_CreateInstance_PresetDestinations checks the RBAC handler and
// a review agree on a copy of a preset that pins monitoring destinations.
// The handler checks the destinations against the caller after deciding
// between instances:create and instances:create-from-preset, so they are
// named only once that is decided. The replay harness also compares the
// review of each request with the handler's answer.
func TestRBAC_CreateInstance_PresetDestinations(t *testing.T) {
	t.Parallel()

	const (
		presetField = "metadata.annotations[openeverest.io/instance-preset]"
		pmmField    = "spec.monitoring.destinations[0].destinationRef.name"
		grafana     = "spec.monitoring.destinations[1].destinationRef.name"
	)
	presets := newFakePresets()
	monitored := presets.instancePresets[1]
	require.Equal(t, "monitored", monitored.GetName())
	copied := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "x",
			Namespace:   "presets",
			Annotations: map[string]string{"openeverest.io/instance-preset": "monitored"},
		},
		Spec: monitored.Spec.InstanceSpec,
	}
	tests := []struct {
		name  string
		rules []string
		// wantHandler are the causes of the handler's 403, nil if it
		// creates the copy.
		wantHandler []handlers.Cause
		wantReview  wantAnswer
	}{
		{
			name: "create-from-preset and read on every destination",
			rules: []string{
				"p, role:preset, instances, create-from-preset, prod/presets/*",
				"p, role:preset, instance-presets, read, prod/presets/monitored",
				"p, role:preset, monitoring-destinations, read, prod/presets/*",
			},
			wantReview: conditional(missing("", "instances", "create", "prod/presets/x")),
		},
		{
			name: "create-from-preset without read on a destination",
			rules: []string{
				"p, role:preset, instances, create-from-preset, prod/presets/*",
				"p, role:preset, instance-presets, read, prod/presets/monitored",
				"p, role:preset, monitoring-destinations, read, prod/presets/pmm",
			},
			wantHandler: []handlers.Cause{refDenied(grafana, "monitoring-destinations", "read", "prod/presets/grafana")},
			wantReview:  denied(refDenied(grafana, "monitoring-destinations", "read", "prod/presets/grafana")),
		},
		{
			name: "no create-from-preset is told before the destinations",
			rules: []string{
				"p, role:preset, instance-presets, read, prod/presets/monitored",
			},
			wantHandler: []handlers.Cause{missing("", "instances", "create-from-preset", "prod/presets/x")},
			wantReview:  denied(missing("", "instances", "create-from-preset", "prod/presets/x")),
		},
		{
			// The review can't read a preset the caller may not read, so it
			// does not know the destinations the handler names too.
			name: "no read on the preset",
			rules: []string{
				"p, role:preset, instances, create-from-preset, prod/presets/*",
			},
			wantHandler: []handlers.Cause{
				refDenied(pmmField, "monitoring-destinations", "read", "prod/presets/pmm"),
				refDenied(grafana, "monitoring-destinations", "read", "prod/presets/grafana"),
				refDenied(presetField, "instance-presets", "read", "prod/presets/monitored"),
			},
			wantReview: denied(refDenied(presetField, "instance-presets", "read", "prod/presets/monitored")),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			policy := newPolicy(append(tt.rules, "g, alice, role:preset")...)
			next := &handlers.MockHandler{}
			next.On("GetInstancePreset", mock.Anything, "prod", "presets", "monitored").Return(&monitored, nil)
			next.On("CreateInstance", mock.Anything, "prod", mock.Anything).Return(copied, nil)
			h, ctx := newDenialHandler(t, policy, next, rbac.User{Subject: "alice"})

			_, err := h.CreateInstance(ctx, "prod", copied.DeepCopy())
			if tt.wantHandler == nil {
				require.NoError(t, err)
			} else {
				assert.Equal(t, tt.wantHandler, denialCauses(t, err))
			}

			r := newReviewer(t, policy, rbac.User{Subject: "alice"})
			r.presets = presets
			got := r.review(ctx, api.SelfAccessReviewItem{
				Id:        "item",
				Operation: "createInstance",
				Params:    paramsRef("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "monitored"),
			})
			assert.Equal(t, tt.wantReview, gotAnswer(t, got.answer))
		})
	}
}

// TestRBAC_CreateInstance_PresetEdit checks that the condition of a
// review's answer to a preset copy holds for the handler: an exact copy is
// created with instances:create-from-preset, and an edit to any part of
// it, even a label outside spec, needs the instances:create the condition
// names. An edit is then checked like any create, so the references the
// preset vouched for need read too.
func TestRBAC_CreateInstance_PresetEdit(t *testing.T) {
	t.Parallel()

	presets := newFakePresets()
	small := presets.instancePresets[0]
	require.Equal(t, "small", small.GetName())
	exactCopy := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "x",
			Namespace:   "presets",
			Annotations: map[string]string{"openeverest.io/instance-preset": "small"},
		},
		Spec: small.Spec.InstanceSpec,
	}
	labelled := exactCopy.DeepCopy()
	labelled.SetLabels(map[string]string{"team": "a"})
	fromPreset := []string{
		"p, role:preset, instances, create-from-preset, prod/presets/*",
		"p, role:preset, instance-presets, read, prod/presets/small",
	}
	condition := missing("", "instances", "create", "prod/presets/x")

	r := newReviewer(t, newPolicy(slices.Concat(fromPreset, []string{"g, alice, role:preset"})...), rbac.User{Subject: "alice"})
	r.presets = presets
	got := r.review(t.Context(), api.SelfAccessReviewItem{
		Id:        "item",
		Operation: "createInstance",
		Params:    paramsRef("cluster", "prod", "namespace", "presets", "name", "x", "instancePreset", "small"),
	})
	require.Equal(t, conditional(condition), gotAnswer(t, got.answer))

	tests := []struct {
		name     string
		rules    []string
		instance *corev1alpha1.Instance
		// wantCauses are the causes of the handler's 403, nil if it
		// creates the instance.
		wantCauses []handlers.Cause
	}{
		{
			name:     "an exact copy with create-from-preset",
			rules:    fromPreset,
			instance: exactCopy,
		},
		{
			name:     "a label with create-from-preset",
			rules:    fromPreset,
			instance: labelled,
			wantCauses: []handlers.Cause{{
				Reason:  handlers.ReasonPresetMismatch,
				Message: "not allowed on an instance created from a preset",
				Field:   "metadata.labels[team]",
			}},
		},
		{
			name: "a label with the grant the condition names",
			rules: slices.Concat(fromPreset, []string{
				"p, role:preset, instances, create, prod/presets/*",
				"p, role:preset, providers, read, prod/mysql",
			}),
			instance: labelled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			next := &handlers.MockHandler{}
			next.On("GetInstancePreset", mock.Anything, "prod", "presets", "small").Return(&small, nil)
			next.On("CreateInstance", mock.Anything, "prod", mock.Anything).Return(tt.instance, nil)
			h, ctx := newDenialHandler(t, newPolicy(append(tt.rules, "g, alice, role:preset")...), next, rbac.User{Subject: "alice"})

			_, err := h.CreateInstance(ctx, "prod", tt.instance.DeepCopy())
			if tt.wantCauses == nil {
				require.NoError(t, err)
				return
			}
			assert.Equal(t, tt.wantCauses, denialCauses(t, err))
		})
	}
}
