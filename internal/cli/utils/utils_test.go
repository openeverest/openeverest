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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

func TestOpenEverestNamespace(t *testing.T) {
	tests := []struct {
		name     string
		flag     string
		env      string
		wantNS   string
		wantFrom string
	}{
		{name: "the flag wins", flag: "from-flag", env: "from-env", wantNS: "from-flag", wantFrom: "--openeverest-namespace"},
		{name: "then the variable", env: "from-env", wantNS: "from-env", wantFrom: "OPENEVEREST_NAMESPACE"},
		{name: "then the default", wantNS: "openeverest-system", wantFrom: "the default"},
		{name: "blank is unset", flag: " ", env: " ", wantNS: "openeverest-system", wantFrom: "the default"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(contract.NamespaceEnv, tc.env)
			ns, from := OpenEverestNamespace(tc.flag)
			assert.Equal(t, tc.wantNS, ns)
			assert.Equal(t, tc.wantFrom, from)
		})
	}
}

func TestCheckCore(t *testing.T) {
	t.Parallel()

	controller := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "openeverest-controller", Namespace: "openeverest-system"}}
	failGet := func(err error) interceptor.Funcs {
		return interceptor.Funcs{Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return err
		}}
	}
	gr := schema.GroupResource{Group: "apps", Resource: "deployments"}
	tests := []struct {
		name    string
		objects []client.Object
		funcs   interceptor.Funcs
		wantErr string
	}{
		{name: "installed", objects: []client.Object{controller}},
		{
			name:    "not installed",
			wantErr: "OpenEverest isn't installed in namespace openeverest-system (from the default): it has no Deployment openeverest-controller. Set --openeverest-namespace or OPENEVEREST_NAMESPACE to the namespace OpenEverest runs in; installs migrated from v1 run in everest-system",
		},
		{name: "not allowed to look", funcs: failGet(k8serrors.NewForbidden(gr, "openeverest-controller", errors.New("no"))), wantErr: ""},
		{name: "cannot look", funcs: failGet(errors.New("connection refused")), wantErr: "check that OpenEverest runs in namespace openeverest-system: connection refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithObjects(tc.objects...).WithInterceptorFuncs(tc.funcs).Build()
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "openeverest-system").WithKubernetesClient(c)

			err := checkCore(t.Context(), zap.NewNop().Sugar(), k, "the default")
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tc.wantErr)
			if tc.name == "not installed" {
				var notFound *CoreNotFoundError
				require.ErrorAs(t, err, &notFound)
				assert.Equal(t, &CoreNotFoundError{Namespace: "openeverest-system", From: "the default"}, notFound)
			}
		})
	}
}
