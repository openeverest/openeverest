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

// Package chart tests what the openeverest chart renders, in a random
// namespace and with random names, so that nothing in it depends on the
// defaults.
package chart

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/controller/stamp"
)

// chartDir is the chart, from this directory.
const chartDir = "../../charts/openeverest"

// crdStampPolicy names the admission policy, and its binding, that hold the
// controller's patch on the core CRDs to the stamp.
const crdStampPolicy = "crd-stamp.openeverest.io"

// randomName returns prefix and six random lowercase letters.
func randomName(prefix string) string {
	b := []byte(prefix)
	for range 6 {
		b = append(b, byte('a'+rand.IntN(26))) //nolint:gosec // names, not secrets
	}
	return string(b)
}

// manifests are the objects a render produced.
type manifests []*unstructured.Unstructured

// render renders the chart as release openeverest in namespace, with the
// values set (dotted paths), and returns its objects. The dependencies
// that helm dependency build downloads are rendered only if they were.
func render(t *testing.T, namespace string, set map[string]any) manifests {
	t.Helper()
	chrt, err := loader.Load(chartDir)
	require.NoError(t, err)
	values := map[string]any{}
	for path, value := range set {
		setPath(values, strings.Split(path, "."), value)
	}
	require.NoError(t, chartutil.ProcessDependenciesWithMerge(chrt, values))
	renderValues, err := chartutil.ToRenderValues(chrt, values,
		chartutil.ReleaseOptions{Name: "openeverest", Namespace: namespace, Revision: 1, IsInstall: true},
		chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(chrt, renderValues)
	require.NoError(t, err)

	var objects manifests
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !strings.HasSuffix(name, ".yaml") {
			continue
		}
		decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(files[name]), 4096)
		for {
			obj := map[string]any{}
			err := decoder.Decode(&obj)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err, name)
			if len(obj) == 0 {
				continue
			}
			objects = append(objects, &unstructured.Unstructured{Object: obj})
		}
	}
	return objects
}

func setPath(values map[string]any, path []string, value any) {
	if len(path) == 1 {
		values[path[0]] = value
		return
	}
	next, ok := values[path[0]].(map[string]any)
	if !ok {
		next = map[string]any{}
		values[path[0]] = next
	}
	setPath(next, path[1:], value)
}

// all returns the objects of kind, converted to T.
func all[T any](t *testing.T, m manifests, kind string) []*T {
	t.Helper()
	var out []*T
	for _, obj := range m {
		if obj.GetKind() != kind {
			continue
		}
		typed := new(T)
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, typed), "%s %s", kind, obj.GetName())
		out = append(out, typed)
	}
	return out
}

// one returns the object of kind named name.
func one[T any](t *testing.T, m manifests, kind, name string) *T {
	t.Helper()
	for _, obj := range m {
		if obj.GetKind() == kind && obj.GetName() == name {
			typed := new(T)
			require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, typed))
			return typed
		}
	}
	require.FailNow(t, fmt.Sprintf("the chart renders no %s %s", kind, name))
	return nil
}

func env(t *testing.T, container corev1.Container, name string) corev1.EnvVar {
	t.Helper()
	for _, e := range container.Env {
		if e.Name == name {
			return e
		}
	}
	require.FailNow(t, fmt.Sprintf("container %s sets no %s", container.Name, name))
	return corev1.EnvVar{}
}

// openeverest-info publishes the API server's in-cluster URL: it must reach
// the Service the chart renders, by its name, namespace, port and scheme.
func TestInfoServerURLMatchesTheService(t *testing.T) {
	t.Parallel()

	for _, tls := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%t", tls), func(t *testing.T) {
			t.Parallel()
			namespace, service, port := randomName("oe-"), randomName("api-"), 1024+rand.IntN(60000) //nolint:gosec // a test port
			m := render(t, namespace, map[string]any{
				"server.service.name": service,
				"server.service.port": port,
				"server.tls.enabled":  tls,
			})

			svc := one[corev1.Service](t, m, "Service", service)
			require.Equal(t, namespace, svc.Namespace)
			require.Len(t, svc.Spec.Ports, 1)
			want := fmt.Sprintf("http://%s.%s.svc:%d", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port)
			if tls {
				require.Equal(t, int32(443), svc.Spec.Ports[0].Port)
				want = fmt.Sprintf("https://%s.%s.svc", svc.Name, svc.Namespace)
			}

			info := one[corev1.ConfigMap](t, m, "ConfigMap", contract.InfoConfigMap)
			assert.Equal(t, namespace, info.Namespace)
			assert.Equal(t, map[string]string{contract.InfoServerURLKey: want}, info.Data)
		})
	}
}

// The controller learns its namespace from the downward API, and nothing
// about the API server: the chart publishes the URL, not the controller.
func TestControllerEnv(t *testing.T) {
	t.Parallel()
	m := render(t, randomName("oe-"), nil)

	controller := one[appsv1.Deployment](t, m, "Deployment", "openeverest-controller")
	container := controller.Spec.Template.Spec.Containers[0]
	podNamespace := env(t, container, "POD_NAMESPACE")
	require.NotNil(t, podNamespace.ValueFrom)
	require.NotNil(t, podNamespace.ValueFrom.FieldRef)
	assert.Equal(t, "metadata.namespace", podNamespace.ValueFrom.FieldRef.FieldPath)
	for _, e := range container.Env {
		assert.NotEqual(t, contract.URLEnv, e.Name)
	}
}

