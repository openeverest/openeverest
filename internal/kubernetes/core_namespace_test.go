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

package kubernetes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/api/v2/contract"
)

func TestCoreNamespace(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, apiextv1.AddToScheme(scheme))
	crd := func(annotations map[string]string) ctrlclient.Object {
		return &apiextv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: coreStampCRD, Annotations: annotations}}
	}

	for _, tc := range []struct {
		name    string
		objects []ctrlclient.Object
		want    string
		wantErr string
	}{
		{
			name:    "a stamped CRD",
			objects: []ctrlclient.Object{crd(map[string]string{contract.SystemNamespaceAnnotation: "oe-elsewhere"})},
			want:    "oe-elsewhere",
		},
		{
			name:    "a CRD no controller stamped",
			objects: []ctrlclient.Object{crd(nil)},
			wantErr: "is the controller running?",
		},
		{
			name:    "no CRD",
			wantErr: "OpenEverest is not installed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objects...).Build()

			got, err := coreNamespace(context.Background(), c)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
