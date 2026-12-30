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

package serverservice

import (
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	chart "github.com/openeverest/openeverest/v2/charts/openeverest"
	"github.com/openeverest/openeverest/v2/internal/common"
)

const namespace = "everest-system"

// v1Service is the Service of v1's server, as openeverest-v1-to-v2 keeps
// it: a LoadBalancer with v1's selector, marked unless unmarked.
func v1Service(name string, marked bool) *corev1.Service {
	labels := map[string]string{"app.kubernetes.io/name": "everest-server"}
	if marked {
		labels[common.ServerServiceLabel] = common.ServerServiceValue
	}
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: namespace, UID: "uid-" + types.UID(name), Labels: labels,
			Annotations: map[string]string{"service.beta.kubernetes.io/aws-load-balancer-type": "nlb"},
		},
		Spec: corev1.ServiceSpec{
			Type:           corev1.ServiceTypeLoadBalancer,
			ClusterIP:      "10.0.0.7",
			LoadBalancerIP: "203.0.113.7",
			Selector:       map[string]string{"app.kubernetes.io/name": "everest-server"},
			Ports: []corev1.ServicePort{
				{Name: "https", Port: 443, TargetPort: intstr.FromString("https"), NodePort: 30443, Protocol: corev1.ProtocolTCP},
			},
		},
	}
}

func TestReconcile(t *testing.T) {
	t.Parallel()
	c := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).
		WithObjects(v1Service("everest", true), v1Service("other", false)).Build()
	r := &Reconciler{Client: c, Namespace: namespace}

	for _, name := range []string{"everest", "other", "missing"} {
		_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}})
		require.NoError(t, err, name)
	}

	got := &corev1.Service{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: "everest"}, got))
	assert.Equal(t, common.ServerSelectorLabels(), got.Spec.Selector)
	assert.Equal(t, intstr.FromInt32(common.ServerPort), got.Spec.Ports[0].TargetPort)
	want := v1Service("everest", true)
	assert.Equal(t, want.UID, got.UID)
	assert.Equal(t, want.Spec.Type, got.Spec.Type, "its type is the user's")
	assert.Equal(t, want.Spec.ClusterIP, got.Spec.ClusterIP)
	assert.Equal(t, want.Spec.LoadBalancerIP, got.Spec.LoadBalancerIP)
	assert.Equal(t, want.Spec.Ports[0].Port, got.Spec.Ports[0].Port)
	assert.Equal(t, want.Spec.Ports[0].NodePort, got.Spec.Ports[0].NodePort)
	assert.Equal(t, want.Annotations, got.Annotations, "its annotations are the user's")
	assert.Empty(t, got.OwnerReferences)

	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: "other"}, got))
	assert.Equal(t, v1Service("other", false).Spec, got.Spec, "a Service without the label is left alone")

	// Another namespace is never core's.
	other := &Reconciler{Client: c, Namespace: "openeverest-system"}
	_, err := other.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: "everest"}})
	require.NoError(t, err)
}

func TestPointedLeavesAnExternalName(t *testing.T) {
	t.Parallel()
	svc := v1Service("everest", true)
	svc.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "example.com"}
	assert.Equal(t, svc, Pointed(svc))
}

// TestServerIsTheCharts fails when the core chart's server pods aren't
// what common.ServerSelectorLabels and common.ServerPort say: the
// Service the controller keeps would select no pod, or the wrong port.
func TestServerIsTheCharts(t *testing.T) {
	t.Parallel()
	helpers, err := fs.ReadFile(chart.Chart, "templates/_helpers.tpl")
	require.NoError(t, err)
	_, def, ok := strings.Cut(string(helpers), `{{- define "openeverest.selectorLabels" -}}`+"\n")
	require.True(t, ok, "the chart has no openeverest.selectorLabels")
	def, _, _ = strings.Cut(def, "{{- end }}")
	selector := make(map[string]string)
	for line := range strings.Lines(strings.ReplaceAll(def, "{{ . }}", "server")) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ": ")
		require.True(t, ok, line)
		selector[k] = v
	}
	assert.Equal(t, common.ServerSelectorLabels(), selector)

	service, err := fs.ReadFile(chart.Chart, "templates/openeverest-server/service.yaml")
	require.NoError(t, err)
	assert.Contains(t, string(service), `{{- include "openeverest.selectorLabels" "server" | nindent 4 }}`)
	deployment, err := fs.ReadFile(chart.Chart, "templates/openeverest-server/deployment.yaml")
	require.NoError(t, err)
	assert.Contains(t, string(deployment), fmt.Sprintf("{{- $port := %d }}", common.ServerPort))
}
