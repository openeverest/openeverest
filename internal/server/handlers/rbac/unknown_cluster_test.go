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
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	objectref "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	extensionsv1alpha1 "github.com/openeverest/openeverest/api/v2/extensions/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	k8shandler "github.com/openeverest/openeverest/v2/internal/server/handlers/k8s"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// unknownClusterPolicy grants alice everything on prod, which this
// single-cluster server does not serve (spec 013 §4.9's prod-cluster admin),
// and bob everything on main.
func unknownClusterPolicy() string {
	return newPolicy(
		"p, alice, clusters, read, prod",
		"p, alice, *, *, prod/*",
		"p, alice, *, *, prod/*/*",
		"p, bob, clusters, read, main",
		"p, bob, *, *, main/*",
		"p, bob, *, *, main/*/*",
	)
}

// unknownClusterObjects are main's objects the operations below reach.
func unknownClusterObjects() []client.Object {
	const ns = "ns1"
	instance := objectref.ObjectRef{Name: "db1"}
	return []client.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}},
		&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "db1"}},
		&corev1alpha1.InstancePreset{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "small"}},
		&corev1alpha1.Provider{ObjectMeta: metav1.ObjectMeta{Name: "psmdb"}},
		&backupv1alpha1.BackupClass{ObjectMeta: metav1.ObjectMeta{Name: "pbm"}},
		&backupv1alpha1.Backup{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "backup1"},
			Spec: backupv1alpha1.BackupSpec{
				Origin: backupv1alpha1.BackupOrigin{Type: backupv1alpha1.BackupOriginTypeInstance, InstanceRef: &instance},
			},
		},
		&backupv1alpha1.Restore{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "restore1"},
			Spec:       backupv1alpha1.RestoreSpec{InstanceRef: instance},
		},
		&monitoringv1alpha1.MonitoringBinding{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "binding1"},
			Spec:       monitoringv1alpha1.MonitoringBindingSpec{InstanceRef: instance},
		},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Namespace: ns, Name: "config1",
			Labels: map[string]string{common.OpenEverestManagedLabel: "true"},
		}},
		&extensionsv1alpha1.Plugin{ObjectMeta: metav1.ObjectMeta{Name: "sql-explorer"}},
	}
}

