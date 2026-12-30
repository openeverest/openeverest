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

package oidc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

func TestCheckManaged(t *testing.T) {
	t.Parallel()

	const ns = "openeverest-system"
	settings := func(labels, annotations map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Name: "openeverest-settings", Namespace: ns, Labels: labels, Annotations: annotations,
		}}
	}
	server := func(labels, annotations map[string]string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: "openeverest-server", Namespace: ns, Labels: labels, Annotations: annotations,
		}}
	}
	// What Helm sets on what it installs, and the chart on every object.
	helmLabels := map[string]string{"app.kubernetes.io/instance": "openeverest", "app.kubernetes.io/managed-by": "Helm", "helm.sh/chart": "openeverest-2.0.0"}
	helmAnnotations := map[string]string{"meta.helm.sh/release-name": "openeverest", "meta.helm.sh/release-namespace": ns}

	// What helm template renders, applied with kubectl apply: the chart's
	// labels, without the annotations Helm adds as it installs.
	templateLabels := map[string]string{"app.kubernetes.io/instance": "openeverest", "app.kubernetes.io/managed-by": "Helm", "helm.sh/chart": "openeverest-2.0.0"}

	tests := []struct {
		name    string
		objects []client.Object
		want    *ManagedError
		// warning is what the warning says, when there is one.
		warning string
	}{
		{name: "nothing there yet"},
		{name: "created by OpenEverest, installed by Helm", objects: []client.Object{settings(nil, nil), server(helmLabels, helmAnnotations)}},
		{
			name: "rendered by the chart from server.oidc",
			objects: []client.Object{
				settings(helmLabels, map[string]string{"helm.sh/resource-policy": "keep", "argocd.argoproj.io/sync-options": "Prune=false"}),
				server(helmLabels, helmAnnotations),
			},
			want: &ManagedError{Object: "ConfigMap openeverest-settings"},
		},
		{
			name:    "the ConfigMap applied by Argo CD",
			objects: []client.Object{settings(nil, map[string]string{"argocd.argoproj.io/tracking-id": "oe:/ConfigMap:openeverest-system/openeverest-settings"})},
			want: &ManagedError{Object: "ConfigMap openeverest-settings", GitOps: &gitops.Controller{
				Manager: gitops.ArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id",
			}},
		},
		{
			name:    "the ConfigMap applied by Flux",
			objects: []client.Object{settings(map[string]string{"kustomize.toolkit.fluxcd.io/name": "oe"}, nil)},
			want: &ManagedError{Object: "ConfigMap openeverest-settings", GitOps: &gitops.Controller{
				Manager: gitops.Flux, Mark: "label kustomize.toolkit.fluxcd.io/name",
			}},
		},
		{
			name: "the server applied by Argo CD's annotation",
			objects: []client.Object{
				settings(nil, nil),
				server(map[string]string{"helm.sh/chart": "openeverest-2.0.0"}, map[string]string{"argocd.argoproj.io/tracking-id": "oe:apps/Deployment:openeverest-system/openeverest-server"}),
			},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.ArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id",
			}},
		},
		{
			name:    "the server applied by Argo CD's instance label",
			objects: []client.Object{server(map[string]string{"argocd.argoproj.io/instance": "oe"}, nil)},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.ArgoCD, Mark: "label argocd.argoproj.io/instance",
			}},
		},
		{
			name: "the server applied by Argo CD with server-side apply",
			objects: []client.Object{settings(nil, nil), managedBy(server(map[string]string{"app.kubernetes.io/instance": "openeverest"}, nil),
				"argocd-controller", metav1.ManagedFieldsOperationApply)},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.ArgoCD, Mark: "field manager argocd-controller",
			}},
		},
		{
			name:    "the server applied by Flux's kustomize-controller as field manager",
			objects: []client.Object{managedBy(server(nil, nil), "kustomize-controller", metav1.ManagedFieldsOperationApply)},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.Flux, Mark: "field manager kustomize-controller",
			}},
		},
		{
			name:    "the ConfigMap written by Flux's helm-controller as field manager",
			objects: []client.Object{managedBy(settings(nil, nil), "helm-controller", metav1.ManagedFieldsOperationUpdate)},
			want: &ManagedError{Object: "ConfigMap openeverest-settings", GitOps: &gitops.Controller{
				Manager: gitops.Flux, Mark: "field manager helm-controller",
			}},
		},
		{
			name: "the tracking label, applied with kubectl apply --server-side: a warning",
			objects: []client.Object{managedBy(server(map[string]string{"app.kubernetes.io/instance": "openeverest"}, nil),
				"kubectl", metav1.ManagedFieldsOperationApply)},
			warning: "Warning: Deployment openeverest-server has the label app.kubernetes.io/instance=openeverest and isn't from a Helm release",
		},
		{
			name:    "a Helm install, written by helm",
			objects: []client.Object{managedBy(settings(nil, nil), "helm", metav1.ManagedFieldsOperationUpdate), managedBy(server(helmLabels, helmAnnotations), "helm", metav1.ManagedFieldsOperationUpdate)},
		},
		{
			name:    "the server with Argo CD's default tracking label: a warning",
			objects: []client.Object{settings(nil, nil), server(map[string]string{"app.kubernetes.io/instance": "openeverest"}, nil)},
			warning: "Warning: Deployment openeverest-server has the label app.kubernetes.io/instance=openeverest and isn't from a Helm release: " +
				"Argo CD tracks what it applies with this label by default, so a GitOps tool may manage it and revert this change. " +
				"If one does, set server.oidc in the chart's values instead: 'openeverest settings oidc configure --print-values' prints them for the same flags.\n",
		},
		{
			name:    "the server applied from helm template's output: a warning",
			objects: []client.Object{server(templateLabels, nil)},
			warning: "Warning: Deployment openeverest-server has the label app.kubernetes.io/instance=openeverest and isn't from a Helm release",
		},
		{
			name:    "the ConfigMap with the tracking label: a warning",
			objects: []client.Object{settings(map[string]string{"app.kubernetes.io/instance": "oe"}, nil), server(helmLabels, helmAnnotations)},
			warning: "Warning: ConfigMap openeverest-settings has the label app.kubernetes.io/instance=oe",
		},
		{
			name: "a mark on the server wins over the tracking label on the ConfigMap",
			objects: []client.Object{
				settings(map[string]string{"app.kubernetes.io/instance": "oe"}, nil),
				server(map[string]string{"kustomize.toolkit.fluxcd.io/name": "oe"}, nil),
			},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.Flux, Mark: "label kustomize.toolkit.fluxcd.io/name",
			}},
		},
		{
			name: "Argo CD annotations charts set are no mark",
			objects: []client.Object{
				settings(nil, map[string]string{"argocd.argoproj.io/sync-options": "Prune=false"}),
				server(helmLabels, map[string]string{"meta.helm.sh/release-name": "openeverest", "argocd.argoproj.io/sync-wave": "1"}),
			},
		},
		{
			name:    "the server installed by Flux's helm-controller",
			objects: []client.Object{server(map[string]string{"helm.toolkit.fluxcd.io/name": "oe"}, helmAnnotations)},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.Flux, Mark: "label helm.toolkit.fluxcd.io/name",
			}},
		},
		{
			name:    "the server deployed by Rancher Fleet",
			objects: []client.Object{server(nil, map[string]string{"objectset.rio.cattle.io/id": "default-oe"})},
			want: &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{
				Manager: gitops.Fleet, Mark: "annotation objectset.rio.cattle.io/id",
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// The API server returns managedFields; the fake client only
			// when asked.
			c := fake.NewClientBuilder().WithReturnManagedFields().WithObjects(tt.objects...).Build()
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), ns).WithKubernetesClient(c)
			var w bytes.Buffer
			err := CheckManaged(t.Context(), k, &w)
			if tt.want == nil {
				require.NoError(t, err)
				if tt.warning == "" {
					assert.Empty(t, w.String())
				} else {
					assert.Contains(t, w.String(), tt.warning)
				}
				return
			}
			assert.Empty(t, w.String())
			managed, ok := errors.AsType[*ManagedError](err)
			require.True(t, ok, "a *ManagedError, got %v", err)
			assert.Equal(t, tt.want, managed)
			assert.Contains(t, err.Error(), "--print-values")
		})
	}
}

