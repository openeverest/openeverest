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

package chart

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/controller/stamp"
)

// TestCRDStampPolicyOnAnAPIServer installs the chart's admission policy and
// the controller's stamp role on a real API server, then acts as the
// controller's ServiceAccount: the stamp passes, any other change to a core
// CRD is refused, and other identities are not held. It is skipped unless
// KUBEBUILDER_ASSETS is set, as make test does.
func TestCRDStampPolicyOnAnAPIServer(t *testing.T) {
	t.Parallel()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is not set: run make test")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "api", "crds")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { _ = env.Stop() })

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()

	namespace := randomName("oe-")
	require.NoError(t, admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}))
	m := render(t, namespace, nil)
	for _, want := range []struct{ kind, name string }{
		{"ValidatingAdmissionPolicy", crdStampPolicy},
		{"ValidatingAdmissionPolicyBinding", crdStampPolicy},
		{"ClusterRole", "openeverest-controller-crd-stamp"},
		{"ClusterRoleBinding", "openeverest-controller-crd-stamp"},
	} {
		found := false
		for _, obj := range m {
			if obj.GetKind() == want.kind && obj.GetName() == want.name {
				require.NoError(t, admin.Create(ctx, obj.DeepCopy()), "%s %s", want.kind, want.name)
				found = true
			}
		}
		require.True(t, found, "the chart renders no %s %s", want.kind, want.name)
	}

	controllerCfg := rest.CopyConfig(cfg)
	controllerCfg.Impersonate = rest.ImpersonationConfig{
		UserName: fmt.Sprintf("system:serviceaccount:%s:openeverest-controller", namespace),
		Groups:   []string{"system:serviceaccounts", "system:serviceaccounts:" + namespace, "system:authenticated"},
	}
	controller, err := client.New(controllerCfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	// patch changes a core CRD as the controller would, with a merge patch.
	patch := func(t *testing.T, c client.Client, name string, change func(*apiextensionsv1.CustomResourceDefinition)) error {
		t.Helper()
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, admin.Get(ctx, client.ObjectKey{Name: name}, crd))
		base := crd.DeepCopy()
		change(crd)
		return c.Patch(ctx, crd, client.MergeFrom(base))
	}
	// extraAnnotation adds an annotation, or changes it if it is there.
	extraAnnotation := func(crd *apiextensionsv1.CustomResourceDefinition) {
		metav1.SetMetaDataAnnotation(&crd.ObjectMeta, "example.com/extra", crd.Annotations["example.com/extra"]+"x")
	}
	// The policy takes effect once the API server has loaded it. Until then
	// the probe may pass: the annotation it adds is removed below. Other
	// identities are not held.
	byPolicy := fmt.Sprintf("ValidatingAdmissionPolicy '%s'", crdStampPolicy)
	var probe error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		probe = patch(t, controller, stamp.InterlockCRD, extraAnnotation)
		if probe != nil && strings.Contains(probe.Error(), byPolicy) {
			break
		}
	}
	require.ErrorContains(t, probe, byPolicy, "the policy never refused an extra annotation")
	require.NoError(t, patch(t, admin, stamp.InterlockCRD, func(crd *apiextensionsv1.CustomResourceDefinition) {
		delete(crd.Annotations, "example.com/extra")
	}))

	refused := func(t *testing.T, err error, message string) {
		t.Helper()
		require.Error(t, err)
		assert.True(t, apierrors.IsForbidden(err) || apierrors.IsInvalid(err), err.Error())
		assert.Contains(t, err.Error(), byPolicy)
		assert.Contains(t, err.Error(), message)
	}

	// A stale stamp of another core, with no live Lease, to take over.
	require.NoError(t, patch(t, admin, stamp.InterlockCRD, func(crd *apiextensionsv1.CustomResourceDefinition) {
		metav1.SetMetaDataAnnotation(&crd.ObjectMeta, contract.SystemNamespaceAnnotation, "gone-system")
	}))

	// The controller's own path, the take-over included, passes.
	names, err := stamp.CoreCRDs()
	require.NoError(t, err)
	require.NoError(t, (&stamp.Stamper{Client: controller, Namespace: namespace, CRDs: names, Log: logr.Discard()}).Run(ctx))
	for _, name := range names {
		crd := &apiextensionsv1.CustomResourceDefinition{}
		require.NoError(t, admin.Get(ctx, client.ObjectKey{Name: name}, crd))
		assert.Equal(t, namespace, crd.Annotations[contract.SystemNamespaceAnnotation], name)
	}

	for _, tc := range []struct {
		name   string
		change func(*apiextensionsv1.CustomResourceDefinition)
		// message is the refusal's.
		message string
	}{
		{"a spec change", func(crd *apiextensionsv1.CustomResourceDefinition) {
			crd.Spec.Names.ShortNames = append(crd.Spec.Names.ShortNames, "oex")
		}, "may not change the spec"},
		{"an extra annotation", extraAnnotation, "may change no annotation"},
		{"a changed annotation", func(crd *apiextensionsv1.CustomResourceDefinition) {
			metav1.SetMetaDataAnnotation(&crd.ObjectMeta, contract.VersionAnnotation, "0.0.1")
		}, "may change no annotation"},
		{"a removed annotation", func(crd *apiextensionsv1.CustomResourceDefinition) {
			delete(crd.Annotations, contract.VersionAnnotation)
		}, "may change no annotation"},
		{"a label", func(crd *apiextensionsv1.CustomResourceDefinition) {
			metav1.SetMetaDataLabel(&crd.ObjectMeta, "example.com/extra", "x")
		}, "may not change the labels"},
		{"a finalizer", func(crd *apiextensionsv1.CustomResourceDefinition) {
			crd.Finalizers = append(crd.Finalizers, "example.com/extra")
		}, "may not change the labels"},
		{"an owner reference", func(crd *apiextensionsv1.CustomResourceDefinition) {
			crd.OwnerReferences = append(crd.OwnerReferences, metav1.OwnerReference{
				APIVersion: "v1", Kind: "Namespace", Name: namespace, UID: "00000000-0000-0000-0000-000000000000",
			})
		}, "may not change the labels"},
		{"the stamp naming another namespace", func(crd *apiextensionsv1.CustomResourceDefinition) {
			metav1.SetMetaDataAnnotation(&crd.ObjectMeta, contract.SystemNamespaceAnnotation, "elsewhere")
		}, "only to " + namespace},
		{"the stamp removed", func(crd *apiextensionsv1.CustomResourceDefinition) {
			delete(crd.Annotations, contract.SystemNamespaceAnnotation)
		}, "only to " + namespace},
	} {
		t.Run("the controller is refused "+tc.name, func(t *testing.T) {
			t.Parallel()
			refused(t, patch(t, controller, stamp.InterlockCRD, tc.change), tc.message)
		})
	}
}