// TestRBAC_UnknownCluster runs operations of every handler family through the
// RBAC handler and the Kubernetes handler of a server that serves only main
// (spec 013 §4.5, #3803). For prod, a caller with a grant there learns that it
// does not exist; a caller without one gets what they would get for a cluster
// that exists: 403, or an empty list. Requests for main are served as before.
// A caller with no grant anywhere gets the same answer for both, but for the
// cluster named in the request.
func TestRBAC_UnknownCluster(t *testing.T) {
	t.Parallel()

	const ns = "ns1"
	testCases := []struct {
		desc string
		// call returns the number of items of a list, and -1 for anything else.
		call func(ctx context.Context, h handlers.Handler, cluster string) (int, error)
		// onMainReachesConnector is set where the test's connector can't
		// serve the request: main only has to get past the cluster.
		onMainReachesConnector bool
	}{
		// Instances.
		{desc: "list instances", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListInstances(ctx, cluster, ns)
			return itemCount(list, err)
		}},
		{desc: "get instance", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetInstance(ctx, cluster, ns, "db1")
			return -1, err
		}},
		{desc: "update instance", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.UpdateInstance(ctx, cluster, &corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "db1"}})
			return -1, err
		}},
		{desc: "delete instance", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			return -1, h.DeleteInstance(ctx, cluster, ns, "db1", nil)
		}},
		// Backups and restores, flat routes included: those fetch before they enforce.
		{desc: "list backups", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListBackups(ctx, cluster, ns, nil)
			return itemCount(list, err)
		}},
		{desc: "get backup", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetBackup(ctx, cluster, ns, "backup1")
			return -1, err
		}},
		{desc: "delete backup", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			return -1, h.DeleteBackup(ctx, cluster, ns, "backup1", nil)
		}},
		{desc: "list instance backups", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListInstanceBackups(ctx, cluster, ns, "db1")
			return -1, ignoreList(list, err)
		}},
		{desc: "get restore", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetRestore(ctx, cluster, ns, "restore1")
			return -1, err
		}},
		{desc: "delete restore", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			return -1, h.DeleteRestore(ctx, cluster, ns, "restore1")
		}},
		// Presets.
		{desc: "list instance presets", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListInstancePresets(ctx, cluster, ns, "")
			return itemCount(list, err)
		}},
		{desc: "get instance preset", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetInstancePreset(ctx, cluster, ns, "small")
			return -1, err
		}},
		{desc: "list cluster instance presets", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListClusterInstancePresets(ctx, cluster, "")
			return itemCount(list, err)
		}},
		// Secrets and config maps.
		{desc: "list secrets", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListSecrets(ctx, cluster, ns, handlers.SecretFilter{})
			return itemCount(list, err)
		}},
		{desc: "create secret", onMainReachesConnector: true, call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.CreateSecret(ctx, cluster, ns, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "secret1"}})
			return -1, err
		}},
		{desc: "list config maps", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListConfigMaps(ctx, cluster, ns, "", "")
			return itemCount(list, err)
		}},
		{desc: "get config map", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetConfigMap(ctx, cluster, ns, "config1")
			return -1, err
		}},
		// Cluster-scoped resources.
		{desc: "list namespaces", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListNamespaces(ctx, cluster)
			return len(list), err
		}},
		{desc: "list providers", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListProviders(ctx, cluster)
			return itemCount(list, err)
		}},
		{desc: "get provider", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetProvider(ctx, cluster, "psmdb")
			return -1, err
		}},
		{desc: "list backup classes", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListBackupClasses(ctx, cluster, "")
			return itemCount(list, err)
		}},
		{desc: "get backup class", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetBackupClass(ctx, cluster, "pbm")
			return -1, err
		}},
		{desc: "list storage classes", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListStorageClasses(ctx, cluster)
			return itemCount(list, err)
		}},
		{desc: "list plugins", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListPlugins(ctx, cluster)
			return len(list), err
		}},
		{desc: "get plugin context", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			pc, err := h.GetPluginContext(ctx, cluster)
			if err != nil {
				return 0, err
			}
			return len(pc.Namespaces), nil
		}},
		{desc: "get cluster", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetCluster(ctx, cluster)
			return -1, err
		}},
		// Monitoring.
		{desc: "list monitoring destinations", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListMonitoringDestinations(ctx, cluster, ns, nil)
			return itemCount(list, err)
		}},
		{desc: "get monitoring binding", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			_, err := h.GetMonitoringBinding(ctx, cluster, ns, "binding1")
			return -1, err
		}},
		// Events.
		{desc: "list events", call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			list, err := h.ListEvents(ctx, cluster, nil, 10, "")
			return itemCount(list, err)
		}},
		{desc: "watch events", onMainReachesConnector: true, call: func(ctx context.Context, h handlers.Handler, cluster string) (int, error) {
			w, err := h.WatchEvents(ctx, cluster, nil, "")
			if err != nil {
				return 0, err
			}
			defer w.Stop()
			select {
			case <-w.ResultChan():
				return 1, nil
			default:
				return 0, nil
			}
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			t.Run("prod, with a grant there: 404", func(t *testing.T) {
				t.Parallel()
				_, err := tc.call(userContext("alice"), newUnknownClusterChain(t), "prod")
				require.Error(t, err)
				assert.True(t, handlers.IsClusterNotFound(err), "got %v", err)
				assert.True(t, k8serrors.IsNotFound(err), "got %v", err)
			})
			t.Run("prod, without a grant there: as for a cluster that exists", func(t *testing.T) {
				t.Parallel()
				n, err := tc.call(userContext("bob"), newUnknownClusterChain(t), "prod")
				if n >= 0 {
					require.NoError(t, err)
					assert.Zero(t, n)
					return
				}
				assert.ErrorIs(t, err, ErrInsufficientPermissions)
			})
			t.Run("prod and main, without any grant: the same answer", func(t *testing.T) {
				t.Parallel()
				if tc.onMainReachesConnector {
					t.Skip("the test's connector can't serve main")
				}
				onProd, prodErr := tc.call(userContext("carol"), newUnknownClusterChain(t), "prod")
				onMain, mainErr := tc.call(userContext("carol"), newUnknownClusterChain(t), k8shandler.ServedClusterName)
				assert.Equal(t, onMain, onProd)
				assert.Equal(t, denialJSON(t, mainErr), strings.ReplaceAll(denialJSON(t, prodErr), "prod", k8shandler.ServedClusterName))
			})
			t.Run("main: served", func(t *testing.T) {
				t.Parallel()
				_, err := tc.call(userContext("bob"), newUnknownClusterChain(t), k8shandler.ServedClusterName)
				if tc.onMainReachesConnector {
					assert.False(t, handlers.IsClusterNotFound(err), "got %v", err)
					return
				}
				require.NoError(t, err)
			})
		})
	}
}

