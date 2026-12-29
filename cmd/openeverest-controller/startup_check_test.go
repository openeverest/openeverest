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

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

func TestStartupCheck(t *testing.T) {
	t.Parallel()

	v1Namespace := func(annotations map[string]string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "everest-system", Annotations: annotations}}
	}
	v1Operator := func() *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "everest-operator", Namespace: "everest-system"}}
	}
	forbidden := interceptor.Funcs{
		Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, key.Name, errors.New("no"))
		},
	}
	crdsAt := func(version string) []client.Object {
		return coreCRDs(t, version)
	}
	testCases := []struct {
		name      string
		objs      func() []client.Object
		funcs     interceptor.Funcs
		wantV1    bool
		wantCRDs  bool
		wantError bool
	}{
		{name: "starts on its CRDs", objs: func() []client.Object { return crdsAt(contract.Version) }},
		{name: "starts on newer CRDs", objs: func() []client.Object { return crdsAt("999.0.0") }},
		{
			name:     "refuses older CRDs",
			objs:     func() []client.Object { return crdsAt("2.0.0-alpha.1") },
			wantCRDs: true,
		},
		{name: "refuses a cluster without its CRDs", objs: func() []client.Object { return nil }, wantCRDs: true},
		{
			name: "refuses next to v1",
			objs: func() []client.Object {
				return append(crdsAt(contract.Version), v1Namespace(nil), v1Operator())
			},
			wantV1: true,
		},
		{
			name: "starts while openeverest-v1-to-v2 switches the installation",
			objs: func() []client.Object {
				return append(crdsAt(contract.Version),
					v1Namespace(map[string]string{contract.SwitchedAnnotation: "a0b1c2"}), v1Operator())
			},
		},
		{
			name:      "refuses when it may not read the v1 operator",
			objs:      func() []client.Object { return crdsAt(contract.Version) },
			funcs:     forbidden,
			wantError: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(tc.objs()...).
				WithInterceptorFuncs(tc.funcs).Build()

			err := startupCheck(t.Context(), c, startupConfig{buildVersion: "v0.0.0-a1b2c3d", namespace: "openeverest-system"})

			switch {
			case tc.wantV1:
				_, ok := errors.AsType[*upgrade.V1Error](err)
				assert.True(t, ok, "a *upgrade.V1Error, got %v", err)
			case tc.wantCRDs:
				_, ok := errors.AsType[*upgrade.CRDsError](err)
				assert.True(t, ok, "a *upgrade.CRDsError, got %v", err)
				require.ErrorContains(t, err, "Upgrade the CRDs first")
			case tc.wantError:
				require.Error(t, err)
				assert.True(t, apierrors.IsForbidden(err), "a forbidden read fails the check: %v", err)
			default:
				require.NoError(t, err)
			}
		})
	}
}

// testScheme is the controller's scheme, with the CRDs startupCheck reads.
func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(s))
	require.NoError(t, apiextensionsv1.AddToScheme(s))
	return s
}

// coreCRDs returns the core CRDs, each carrying contract version version.
func coreCRDs(t *testing.T, version string) []client.Object {
	t.Helper()
	names, err := upgrade.CoreCRDs()
	require.NoError(t, err)
	objs := make([]client.Object, 0, len(names))
	for _, name := range names {
		objs = append(objs, &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
			Name: name, Annotations: map[string]string{contract.VersionAnnotation: version},
		}})
	}
	return objs
}

// The controller's ClusterRole, from the kubebuilder markers, gets every
// CRD upgrade.CheckCRDs reads.
func TestCRDRuleNamesCoreCRDs(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	require.NoError(t, err)
	role := &rbacv1.ClusterRole{}
	require.NoError(t, yaml.Unmarshal(data, role))
	var names []string
	for _, rule := range role.Rules {
		if slices.Contains(rule.APIGroups, "apiextensions.k8s.io") &&
			slices.Contains(rule.Resources, "customresourcedefinitions") && slices.Contains(rule.Verbs, "get") {
			names = append(names, rule.ResourceNames...)
		}
	}
	slices.Sort(names)

	want, err := upgrade.CoreCRDs()

	require.NoError(t, err)
	assert.Equal(t, want, names, "update the customresourcedefinitions marker in startup_check.go")
}

