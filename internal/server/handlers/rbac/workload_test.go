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
	"strconv"
	"sync/atomic"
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
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// A plugin workload is allowed what its Plugin declares within the fixed
// ceiling of spec 003 §10.4, at every authorization point and whether or
// not user RBAC is enforced. These tests go through the RBAC handler; the
// ceiling's table is tested in pkg/rbac.

// adminLikeWorkloadPolicy holds every rule that might be mistaken for a
// grant to the audit plugin's workload.
const adminLikeWorkloadPolicy = `g, plugin:main/audit, role:admin
p, plugin:main/audit, *, *, *
p, plugin:main/audit, *, *, */*
p, plugin:main/audit, *, *, */*/*`

func auditWorkload(permissions ...plugintoken.Permission) rbac.User {
	return rbac.NewWorkloadUser(rbac.Workload{
		Plugin:      plugintoken.PluginRef{Cluster: common.LocalClusterName, Name: "audit", UID: "audit-uid"},
		Permissions: permissions,
	})
}

func declare(action, resource string) plugintoken.Permission {
	return plugintoken.Permission{Verb: action, Resource: resource}
}

// newWorkloadHandler returns an RBAC handler for policy, enforced or not,
// calling next.
func newWorkloadHandler(t *testing.T, policy string, enabled bool, next handlers.Handler) *rbacHandler {
	t.Helper()
	cm := newConfigMapPolicy(policy)
	cm.Data["enabled"] = strconv.FormatBool(enabled)
	client := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(cm).Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(client)
	authorizer, err := rbac.NewAuthorizer(t.Context(), k, zap.NewNop().Sugar())
	require.NoError(t, err)
	return &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: authorizer, userGetter: testUserGetter}
}

// rbacModes are the values of the RBAC switch: user RBAC enforced, and not.
//
//nolint:gochecknoglobals // immutable test table
var rbacModes = []bool{true, false}

func modeName(enabled bool) string {
	return "enforcement " + strconv.FormatBool(enabled)
}

func requirePluginTokenDenied(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, ErrInsufficientPermissions)
	_, causes := Denial(err)
	require.Len(t, causes, 1)
	assert.Equal(t, handlers.ReasonPluginTokenDenied, causes[0].Reason)
}

func TestWorkload_ListInstances(t *testing.T) {
	t.Parallel()

	instances := &corev1alpha1.InstanceList{Items: []corev1alpha1.Instance{
		{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "db1"}},
		{ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "db2"}},
	}}
	testCases := []struct {
		desc    string
		user    rbac.User
		cluster string
		want    []string
	}{
		{desc: "declared read lists every instance of its cluster", user: auditWorkload(declare(rbac.ActionRead, rbac.ResourceInstances)), cluster: common.LocalClusterName, want: []string{"db1", "db2"}},
		{desc: "undeclared read lists nothing", user: auditWorkload(declare(rbac.ActionReadEvents, rbac.ResourceInstances)), cluster: common.LocalClusterName, want: []string{}},
		{desc: "another cluster lists nothing", user: auditWorkload(declare(rbac.ActionRead, rbac.ResourceInstances)), cluster: "prod", want: []string{}},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			for _, enabled := range rbacModes {
				t.Run(modeName(enabled), func(t *testing.T) {
					t.Parallel()
					next := &handlers.MockHandler{}
					next.On("ListInstances", mock.Anything, tc.cluster, "").Return(instances.DeepCopy(), nil)
					h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, next)

					got, err := h.ListInstances(testUserContext(tc.user), tc.cluster, "")
					require.NoError(t, err)
					names := make([]string, 0, len(got.Items))
					for _, inst := range got.Items {
						names = append(names, inst.Name)
					}
					assert.Equal(t, tc.want, names)
				})
			}
		})
	}
}