// newUnknownClusterChain returns the RBAC handler in front of the Kubernetes
// handler of a server that serves only main.
//
//nolint:ireturn
func newUnknownClusterChain(t *testing.T) handlers.Handler {
	t.Helper()
	authorizer, err := rbac.NewAuthorizer(context.Background(), newConfigMapMock(unknownClusterPolicy()), zap.NewNop().Sugar())
	require.NoError(t, err)
	fakeClient := fake.NewClientBuilder().
		WithScheme(kubernetes.CreateScheme()).
		WithObjects(unknownClusterObjects()...).
		Build()
	connector := kubernetes.NewEmpty(zap.NewNop().Sugar(), "everest-system").WithKubernetesClient(fakeClient)
	h := replay(t, &rbacHandler{authorizer: authorizer, log: zap.NewNop().Sugar(), userGetter: rbac.GetUser})
	h.SetNext(k8shandler.New(zap.NewNop().Sugar(), connector, ""))
	return h
}

// userContext returns a context carrying a session token for subject, as the
// JWT middleware would set it.
//
//nolint:staticcheck // common.UserCtxKey is a string key kept for echo-jwt compatibility
func userContext(subject string) context.Context {
	claims := jwt.MapClaims{"sub": subject + ":login", "iss": session.SessionManagerClaimsIssuer}
	token := &jwt.Token{Header: map[string]any{"typ": string(session.KindSession)}, Claims: claims}
	return context.WithValue(context.Background(), common.UserCtxKey, token)
}

// denialJSON returns the message and causes of the denial err as the API
// writes them, or "" for no error.
func denialJSON(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	require.ErrorIs(t, err, ErrInsufficientPermissions)
	message, causes := Denial(err)
	body, marshalErr := json.Marshal(map[string]any{"message": message, "causes": causes})
	require.NoError(t, marshalErr)
	return string(body)
}

// itemCount returns the number of items of a Kubernetes list.
func itemCount(list any, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	return reflect.ValueOf(list).Elem().FieldByName("Items").Len(), nil
}

func ignoreList(_ any, err error) error {
	return err
}

func TestHoldsGrantIn(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		desc      string
		policy    string
		user      rbac.User
		resources []string
		want      bool
	}{
		{
			desc:   "the cluster's namespaced objects",
			policy: newPolicy("p, alice, instances, read, prod/*/*"),
			want:   true,
		},
		{
			desc:   "one namespace",
			policy: newPolicy("p, alice, instances, read, prod/ns1/*"),
			want:   true,
		},
		{
			desc:   "one object",
			policy: newPolicy("p, alice, instances, read, prod/ns1/db1"),
			want:   true,
		},
		{
			desc:   "any cluster",
			policy: newPolicy("p, alice, instances, read, */*/*"),
			want:   true,
		},
		{
			desc:   "through a role",
			policy: newPolicy("p, role:prod, *, *, prod/*/*", "g, alice, role:prod"),
			want:   true,
		},
		{
			desc:   "through a group",
			policy: newPolicy("p, dba, instances, *, prod/*/*"),
			user:   rbac.User{Subject: "alice", Groups: []string{"dba"}},
			want:   true,
		},
		{
			desc:      "any of several resources",
			policy:    newPolicy("p, alice, backups, read, prod/*/*"),
			resources: []string{rbac.ResourceInstances, rbac.ResourceBackups},
			want:      true,
		},
		{
			desc:   "another cluster",
			policy: newPolicy("p, alice, instances, read, staging/*/*"),
		},
		{
			desc:   "another resource",
			policy: newPolicy("p, alice, backups, read, prod/*/*"),
		},
		{
			desc:   "another action",
			policy: newPolicy("p, alice, instances, delete, prod/*/*"),
		},
		{
			desc:   "a global object names no cluster",
			policy: newPolicy("p, alice, *, read, *"),
		},
		{
			desc:   "another subject",
			policy: newPolicy("p, bob, instances, read, prod/*/*"),
		},
		{
			desc:   "a delegated token whose plugin did not declare the action",
			policy: newPolicy("p, alice, instances, read, prod/*/*"),
			user:   rbac.User{Subject: "alice", Kind: rbac.PrincipalDelegated},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			authorizer, err := rbac.NewAuthorizer(context.Background(), newConfigMapMock(tc.policy), zap.NewNop().Sugar())
			require.NoError(t, err)
			h := &rbacHandler{authorizer: authorizer, log: zap.NewNop().Sugar(), userGetter: testUserGetter}
			user := tc.user
			if user.Subject == "" {
				user = rbac.User{Subject: "alice"}
			}
			resources := tc.resources
			if resources == nil {
				resources = []string{rbac.ResourceInstances}
			}

			got, err := h.holdsGrantIn(testUserContext(user), "prod", rbac.ActionRead, resources...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