func TestStartupCheckRecord(t *testing.T) {
	t.Parallel()

	const ns = "openeverest-system"
	record := func(release string) *corev1.ConfigMap {
		return &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: contract.ReleaseConfigMap},
			Data:       map[string]string{contract.ReleaseKey: release},
		}
	}
	release := startupConfig{
		target: upgrade.Target{
			Release: "2.0.0", UpgradableFrom: []string{"2.0.0-rc.1", "2.0.0-rc.2"},
			AcknowledgeValue: upgrade.DefaultAcknowledgeValue,
		},
		isRelease: true, buildVersion: "v2.0.0", namespace: ns,
	}
	acknowledging := release
	acknowledging.target.AcknowledgedFrom = "2.0.0-beta.1"
	development := startupConfig{buildVersion: "v0.0.0-a1b2c3d", namespace: ns}
	noNamespace := release
	noNamespace.namespace = ""
	testCases := []struct {
		name        string
		cfg         startupConfig
		record      *corev1.ConfigMap
		wantRefused bool
		// crdsVersion is the core CRDs' contract version; empty, this
		// checkout's.
		crdsVersion     string
		wantRefusedCRDs bool
		// wantRecord is the release recorded afterwards, "" for none.
		wantRecord string
	}{
		{name: "records the release on a fresh install", cfg: release, wantRecord: "2.0.0"},
		{name: "starts again on its own record", cfg: release, record: record("2.0.0"), wantRecord: "2.0.0"},
		{name: "moves the record from a release it upgrades", cfg: release, record: record("2.0.0-rc.2"), wantRecord: "2.0.0"},
		{
			name: "refuses a release it can't upgrade, keeping its record", cfg: release,
			record: record("2.0.0-beta.1"), wantRefused: true, wantRecord: "2.0.0-beta.1",
		},
		{
			name: "refuses a rollback from a newer release, keeping its record", cfg: release,
			record: record("2.1.0"), wantRefused: true, wantRecord: "2.1.0",
		},
		{
			name: "moves the record from the acknowledged release", cfg: acknowledging,
			record: record("2.0.0-beta.1"), wantRecord: "2.0.0",
		},
		{
			name: "skips the check and the record in a development build", cfg: development,
			record: record("2.0.0-beta.1"), wantRecord: "2.0.0-beta.1",
		},
		{name: "records nothing from a development build", cfg: development},
		{name: "skips the record without a namespace", cfg: noNamespace},
		{
			name: "refuses older CRDs before it reads the record, keeping it", cfg: release,
			crdsVersion: "2.0.0-alpha.1", record: record("2.0.0-rc.2"), wantRefusedCRDs: true, wantRecord: "2.0.0-rc.2",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			crdsVersion := tc.crdsVersion
			if crdsVersion == "" {
				crdsVersion = contract.Version
			}
			b := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
				Namespace: ns, Name: common.ControllerDeploymentName, UID: "controller-uid",
			}}).WithObjects(coreCRDs(t, crdsVersion)...)
			if tc.record != nil {
				b = b.WithObjects(tc.record)
			}
			c := b.Build()

			err := startupCheck(t.Context(), c, tc.cfg)

			switch {
			case tc.wantRefusedCRDs:
				_, ok := errors.AsType[*upgrade.CRDsError](err)
				assert.True(t, ok, "a *upgrade.CRDsError, got %v", err)
			case tc.wantRefused:
				_, ok := errors.AsType[*upgrade.RefusedError](err)
				assert.True(t, ok, "a *upgrade.RefusedError, got %v", err)
			default:
				require.NoError(t, err)
			}
			cm := &corev1.ConfigMap{}
			err = c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: contract.ReleaseConfigMap}, cm)
			if tc.wantRecord == "" {
				assert.True(t, apierrors.IsNotFound(err), "no record, got %v", err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantRecord, cm.Data[contract.ReleaseKey])
			if tc.cfg.isRelease && !tc.wantRefused && !tc.wantRefusedCRDs {
				// helm uninstall, deleting the Deployment, takes the record away.
				require.Len(t, cm.OwnerReferences, 1)
				assert.Equal(t, types.UID("controller-uid"), cm.OwnerReferences[0].UID)
			}
		})
	}
}
