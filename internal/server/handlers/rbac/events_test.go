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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/controller/lifecycleevents"
	"github.com/openeverest/openeverest/v2/internal/events"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

func lifecycleEvent(namespace, object string) eventsv1.Event {
	return eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: object + ".created"},
		Regarding: corev1.ObjectReference{
			APIVersion: corev1alpha1.GroupVersion.String(), Kind: "Instance", Namespace: namespace, Name: object,
		},
	}
}

func eventNames(evs []eventsv1.Event) []string {
	names := make([]string, 0, len(evs))
	for _, ev := range evs {
		names = append(names, ev.Name)
	}
	return names
}

//nolint:gochecknoglobals // shared test table
var eventPolicyCases = []struct {
	desc   string
	policy string
	want   []string
}{
	{
		desc:   "admin reads every event",
		policy: newPolicy("g, bob, role:admin"),
		want:   []string{"db1.created", "db2.created", "my-provider.created", "my-plugin.created"},
	},
	{
		desc:   "namespace grant reads only the events of that namespace",
		policy: newPolicy("p, role:test, instances, read-events, prod/team-a/*", "g, bob, role:test"),
		want:   []string{"db1.created"},
	},
	{
		desc:   "object grant reads only the events about that object",
		policy: newPolicy("p, role:test, instances, read-events, prod/team-b/db2", "g, bob, role:test"),
		want:   []string{"db2.created"},
	},
	{
		desc:   "read on instances does not grant events",
		policy: newPolicy("p, role:test, instances, read, prod/*/*", "g, bob, role:test"),
		want:   []string{},
	},
	{
		desc:   "all actions on instances grant events",
		policy: newPolicy("p, role:test, instances, *, prod/team-a/*", "g, bob, role:test"),
		want:   []string{"db1.created"},
	},
	{
		desc:   "read-events on another kind reads nothing",
		policy: newPolicy("p, role:test, backups, read-events, prod/*/*", "g, bob, role:test"),
		want:   []string{},
	},
	{
		desc:   "grant on another cluster reads nothing",
		policy: newPolicy("p, role:test, instances, read-events, staging/*/*", "g, bob, role:test"),
		want:   []string{},
	},
}

func allLifecycleEvents() []eventsv1.Event {
	provider := lifecycleEvent("", "my-provider")
	provider.Namespace = "default"
	provider.Regarding.APIVersion = corev1alpha1.GroupVersion.String()
	provider.Regarding.Kind = "Provider"
	provider.Regarding.Namespace = ""
	return []eventsv1.Event{
		lifecycleEvent("team-a", "db1"),
		lifecycleEvent("team-b", "db2"),
		provider,
		lifecycleEvent("everest-system", "my-plugin"),
	}
}

func TestRBAC_ListEventsAuthorizesTheRegardingObject(t *testing.T) {
	t.Parallel()

	evs := []eventsv1.Event{
		lifecycleEvent("team-a", "db1"),
		{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "prod-provider.created"},
			Regarding: corev1.ObjectReference{
				APIVersion: corev1alpha1.GroupVersion.String(), Kind: "Provider", Name: "prod-provider",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "prod-plugin.created"},
			Regarding: corev1.ObjectReference{
				APIVersion: extensionsv1alpha1.GroupVersion.String(), Kind: "Plugin", Name: "prod-plugin",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "team-a.created"},
			Regarding:  corev1.ObjectReference{APIVersion: "v1", Kind: "Namespace", Name: "team-a"},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Namespace: "everest-system", Name: "alice.login"},
			Regarding:  corev1.ObjectReference{Kind: "User", Namespace: "everest-system", Name: "alice"},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "widget.created"},
			Regarding:  corev1.ObjectReference{APIVersion: "example.com/v1", Kind: "Widget", Namespace: "team-a", Name: "widget"},
		},
	}
	cases := []struct {
		name   string
		policy string
		want   []string
	}{
		{
			name:   "admin reads the events of every recorded kind",
			policy: newPolicy("g, bob, role:admin"),
			want:   []string{"db1.created", "prod-provider.created", "prod-plugin.created", "team-a.created", "alice.login"},
		},
		{
			name:   "namespaced grant reads no cluster-scoped or login events",
			policy: newPolicy("p, role:test, instances, read-events, prod/team-a/*", "g, bob, role:test"),
			want:   []string{"db1.created"},
		},
		{
			name:   "provider events use provider read-events permissions",
			policy: newPolicy("p, role:test, providers, read-events, prod/*", "g, bob, role:test"),
			want:   []string{"prod-provider.created"},
		},
		{
			name:   "cluster-scoped resource uses the cluster/name object",
			policy: newPolicy("p, role:test, plugins, read-events, prod/*", "g, bob, role:test"),
			want:   []string{"prod-plugin.created"},
		},
		{
			name:   "namespace events need read-events on the namespace",
			policy: newPolicy("p, role:test, namespaces, read-events, prod/team-a", "g, bob, role:test"),
			want:   []string{"team-a.created"},
		},
		{
			name: "resource wildcard reads every object's events but no logins",
			policy: newPolicy(
				"p, role:test, *, read-events, */*/*", "p, role:test, *, read-events, */*", "g, bob, role:test",
			),
			want: []string{"db1.created", "prod-provider.created", "prod-plugin.created", "team-a.created"},
		},
		{
			name:   "platform permission reads login events",
			policy: newPolicy("p, role:test, platform-events, read, *", "g, bob, role:test"),
			want:   []string{"alice.login"},
		},
	}
	ctx := testUserContext(rbac.User{Subject: "bob"})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			next := &handlers.MockHandler{}
			next.On("ListEvents", mock.Anything, "prod", mock.Anything, int64(100), "").
				Return(&eventsv1.EventList{Items: evs}, nil)
			h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

			list, err := h.ListEvents(ctx, "prod", nil, 100, "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, eventNames(list.Items))
		})
	}
}