func TestWorkload_ListInstancesOfUnknownClusterIsHidden(t *testing.T) {
	t.Parallel()

	for _, enabled := range rbacModes {
		t.Run(modeName(enabled), func(t *testing.T) {
			t.Parallel()
			next := &handlers.MockHandler{}
			next.On("ListInstances", mock.Anything, "prod", "").Return(nil, handlers.NewClusterNotFound("prod"))
			h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, next)

			got, err := h.ListInstances(testUserContext(auditWorkload(declare(rbac.ActionRead, rbac.ResourceInstances))), "prod", "")
			require.NoError(t, err, "a workload holds no grant in another cluster, so it is not told the cluster does not exist")
			assert.Empty(t, got.Items)
		})
	}
}

func TestWorkload_Denials(t *testing.T) {
	t.Parallel()

	everything := []plugintoken.Permission{
		declare(rbac.ActionCreate, rbac.ResourceInstances),
		declare(rbac.ActionCreateFromPreset, rbac.ResourceInstances),
		declare(rbac.ActionReadConnection, rbac.ResourceInstances),
		declare(rbac.ActionRead, rbac.ResourceSecrets),
		declare(rbac.ActionUpdate, rbac.ResourceSecrets),
		declare(rbac.ActionDelete, rbac.ResourceBackups),
	}
	testCases := []struct {
		desc string
		call func(h *rbacHandler, user rbac.User) error
	}{
		{
			desc: "instance create",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.CreateInstance(testUserContext(user), common.LocalClusterName, &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "db"},
				})
				return err
			},
		},
		{
			desc: "instance create from a preset",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.CreateInstance(testUserContext(user), common.LocalClusterName, &corev1alpha1.Instance{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:   "ns",
						Name:        "db",
						Annotations: map[string]string{common.InstancePresetAnnotation: "small"},
					},
				})
				return err
			},
		},
		{
			desc: "instance connection",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.GetInstanceConnection(testUserContext(user), common.LocalClusterName, "ns", "db")
				return err
			},
		},
		{
			desc: "secret read",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.GetSecret(testUserContext(user), common.LocalClusterName, "ns", "creds")
				return err
			},
		},
		{
			desc: "secret patch",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.PatchSecret(testUserContext(user), common.LocalClusterName, "ns", "creds", []byte(`{}`))
				return err
			},
		},
		{
			desc: "undeclared get",
			call: func(h *rbacHandler, user rbac.User) error {
				_, err := h.GetInstance(testUserContext(user), common.LocalClusterName, "ns", "db")
				return err
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			for _, enabled := range rbacModes {
				t.Run(modeName(enabled), func(t *testing.T) {
					t.Parallel()
					// The next handler has no expectations: reaching it fails.
					h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, &handlers.MockHandler{})
					requirePluginTokenDenied(t, tc.call(h, auditWorkload(everything...)))
				})
			}
		})
	}
}

// A handler that must fetch an object before it knows which grant it needs
// tells a workload its missing declaration up front.
func TestWorkload_GetBackupUndeclared(t *testing.T) {
	t.Parallel()

	for _, enabled := range rbacModes {
		t.Run(modeName(enabled), func(t *testing.T) {
			t.Parallel()
			h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, &handlers.MockHandler{})
			_, err := h.GetBackup(testUserContext(auditWorkload()), common.LocalClusterName, "ns", "b1")
			requirePluginTokenDenied(t, err)
		})
	}
}

func TestWorkload_GetInstanceDeclared(t *testing.T) {
	t.Parallel()

	for _, enabled := range rbacModes {
		t.Run(modeName(enabled), func(t *testing.T) {
			t.Parallel()
			next := &handlers.MockHandler{}
			next.On("GetInstance", mock.Anything, common.LocalClusterName, "ns", "db").Return(&corev1alpha1.Instance{}, nil)
			h := newWorkloadHandler(t, "", enabled, next)

			_, err := h.GetInstance(testUserContext(auditWorkload(declare(rbac.ActionRead, rbac.ResourceInstances))), common.LocalClusterName, "ns", "db")
			require.NoError(t, err, "a declared read needs no policy grant")
		})
	}
}

func userEvent(name string) eventsv1.Event {
	return eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Namespace: "everest-system", Name: name},
		Regarding:  corev1.ObjectReference{Kind: "User", Namespace: "everest-system", Name: "alice"},
	}
}

