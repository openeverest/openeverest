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

package utils

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/version"
)

// coreDeployments returns the controller's Deployment, with the version
// label when label is set, and the server's, with an image tagged tag
// when it is set.
func coreDeployments(label, tag string) []client.Object {
	controller := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openeverest-controller", Namespace: "openeverest-system"}}
	if label != "" {
		controller.Labels = map[string]string{"app.kubernetes.io/version": label}
	}
	objs := []client.Object{controller}
	if tag != "" {
		objs = append(objs, &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "openeverest-server", Namespace: "openeverest-system", CreationTimestamp: metav1.Now()},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "server", Image: "ghcr.io/openeverest/openeverest:" + tag}},
			}}},
		})
	}
	return objs
}

func newConnector(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) kubernetes.KubernetesConnector {
	t.Helper()
	c := fake.NewClientBuilder().WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
	return kubernetes.NewEmpty(zap.NewNop().Sugar(), "openeverest-system").WithKubernetesClient(c)
}

func TestServerVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		objs []client.Object
		want string
	}{
		{name: "the chart's appVersion", objs: coreDeployments("2.0.0", "2.0.1"), want: "v2.0.0"},
		{name: "without the label: the server's image", objs: coreDeployments("", "2.0.1"), want: "v2.0.1"},
		{name: "neither", want: NotInstalled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ServerVersion(t.Context(), newConnector(t, interceptor.Funcs{}, tt.objs...))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

//nolint:paralleltest // it sets the build's version and range.
func TestCheckServer(t *testing.T) {
	forbidden := interceptor.Funcs{Get: func(_ context.Context, _ client.WithWatch, key client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
		return k8serrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, key.Name, errors.New("no"))
	}}
	failing := interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
		return errors.New("connection refused")
	}}

	tests := []struct {
		name       string
		cliVersion string
		objs       []client.Object
		funcs      interceptor.Funcs
		access     Access
		wantErr    string
		wantNotice string
	}{
		{name: "writes to a supported server", cliVersion: "v2.0.0", objs: coreDeployments("2.1.0", ""), access: Writes},
		{
			name: "writes to a server outside the range", cliVersion: "v2.0.0", objs: coreDeployments("2.3.0", ""), access: Writes,
			wantErr: "This command writes what OpenEverest in namespace openeverest-system reads, so it runs only against a server this CLI supports: " +
				"openeverest 2.0.0 supports OpenEverest servers 2.0 to 2.1; this server runs 2.3.0. Install an openeverest that supports 2.3: " + skew.InstallURL,
		},
		{
			name: "writes to a server of an unknown version", cliVersion: "v2.0.0", objs: coreDeployments("", ""), access: Writes,
			wantErr: "its version, [NOT INSTALLED], can't be compared with the servers this CLI supports, 2.0 to 2.1. Install the openeverest of the server's version: " + skew.InstallURL,
		},
		{
			name: "writes to a development server", cliVersion: "v2.0.0", objs: coreDeployments("0.0.0-abc1234", ""), access: Writes,
			wantErr: "its version, v0.0.0-abc1234, can't be compared",
		},
		{
			name: "writes without the permission to read the version", cliVersion: "v2.0.0", funcs: forbidden, access: Writes,
			wantErr: "This command writes what OpenEverest in namespace openeverest-system reads, so it runs only against a server this CLI supports: " +
				"it can't read Deployment openeverest-system/openeverest-server: forbidden. The CLI needs get on deployments in namespace " +
				"openeverest-system to check the server's version before writing: grant it to your kubeconfig's user with a Role and " +
				"RoleBinding in openeverest-system ('kubectl auth can-i get deployments -n openeverest-system' checks it), or run the " +
				"command with a kubeconfig that has it.",
		},
		{
			name: "writes when the version read fails", cliVersion: "v2.0.0", funcs: failing, access: Writes,
			wantErr: "its version can't be read: connection refused. Install the openeverest of the server's version: " + skew.InstallURL,
		},
		{name: "a development build writes to any server", cliVersion: "v0.0.0-abc1234", objs: coreDeployments("2.3.0", ""), access: Writes},
		{name: "a build without a version writes to any server", objs: coreDeployments("", ""), access: Writes},
		{name: "reads a supported server", cliVersion: "v2.0.0", objs: coreDeployments("2.0.0", "")},
		{name: "reads a server outside the range: a notice", cliVersion: "v2.0.0", objs: coreDeployments("2.3.0", ""), wantNotice: "this server runs 2.3.0"},
		{name: "reads a server of an unknown version", cliVersion: "v2.0.0", objs: coreDeployments("", "")},
		{name: "reads without reading the version", cliVersion: "v2.0.0", funcs: forbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setGlobal(t, &version.Version, tt.cliVersion)
			setGlobal(t, &skew.Lowest, "2.0")
			setGlobal(t, &skew.Highest, "2.1")
			if tt.cliVersion == "" || tt.cliVersion == "v0.0.0-abc1234" {
				// A development build sets no range.
				setGlobal(t, &skew.Lowest, "")
				setGlobal(t, &skew.Highest, "")
			}

			var w bytes.Buffer
			err := CheckServer(t.Context(), zap.NewNop().Sugar(), newConnector(t, tt.funcs, tt.objs...), tt.access, &w)
			if tt.wantErr != "" {
				skewErr, ok := errors.AsType[*SkewError](err)
				require.True(t, ok, "a *SkewError, got %v", err)
				assert.Equal(t, "openeverest-system", skewErr.Namespace)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Empty(t, w.String())
				return
			}
			require.NoError(t, err)
			if tt.wantNotice == "" {
				assert.Empty(t, w.String())
			} else {
				assert.Contains(t, w.String(), tt.wantNotice)
			}
		})
	}
}

// setGlobal sets *p to v until the test ends.
func setGlobal(t *testing.T, p *string, v string) {
	t.Helper()
	orig := *p
	*p = v
	t.Cleanup(func() { *p = orig })
}