// backupEvent returns an event about the Backup or Restore name in team-a, with the
// instance and storage annotations the recorder writes when they are not empty.
func backupEvent(kind, name, instance, storage string) eventsv1.Event {
	annotations := make(map[string]string)
	if instance != "" {
		annotations[events.AnnotationInstance] = instance
	}
	if storage != "" {
		annotations[events.AnnotationBackupStorage] = storage
	}
	return eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a", Name: name + "." + strings.ToLower(kind), Annotations: annotations,
		},
		Regarding: corev1.ObjectReference{
			APIVersion: backupv1alpha1.GroupVersion.String(), Kind: kind, Namespace: "team-a", Name: name,
		},
	}
}

func TestRBAC_ListEventsAuthorizesBackupsAndRestoresOnTheirInstance(t *testing.T) {
	t.Parallel()

	evs := []eventsv1.Event{
		backupEvent("Backup", "b1", "orders", "s3-a"),
		backupEvent("Restore", "r1", "orders", ""),
		// Named like the orders Instance, but belong to payments.
		backupEvent("Backup", "orders", "payments", "s3-a"),
		backupEvent("Restore", "orders", "payments", ""),
		// External backups belong to no Instance.
		backupEvent("Backup", "ext1", "", "s3-a"),
		backupEvent("Backup", "ext2", "", "s3-b"),
		// Recorded before events named the storage.
		backupEvent("Backup", "ext3", "", ""),
		// Restores always name their Instance; one that doesn't isn't keyed on its own name.
		backupEvent("Restore", "orphan", "", ""),
	}
	cases := []struct {
		name   string
		policy string
		want   []string
	}{
		{
			name:   "admin reads every event",
			policy: newPolicy("g, bob, role:admin"),
			want: []string{
				"b1.backup", "r1.restore", "orders.backup", "orders.restore",
				"ext1.backup", "ext2.backup", "ext3.backup", "orphan.restore",
			},
		},
		{
			name: "instance grant reads the events of that instance's backups and restores",
			policy: newPolicy(
				"p, role:test, backups, read-events, prod/team-a/orders",
				"p, role:test, restores, read-events, prod/team-a/orders",
				"g, bob, role:test",
			),
			want: []string{"b1.backup", "r1.restore"},
		},
		{
			name:   "instance grant reads no backup named like the instance",
			policy: newPolicy("p, role:test, backups, read-events, prod/team-a/payments", "g, bob, role:test"),
			want:   []string{"orders.backup"},
		},
		{
			name:   "grant on a backup's own name reads nothing",
			policy: newPolicy("p, role:test, backups, read-events, prod/team-a/b1", "g, bob, role:test"),
			want:   []string{},
		},
		{
			name:   "restores grant reads no backup events",
			policy: newPolicy("p, role:test, restores, read-events, prod/team-a/orders", "g, bob, role:test"),
			want:   []string{"r1.restore"},
		},
		{
			name:   "namespace-wide grant without storage read reads no external backup",
			policy: newPolicy("p, role:test, backups, read-events, prod/team-a/*", "g, bob, role:test"),
			want:   []string{"b1.backup", "orders.backup"},
		},
		{
			name: "namespace-wide grant with storage read reads the external backups in that storage",
			policy: newPolicy(
				"p, role:test, backups, read-events, prod/team-a/*",
				"p, role:test, backup-storages, read, prod/team-a/s3-a",
				"g, bob, role:test",
			),
			want: []string{"b1.backup", "orders.backup", "ext1.backup"},
		},
		{
			name: "external backup without a recorded storage needs read on every storage",
			policy: newPolicy(
				"p, role:test, backups, read-events, prod/team-a/*",
				"p, role:test, backup-storages, read, prod/team-a/*",
				"g, bob, role:test",
			),
			want: []string{"b1.backup", "orders.backup", "ext1.backup", "ext2.backup", "ext3.backup"},
		},
		{
			name: "instance grant with storage read reads no external backup",
			policy: newPolicy(
				"p, role:test, backups, read-events, prod/team-a/orders",
				"p, role:test, backup-storages, read, prod/team-a/*",
				"g, bob, role:test",
			),
			want: []string{"b1.backup"},
		},
		{
			name:   "restore without an instance needs the namespace-wide grant",
			policy: newPolicy("p, role:test, restores, read-events, prod/team-a/*", "g, bob, role:test"),
			want:   []string{"r1.restore", "orders.restore", "orphan.restore"},
		},
		{
			name: "grant on another namespace reads nothing",
			policy: newPolicy(
				"p, role:test, backups, read-events, prod/team-b/*",
				"p, role:test, restores, read-events, prod/team-b/*",
				"p, role:test, backup-storages, read, prod/team-b/*",
				"g, bob, role:test",
			),
			want: []string{},
		},
	}
	ctx := testUserContext(rbac.User{Subject: "bob"})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			next := &handlers.MockHandler{}
			next.On("ListEvents", mock.Anything, "prod", mock.Anything, int64(100), "").
				Return(&eventsv1.EventList{Items: evs}, nil)
			h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

			list, err := h.ListEvents(ctx, "prod", nil, 100, "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, eventNames(list.Items))
		})
	}
}