func TestWorkload_ListEvents(t *testing.T) {
	t.Parallel()

	const directGrant = "p, plugin:main/audit, platform-events, read, *"
	evs := append(allLifecycleEvents(), userEvent("alice.login"))
	testCases := []struct {
		desc    string
		policy  string
		user    rbac.User
		cluster string
		want    []string
	}{
		{
			desc:    "declared instance events",
			policy:  adminLikeWorkloadPolicy,
			user:    auditWorkload(declare(rbac.ActionReadEvents, rbac.ResourceInstances)),
			cluster: common.LocalClusterName,
			want:    []string{"db1.created", "db2.created", "my-plugin.created"},
		},
		{
			desc:    "declared instance and provider events",
			user:    auditWorkload(declare(rbac.ActionReadEvents, rbac.ResourceInstances), declare(rbac.ActionReadEvents, rbac.ResourceProviders)),
			cluster: common.LocalClusterName,
			want:    []string{"db1.created", "db2.created", "my-plugin.created", "my-provider.created"},
		},
		{
			desc:    "nothing declared, even for an admin",
			policy:  adminLikeWorkloadPolicy,
			user:    auditWorkload(),
			cluster: common.LocalClusterName,
			want:    []string{},
		},
		{
			desc:    "another cluster",
			policy:  directGrant,
			user:    auditWorkload(declare(rbac.ActionReadEvents, rbac.ResourceInstances)),
			cluster: "prod",
			want:    []string{},
		},
		{
			desc:    "platform events with the direct grant",
			policy:  directGrant,
			user:    auditWorkload(declare(rbac.ActionRead, rbac.ResourcePlatformEvents)),
			cluster: common.LocalClusterName,
			want:    []string{"alice.login"},
		},
		{
			desc:    "platform events without the direct grant",
			policy:  adminLikeWorkloadPolicy,
			user:    auditWorkload(declare(rbac.ActionRead, rbac.ResourcePlatformEvents)),
			cluster: common.LocalClusterName,
			want:    []string{},
		},
		{
			desc:    "platform events granted but not declared",
			policy:  directGrant,
			user:    auditWorkload(),
			cluster: common.LocalClusterName,
			want:    []string{},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			for _, enabled := range rbacModes {
				t.Run(modeName(enabled), func(t *testing.T) {
					t.Parallel()
					next := &handlers.MockHandler{}
					next.On("ListEvents", mock.Anything, tc.cluster, mock.Anything, int64(0), "").
						Return(&eventsv1.EventList{Items: append([]eventsv1.Event(nil), evs...)}, nil)
					h := newWorkloadHandler(t, tc.policy, enabled, next)

					got, err := h.ListEvents(testUserContext(tc.user), tc.cluster, nil, 0, "")
					require.NoError(t, err)
					assert.ElementsMatch(t, tc.want, eventNames(got.Items))
				})
			}
		})
	}
}

// swappableAuthorizer answers from whichever Authorizer was stored last, as
// a PolicyAuthorizer does from the policy it last reloaded.
type swappableAuthorizer struct {
	current atomic.Pointer[rbac.PolicyAuthorizer]
}

func (s *swappableAuthorizer) Pin(ctx context.Context) context.Context {
	return s.current.Load().Pin(ctx)
}

func (s *swappableAuthorizer) Decide(ctx context.Context, user rbac.User, req rbac.Request) (rbac.Decision, error) {
	return s.current.Load().Decide(ctx, user, req)
}

func (s *swappableAuthorizer) Scope(ctx context.Context, user rbac.User, req rbac.ScopeRequest) (rbac.ScopeResult, error) {
	return s.current.Load().Scope(ctx, user, req)
}

func (s *swappableAuthorizer) Explain(ctx context.Context, user rbac.User, req rbac.Request) (rbac.Explanation, error) {
	return s.current.Load().Explain(ctx, user, req)
}

func (s *swappableAuthorizer) Grants(ctx context.Context, user rbac.User) ([]rbac.Grant, error) {
	return s.current.Load().Grants(ctx, user)
}

func (s *swappableAuthorizer) Revision(ctx context.Context, user rbac.User) (rbac.Revision, error) {
	return s.current.Load().Revision(ctx, user)
}