// Every authenticated identity may get openeverest-info, and nothing else,
// in core's namespace only.
func TestInfoRBAC(t *testing.T) {
	t.Parallel()
	namespace := randomName("oe-")
	m := render(t, namespace, nil)

	role := one[rbacv1.Role](t, m, "Role", "openeverest-info-reader")
	assert.Equal(t, namespace, role.Namespace)
	assert.Equal(t, []rbacv1.PolicyRule{{
		APIGroups:     []string{""},
		Resources:     []string{"configmaps"},
		ResourceNames: []string{contract.InfoConfigMap},
		Verbs:         []string{"get"},
	}}, role.Rules)

	binding := one[rbacv1.RoleBinding](t, m, "RoleBinding", "openeverest-info-reader")
	assert.Equal(t, namespace, binding.Namespace)
	assert.Equal(t, rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name}, binding.RoleRef)
	assert.Equal(t, []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "system:authenticated"}}, binding.Subjects)
}

// The admission policy that holds the controller's patch on the core CRDs to
// the stamp matches the controller's ServiceAccount, in the namespace of the
// release, and updates of exactly the core CRDs, and is bound to deny.
func TestCRDStampPolicy(t *testing.T) {
	t.Parallel()
	namespace := randomName("oe-")
	m := render(t, namespace, nil)
	coreCRDs, err := stamp.CoreCRDs()
	require.NoError(t, err)

	controller := one[appsv1.Deployment](t, m, "Deployment", "openeverest-controller")
	username := fmt.Sprintf("system:serviceaccount:%s:%s", controller.Namespace, controller.Spec.Template.Spec.ServiceAccountName)
	require.Equal(t, namespace, controller.Namespace)

	policy := one[admissionregistrationv1.ValidatingAdmissionPolicy](t, m, "ValidatingAdmissionPolicy", crdStampPolicy)
	require.NotNil(t, policy.Spec.FailurePolicy)
	assert.Equal(t, admissionregistrationv1.Fail, *policy.Spec.FailurePolicy)
	require.NotNil(t, policy.Spec.MatchConstraints)
	assert.Equal(t, []admissionregistrationv1.NamedRuleWithOperations{{
		ResourceNames: coreCRDs,
		RuleWithOperations: admissionregistrationv1.RuleWithOperations{
			Operations: []admissionregistrationv1.OperationType{admissionregistrationv1.Update},
			Rule: admissionregistrationv1.Rule{
				APIGroups:   []string{"apiextensions.k8s.io"},
				APIVersions: []string{"*"},
				Resources:   []string{"customresourcedefinitions"},
			},
		},
	}}, policy.Spec.MatchConstraints.ResourceRules)
	assert.Equal(t, []admissionregistrationv1.MatchCondition{{
		Name:       "controller",
		Expression: fmt.Sprintf("request.userInfo.username == '%s'", username),
	}}, policy.Spec.MatchConditions)

	binding := one[admissionregistrationv1.ValidatingAdmissionPolicyBinding](t, m, "ValidatingAdmissionPolicyBinding", crdStampPolicy)
	assert.Equal(t, policy.Name, binding.Spec.PolicyName)
	assert.Equal(t, []admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny}, binding.Spec.ValidationActions)
	assert.Nil(t, binding.Spec.MatchResources, "the binding applies the policy everywhere it matches")
}

// The controller may stamp the core CRDs and read another core's Lease, by
// name, and nothing else on CRDs or Leases cluster-wide.
func TestControllerStampRBAC(t *testing.T) {
	t.Parallel()
	namespace := randomName("oe-")
	m := render(t, namespace, nil)
	coreCRDs, err := stamp.CoreCRDs()
	require.NoError(t, err)

	role := one[rbacv1.ClusterRole](t, m, "ClusterRole", "openeverest-controller-crd-stamp")
	assert.Equal(t, []rbacv1.PolicyRule{
		{
			APIGroups:     []string{"apiextensions.k8s.io"},
			Resources:     []string{"customresourcedefinitions"},
			ResourceNames: coreCRDs,
			Verbs:         []string{"get", "patch"},
		},
		{
			APIGroups:     []string{"coordination.k8s.io"},
			Resources:     []string{"leases"},
			ResourceNames: []string{stamp.LeaderElectionID},
			Verbs:         []string{"get"},
		},
	}, role.Rules)

	controller := rbacv1.Subject{Kind: "ServiceAccount", Name: "openeverest-controller", Namespace: namespace}
	roles := map[string]*rbacv1.ClusterRole{}
	for _, r := range all[rbacv1.ClusterRole](t, m, "ClusterRole") {
		roles[r.Name] = r
	}
	var bound []string
	for _, binding := range all[rbacv1.ClusterRoleBinding](t, m, "ClusterRoleBinding") {
		if !slices.Contains(binding.Subjects, controller) {
			continue
		}
		bound = append(bound, binding.RoleRef.Name)
		if binding.RoleRef.Name == role.Name {
			continue
		}
		r, ok := roles[binding.RoleRef.Name]
		require.True(t, ok, "the chart binds the controller to %s, which it does not render", binding.RoleRef.Name)
		for _, rule := range r.Rules {
			// The startup check reads the core CRDs by name; only the
			// crd-stamp role, which the admission policy holds, may change
			// them.
			if slices.Contains(rule.Resources, "customresourcedefinitions") {
				assert.Equal(t, []string{"get"}, rule.Verbs, r.Name)
				assert.NotEmpty(t, rule.ResourceNames, r.Name)
			}
			assert.NotContains(t, rule.Resources, "leases", r.Name)
			assert.NotContains(t, rule.Resources, "*", r.Name)
			// The controller must not rewrite the policy that holds it.
			if slices.Contains(rule.Resources, "validatingadmissionpolicies") ||
				slices.Contains(rule.Resources, "validatingadmissionpolicybindings") {
				assert.NotEmpty(t, rule.ResourceNames, r.Name)
				assert.NotContains(t, rule.ResourceNames, crdStampPolicy, r.Name)
			}
		}
	}
	assert.Contains(t, bound, role.Name)
}