// managedBy returns obj with an entry of metadata.managedFields written by
// manager with operation.
func managedBy[T client.Object](obj T, manager string, operation metav1.ManagedFieldsOperationType) T {
	obj.SetManagedFields(append(obj.GetManagedFields(), metav1.ManagedFieldsEntry{
		Manager: manager, Operation: operation, APIVersion: "v1", FieldsType: "FieldsV1",
		FieldsV1: metav1.NewFieldsV1(`{"f:metadata":{"f:labels":{}}}`),
	}))
	return obj
}

func TestCheckManaged_ReadFails(t *testing.T) {
	t.Parallel()

	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("connection refused")
		},
	}).Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "openeverest-system").WithKubernetesClient(c)
	require.EqualError(t, CheckManaged(t.Context(), k, io.Discard), "read ConfigMap openeverest-settings: connection refused")
}

func TestManagedErrorMessages(t *testing.T) {
	t.Parallel()

	const advice = "Set server.oidc in the chart's values instead: 'openeverest settings oidc configure --print-values' prints them for the same flags."
	require.EqualError(t, &ManagedError{Object: "ConfigMap openeverest-settings"},
		"The chart renders ConfigMap openeverest-settings from the Helm value server.oidc, so the next upgrade would put the values back. "+advice)
	require.EqualError(t, &ManagedError{Object: "Deployment openeverest-server", GitOps: &gitops.Controller{Manager: gitops.ArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"}},
		"Deployment openeverest-server is applied by Argo CD (annotation argocd.argoproj.io/tracking-id), which would revert a change made in the cluster. "+advice)
}

func TestValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "every flag",
			cfg:  Config{IssuerURL: "https://idp.example.com/realms/oe", ClientID: "123456", Scopes: []string{"openid", "profile", "email", "groups"}},
			want: `server:
  oidc:
    issuerUrl: https://idp.example.com/realms/oe
    clientId: "123456"
    scopes:
      - openid
      - profile
      - email
      - groups
`,
		},
		{
			name: "only openid",
			cfg:  Config{IssuerURL: "https://idp.example.com", ClientID: "oe", Scopes: []string{"openid"}},
			want: "server:\n  oidc:\n    issuerUrl: https://idp.example.com\n    clientId: oe\n    scopes:\n      - openid\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Values(tt.cfg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

// TestValuesMatchTheChart checks that the chart's values schema accepts
// every key Values prints under server.oidc.
func TestValuesMatchTheChart(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../../charts/openeverest/values.schema.json")
	require.NoError(t, err)
	var schema struct {
		Properties struct {
			Server struct {
				Properties struct {
					OIDC struct {
						Properties map[string]any `json:"properties"`
					} `json:"oidc"`
				} `json:"properties"`
			} `json:"server"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(raw, &schema))
	accepted := schema.Properties.Server.Properties.OIDC.Properties
	require.NotEmpty(t, accepted)

	out, err := Values(Config{IssuerURL: "https://idp.example.com", ClientID: "oe", Scopes: []string{"openid"}})
	require.NoError(t, err)
	var values struct {
		Server struct {
			OIDC map[string]any `yaml:"oidc"`
		} `yaml:"server"`
	}
	require.NoError(t, yaml.Unmarshal(out, &values))
	require.Len(t, values.Server.OIDC, 3)
	for key := range values.Server.OIDC {
		assert.Contains(t, accepted, key)
	}
}
