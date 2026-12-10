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

package bootstrap_test

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/managedfields"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/controller/bootstrap"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
)

const namespace = "everest-system"

const (
	controllerServiceAccount = "everest-controller-manager"
	apiServerServiceAccount  = "everest-admin"
)

func newFakeClient(t *testing.T, objs ...client.Object) client.Client { //nolint:ireturn // the fake is used through the client interface
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, backupv1alpha1.AddToScheme(scheme))
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithTypeConverters(managedfields.NewDeducedTypeConverter()).
		WithObjects(objs...).
		Build()
}

func TestRunCreatesMissingDefaults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := newFakeClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, UID: "ns-uid"}})

	b := &bootstrap.Bootstrap{
		Client:                   c,
		Namespace:                namespace,
		ControllerServiceAccount: controllerServiceAccount,
		APIServerServiceAccount:  apiServerServiceAccount,
		ApplyBuiltinManifests:    true,
		SecretProtection:         true,
	}
	require.NoError(t, b.Run(ctx))

	jwt := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestJWTSecretName}, jwt))
	block, _ := pem.Decode(jwt.Data["id_rsa"])
	require.NotNil(t, block, "id_rsa holds no PEM block")
	_, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	require.NoError(t, err, "the API server reads a PKCS #1 RSA key")

	// The API server and everestctl read the account through the accounts
	// client: the admin can log in, and its password is still the initial,
	// plain-text one.
	accounts := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c).Accounts()
	admin, err := accounts.Get(ctx, common.EverestAdminUser)
	require.NoError(t, err)
	assert.True(t, admin.Enabled)
	assert.True(t, admin.HasCapability("login"))
	require.NoError(t, accounts.Verify(ctx, common.EverestAdminUser, admin.PasswordHash))
	secure, err := accounts.IsSecure(ctx, common.EverestAdminUser)
	require.NoError(t, err)
	assert.False(t, secure)

	rbac := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestRBACConfigMapName}, rbac))
	assert.Equal(t, map[string]string{"enabled": "false", "policy.csv": "g, admin, role:admin\n"}, rbac.Data)

	settings := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: common.EverestSettingsConfigMapName}, settings))
	assert.Empty(t, settings.Data)
}

func TestRunNeverChangesExistingDefaults(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	existing := []client.Object{
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestJWTSecretName},
			Data:       map[string][]byte{"id_rsa": []byte("the user's key")},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestAccountsSecretName},
			Data:       map[string][]byte{common.EverestAccountsFileName: []byte("alice: {}\n")},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestRBACConfigMapName},
			Data:       map[string]string{"enabled": "true", "policy.csv": "g, alice, role:admin\n"},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: common.EverestSettingsConfigMapName},
			Data:       map[string]string{"oidc.config": "issuerUrl: https://idp.example.com\n"},
		},
	}
	c := newFakeClient(t, existing...)

	b := &bootstrap.Bootstrap{Client: c, Namespace: namespace}
	require.NoError(t, b.Run(ctx))

	for _, want := range existing {
		got := want.DeepCopyObject().(client.Object) //nolint:forcetypeassert // a copy of a client.Object
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(want), got))
		switch w := want.(type) {
		case *corev1.Secret:
			assert.Equal(t, w.Data, got.(*corev1.Secret).Data, w.Name) //nolint:forcetypeassert // same type as want
		case *corev1.ConfigMap:
			assert.Equal(t, w.Data, got.(*corev1.ConfigMap).Data, w.Name) //nolint:forcetypeassert // same type as want
		}
	}
}

func TestRunAppliesBuiltinManifests(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := newFakeClient(t)

	b := &bootstrap.Bootstrap{
		Client:                   c,
		Namespace:                namespace,
		ControllerServiceAccount: controllerServiceAccount,
		APIServerServiceAccount:  apiServerServiceAccount,
		ApplyBuiltinManifests:    true,
		SecretProtection:         true,
	}
	require.NoError(t, b.Run(ctx))
	// A later start, or a resync, applies the same objects again.
	require.NoError(t, b.Run(ctx))

	policies := &admissionregistrationv1.ValidatingAdmissionPolicyList{}
	require.NoError(t, c.List(ctx, policies))
	names := make(map[string]admissionregistrationv1.ValidatingAdmissionPolicy, len(policies.Items))
	for _, p := range policies.Items {
		names[p.Name] = p
	}
	assert.Len(t, names, 5)
	actor, ok := names["lifecycle-actor-authoring.openeverest.io"]
	require.True(t, ok, "the lifecycle policies are applied")
	require.Len(t, actor.Spec.Validations, 1)
	assert.Contains(t, actor.Spec.Validations[0].Expression, `"system:serviceaccount:everest-system:everest-admin"`,
		"the policy names the API server of this namespace",
	)
	event, ok := names["lifecycle-event-authoring.openeverest.io"]
	require.True(t, ok, "the lifecycle event policy is applied")
	assert.Contains(t, event.Spec.Validations[0].Expression,
		`"system:serviceaccount:everest-system:everest-controller-manager"`,
		"the policy names the authenticated controller ServiceAccount",
	)

	bindings := &admissionregistrationv1.ValidatingAdmissionPolicyBindingList{}
	require.NoError(t, c.List(ctx, bindings))
	assert.Len(t, bindings.Items, len(names))
	for _, binding := range bindings.Items {
		assert.Contains(t, names, binding.Spec.PolicyName, "binding %s names a policy that is not applied", binding.Name)
	}

	s3 := &backupv1alpha1.BackupStorageClass{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "s3"}, s3))
	assert.NotEmpty(t, s3.Annotations["openeverest.io/contract-version"], "the stamped manifest is applied")
}

