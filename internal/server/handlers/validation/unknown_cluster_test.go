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

package validation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	backupv1alpha1 "github.com/openeverest/openeverest/api/v2/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// TestUnknownClusterSkipsClusterReads checks that the validations that read
// the cluster's objects do not run for a cluster this server does not serve:
// they would read main's objects, and answer before RBAC does. The request
// goes on to the next handler instead. The connector is nil here, so a
// validation that read it would panic.
func TestUnknownClusterSkipsClusterReads(t *testing.T) {
	t.Parallel()

	const cluster, ns = "prod", "ns1"
	notFound := handlers.NewClusterNotFound(cluster)
	testCases := []struct {
		desc   string
		method string
		args   int
		call   func(h *validateHandler) error
	}{
		{
			desc: "create backup", method: "CreateBackup", args: 3,
			call: func(h *validateHandler) error {
				_, err := h.CreateBackup(context.Background(), cluster, &backupv1alpha1.Backup{})
				return err
			},
		},
		{
			desc: "create backup import", method: "CreateBackupImport", args: 3,
			call: func(h *validateHandler) error {
				_, err := h.CreateBackupImport(context.Background(), cluster, &backupv1alpha1.BackupImport{})
				return err
			},
		},
		{
			desc: "create restore", method: "CreateRestore", args: 3,
			call: func(h *validateHandler) error {
				_, err := h.CreateRestore(context.Background(), cluster, &backupv1alpha1.Restore{})
				return err
			},
		},
		{
			desc: "create secret", method: "CreateSecret", args: 4,
			call: func(h *validateHandler) error {
				_, err := h.CreateSecret(context.Background(), cluster, ns, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "secret1"}})
				return err
			},
		},
		{
			desc: "patch secret", method: "PatchSecret", args: 5,
			call: func(h *validateHandler) error {
				_, err := h.PatchSecret(context.Background(), cluster, ns, "secret1", []byte(`{"metadata": {"resourceVersion": "1"}, "stringData": {"token": "new"}}`))
				return err
			},
		},
		{
			desc: "create config map", method: "CreateConfigMap", args: 4,
			call: func(h *validateHandler) error {
				_, err := h.CreateConfigMap(context.Background(), cluster, ns, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
					Name: "config1",
					Labels: map[string]string{
						common.OpenEverestDefinitionLabel: "settings",
						common.OpenEverestProviderLabel:   "psmdb",
					},
				}})
				return err
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			next := &handlers.MockHandler{}
			args := make([]any, tc.args)
			for i := range args {
				args[i] = mock.Anything
			}
			next.On(tc.method, args...).Return(nil, notFound)
			h := &validateHandler{log: zap.NewNop().Sugar(), next: next}

			var err error
			require.NotPanics(t, func() { err = tc.call(h) })
			assert.True(t, handlers.IsClusterNotFound(err), "got %v", err)
			next.AssertExpectations(t)
		})
	}
}
