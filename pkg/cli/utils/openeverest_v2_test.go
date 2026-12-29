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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/percona/everest/pkg/kubernetes"
)

func TestDetectOpenEverestV2(t *testing.T) {
	t.Parallel()

	forbidden := func(resource string) error {
		return k8serrors.NewForbidden(schema.GroupResource{Resource: resource}, "", nil)
	}
	forbidGet := interceptor.Funcs{
		Get: func(context.Context, ctrlclient.WithWatch, ctrlclient.ObjectKey, ctrlclient.Object, ...ctrlclient.GetOption) error {
			return forbidden("deployments")
		},
	}
	forbidGetAndList := interceptor.Funcs{
		Get: forbidGet.Get,
		List: func(context.Context, ctrlclient.WithWatch, ctrlclient.ObjectList, ...ctrlclient.ListOption) error {
			return forbidden("customresourcedefinitions")
		},
	}

	testCases := []struct {
		name         string
		objects      []ctrlclient.Object
		interceptors *interceptor.Funcs
		want         string
	}{
		{
			name: "v1",
			objects: []ctrlclient.Object{
				getNewDeployment("1.18.0"),
				getCRD("databaseclusters.everest.percona.com", "everest.percona.com", nil),
			},
		},
		{
			name: "nothing installed",
		},
		{
			name:    "server deployment runs 2.x",
			objects: []ctrlclient.Object{getNewDeployment("2.0.0")},
			want:    "2.0.0",
		},
		{
			name: "v2 CRD without a deployment in everest-system",
			objects: []ctrlclient.Object{
				getCRD("instances.core.openeverest.io", "core.openeverest.io", map[string]string{"openeverest.io/version": "2.0.0"}),
			},
			want: "2.0.0",
		},
		{
			name: "v2 CRD next to a v1 deployment",
			objects: []ctrlclient.Object{
				getNewDeployment("1.18.0"),
				getCRD("backups.backup.openeverest.io", "backup.openeverest.io", map[string]string{"openeverest.io/version": "2.0.1"}),
			},
			want: "2.0.1",
		},
		{
			name: "label on a CRD of another group",
			objects: []ctrlclient.Object{
				getCRD("widgets.example.com", "example.com", map[string]string{"openeverest.io/version": "2.0.0"}),
			},
		},
		{
			name: "openeverest.io CRD without the version label",
			objects: []ctrlclient.Object{
				getCRD("plugins.extensions.openeverest.io", "extensions.openeverest.io", nil),
			},
		},
		{
			name:         "deployment forbidden, v2 CRD readable",
			interceptors: &forbidGet,
			objects: []ctrlclient.Object{
				getCRD("instances.core.openeverest.io", "core.openeverest.io", map[string]string{"openeverest.io/version": "2.0.0"}),
			},
			want: "2.0.0",
		},
		{
			name:         "everything forbidden",
			interceptors: &forbidGetAndList,
			objects: []ctrlclient.Object{
				getNewDeployment("2.0.0"),
				getCRD("instances.core.openeverest.io", "core.openeverest.io", map[string]string{"openeverest.io/version": "2.0.0"}),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			builder := fakeclient.NewClientBuilder().
				WithScheme(kubernetes.CreateScheme()).
				WithObjects(tc.objects...)
			if tc.interceptors != nil {
				builder = builder.WithInterceptorFuncs(*tc.interceptors)
			}
			k := kubernetes.NewEmpty(zap.NewNop().Sugar()).WithKubernetesClient(builder.Build())

			got, err := DetectOpenEverestV2(context.Background(), k)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestOpenEverestV2Error(t *testing.T) {
	t.Parallel()

	msg := (&OpenEverestV2Error{Version: "2.0.0"}).Error()
	assert.Contains(t, msg, "OpenEverest 2.0.0")
	assert.Contains(t, msg, "brew install openeverest/tap/openeverest")
	assert.Contains(t, msg, "https://github.com/openeverest/openeverest/releases")
	assert.Contains(t, msg, "https://openeverest.io/docs/current/install/install_cli/")
}

func getCRD(name, group string, labels map[string]string) *apiextv1.CustomResourceDefinition {
	return &apiextv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       apiextv1.CustomResourceDefinitionSpec{Group: group},
	}
}