func TestRunHonorsDisabledSecretProtection(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "secret-in-use.openeverest.io"},
	}
	c := newFakeClient(t, binding)

	b := &bootstrap.Bootstrap{
		Client:                   c,
		Namespace:                namespace,
		ControllerServiceAccount: controllerServiceAccount,
		APIServerServiceAccount:  apiServerServiceAccount,
		ApplyBuiltinManifests:    true,
		SecretProtection:         false,
	}
	require.NoError(t, b.Run(ctx))

	err := c.Get(ctx, client.ObjectKeyFromObject(binding), &admissionregistrationv1.ValidatingAdmissionPolicyBinding{})
	assert.True(t, k8serrors.IsNotFound(err))
	bindings := &admissionregistrationv1.ValidatingAdmissionPolicyBindingList{}
	require.NoError(t, c.List(ctx, bindings))
	assert.Len(t, bindings.Items, 4)
}

func TestRunCanLeaveBuiltinsToInstaller(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := newFakeClient(t)

	b := &bootstrap.Bootstrap{
		Client:                c,
		Namespace:             namespace,
		ApplyBuiltinManifests: false,
	}
	require.NoError(t, b.Run(ctx))

	policies := &admissionregistrationv1.ValidatingAdmissionPolicyList{}
	require.NoError(t, c.List(ctx, policies))
	assert.Empty(t, policies.Items)
	classes := &backupv1alpha1.BackupStorageClassList{}
	require.NoError(t, c.List(ctx, classes))
	assert.Empty(t, classes.Items)
}

func TestRunDoesNotApplyHelmOwnedObjects(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name: "monitoringdestination-in-use.monitoring.openeverest.io",
			Annotations: map[string]string{
				"meta.helm.sh/release-name": "everest",
			},
		},
		Spec: admissionregistrationv1.ValidatingAdmissionPolicySpec{
			FailurePolicy: ptr.To(admissionregistrationv1.Fail),
		},
	}
	c := newFakeClient(t, policy)

	b := &bootstrap.Bootstrap{
		Client:                   c,
		Namespace:                namespace,
		ControllerServiceAccount: controllerServiceAccount,
		APIServerServiceAccount:  apiServerServiceAccount,
		ApplyBuiltinManifests:    true,
		SecretProtection:         true,
	}
	require.NoError(t, b.Run(ctx))

	got := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(policy), got))
	assert.Equal(t, policy.Spec, got.Spec)
	classes := &backupv1alpha1.BackupStorageClassList{}
	require.NoError(t, c.List(ctx, classes))
	assert.Empty(t, classes.Items, "a Helm-owned install remains entirely installer-managed")
}

func TestRBACScopesBootstrapPermissions(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../../config/rbac/role.yaml")
	require.NoError(t, err)
	managerRole := &rbacv1.ClusterRole{}
	require.NoError(t, yaml.Unmarshal(raw, managerRole))
	assert.False(t, ruleAllows(managerRole.Rules, "", "secrets", "create", ""))
	assert.False(t, ruleAllows(managerRole.Rules, "", "configmaps", "create", ""))

	raw, err = os.ReadFile("../../../config/rbac/bootstrap_role.yaml")
	require.NoError(t, err)
	bootstrapRole := &rbacv1.Role{}
	require.NoError(t, yaml.Unmarshal(raw, bootstrapRole))
	assert.True(t, ruleAllows(bootstrapRole.Rules, "", "secrets", "create", ""))
	assert.True(t, ruleAllows(bootstrapRole.Rules, "", "configmaps", "create", ""))

	raw, err = os.ReadFile("../../../config/rbac/builtin_manifests_role.yaml")
	require.NoError(t, err)
	builtinRole := &rbacv1.ClusterRole{}
	require.NoError(t, yaml.Unmarshal(raw, builtinRole))
	resources := map[string]string{
		"ValidatingAdmissionPolicy":        "validatingadmissionpolicies",
		"ValidatingAdmissionPolicyBinding": "validatingadmissionpolicybindings",
		"BackupStorageClass":               "backupstorageclasses",
	}

	objs, err := bootstrap.BuiltinManifests(bootstrap.ManifestOptions{
		Namespace:                namespace,
		ControllerServiceAccount: controllerServiceAccount,
		APIServerServiceAccount:  apiServerServiceAccount,
		SecretProtection:         true,
	})
	require.NoError(t, err)
	for _, u := range objs {
		resource, ok := resources[u.GetKind()]
		require.True(t, ok, "add the resource of kind %s to this test", u.GetKind())
		group := u.GroupVersionKind().Group
		for _, verb := range []string{"create", "get", "patch"} {
			assert.True(t, ruleAllows(builtinRole.Rules, group, resource, verb, u.GetName()),
				"the built-in role does not allow %s on %s %s", verb, resource, u.GetName(),
			)
		}
	}
}

func ruleAllows(rules []rbacv1.PolicyRule, group, resource, verb, name string) bool {
	for _, rule := range rules {
		if slices.Contains(rule.APIGroups, group) &&
			slices.Contains(rule.Resources, resource) &&
			slices.Contains(rule.Verbs, verb) &&
			(len(rule.ResourceNames) == 0 || slices.Contains(rule.ResourceNames, name)) {
			return true
		}
	}
	return false
}