func TestRBAC_ListEvents(t *testing.T) {
	t.Parallel()

	ctx := testUserContext(rbac.User{Subject: "bob"})
	for _, tc := range eventPolicyCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			next := &handlers.MockHandler{}
			next.On("ListEvents", mock.Anything, "prod", mock.Anything, int64(100), "").
				Return(&eventsv1.EventList{Items: allLifecycleEvents()}, nil)
			h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

			list, err := h.ListEvents(ctx, "prod", nil, 100, "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, eventNames(list.Items))
		})
	}
}

func TestRBAC_WatchEvents(t *testing.T) {
	t.Parallel()

	ctx := testUserContext(rbac.User{Subject: "bob"})
	for _, tc := range eventPolicyCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			enf, err := rbac.NewAuthorizer(ctx, newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			source := watch.NewFake()
			next := &handlers.MockHandler{}
			next.On("WatchEvents", mock.Anything, "prod", mock.Anything, "42").Return(source, nil)
			h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: enf, userGetter: testUserGetter})

			w, err := h.WatchEvents(ctx, "prod", nil, "42")
			require.NoError(t, err)
			defer w.Stop()

			go func() {
				for _, ev := range allLifecycleEvents() {
					source.Add(&ev)
				}
				// Bookmarks and errors carry no event data and always pass.
				source.Action(watch.Bookmark, &eventsv1.Event{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "100"}})
				source.Error(&metav1.Status{Code: 410})
			}()

			var got []string
			bookmarkSeen := false
			for !bookmarkSeen {
				select {
				case ev := <-w.ResultChan():
					if ev.Type == watch.Bookmark {
						bookmarkSeen = true
						continue
					}
					got = append(got, ev.Object.(*eventsv1.Event).Name) //nolint:forcetypeassert // only events are added
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for the bookmark")
				}
			}
			assert.Equal(t, watch.Error, (<-w.ResultChan()).Type)
			assert.ElementsMatch(t, tc.want, got)
		})
	}
}

// Events about a recorded kind without an RBAC resource would be hidden from everyone.
func TestEventResourcesCoverRecordedKinds(t *testing.T) {
	t.Parallel()

	scheme := kubernetes.CreateScheme()
	for _, kind := range lifecycleevents.DefaultKinds() {
		gvk, err := apiutil.GVKForObject(kind.New(), scheme)
		require.NoError(t, err)
		rule, ok := eventRules[gvk.GroupKind()]
		if assert.True(t, ok, "no RBAC rule for %s", gvk.GroupKind()) {
			assert.Contains(t, rbac.AllResources, rule.resource)
		}
	}
}