func newPolicyAuthorizer(t *testing.T, policy string) *rbac.PolicyAuthorizer {
	t.Helper()
	authorizer, err := rbac.NewAuthorizer(t.Context(), newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	return authorizer
}

// Each streamed event is checked against the policy current when it
// arrives: removing the direct platform-events grant stops later user
// events on a stream already open.
func TestWorkload_WatchEventsFollowsGrantRemoval(t *testing.T) {
	t.Parallel()

	authorizer := &swappableAuthorizer{}
	authorizer.current.Store(newPolicyAuthorizer(t, "p, plugin:main/audit, platform-events, read, *"))
	source := watch.NewFake()
	next := &handlers.MockHandler{}
	next.On("WatchEvents", mock.Anything, common.LocalClusterName, mock.Anything, "").Return(source, nil)
	h := &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: authorizer, userGetter: testUserGetter}

	w, err := h.WatchEvents(testUserContext(auditWorkload(declare(rbac.ActionRead, rbac.ResourcePlatformEvents))), common.LocalClusterName, nil, "")
	require.NoError(t, err)
	defer w.Stop()

	// receive returns the name of the next event, or "" for a bookmark.
	receive := func() string {
		t.Helper()
		select {
		case ev := <-w.ResultChan():
			if ev.Type == watch.Bookmark {
				return ""
			}
			return ev.Object.(*eventsv1.Event).Name //nolint:forcetypeassert // only events are added
		case <-time.After(5 * time.Second):
			require.FailNow(t, "timed out waiting for an event")
			return ""
		}
	}

	first := userEvent("alice.login")
	go source.Add(&first)
	assert.Equal(t, "alice.login", receive())

	authorizer.current.Store(newPolicyAuthorizer(t, ""))
	second := userEvent("bob.login")
	go func() {
		source.Add(&second)
		source.Action(watch.Bookmark, &eventsv1.Event{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "100"}})
	}()
	assert.Empty(t, receive(), "the user event after the grant was removed is filtered out")
}

func TestWorkload_GetUserPermissions(t *testing.T) {
	t.Parallel()

	user := auditWorkload(
		declare(rbac.ActionRead, rbac.ResourceInstances),
		declare(rbac.ActionCreate, rbac.ResourceInstances),
		declare(rbac.ActionRead, rbac.ResourceSecrets),
	)
	for _, enabled := range rbacModes {
		t.Run(modeName(enabled), func(t *testing.T) {
			t.Parallel()
			next := &handlers.MockHandler{}
			next.On("GetUserPermissions", mock.Anything).Return(&api.UserPermissions{Enabled: enabled}, nil)
			h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, next)

			perms, err := h.GetUserPermissions(testUserContext(user))
			require.NoError(t, err)
			assert.True(t, perms.Enabled, "the ceiling is enforced whatever the RBAC switch says")
			require.NotNil(t, perms.Permissions)
			assert.Equal(t, [][]string{{"plugin:main/audit", "instances", "read", "main/*/*"}}, *perms.Permissions)
		})
	}
}

func TestWorkload_GetPluginContext(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc string
		user rbac.User
		want []string
	}{
		{desc: "declared namespace read", user: auditWorkload(declare(rbac.ActionRead, rbac.ResourceNamespaces)), want: []string{"team-a", "team-b"}},
		{desc: "undeclared", user: auditWorkload(), want: []string{}},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()
			for _, enabled := range rbacModes {
				t.Run(modeName(enabled), func(t *testing.T) {
					t.Parallel()
					next := &handlers.MockHandler{}
					next.On("GetPluginContext", mock.Anything, common.LocalClusterName).
						Return(&api.PluginContext{User: tc.user.Subject, Namespaces: []string{"team-a", "team-b"}}, nil)
					h := newWorkloadHandler(t, adminLikeWorkloadPolicy, enabled, next)

					got, err := h.GetPluginContext(testUserContext(tc.user), common.LocalClusterName)
					require.NoError(t, err)
					assert.Equal(t, tc.want, got.Namespaces)
					assert.Empty(t, got.Groups)
				})
			}
		})
	}
}
