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

package contract_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// The field manager is recorded in the managedFields of every Instance and
// claimed BackupClass, so a new value would orphan the fields the runtime of
// an existing provider owns.
func TestProviderStatusFieldOwner(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "openeverest-provider/percona-server-mongodb", contract.ProviderStatusFieldOwner("percona-server-mongodb"))
}

func TestIsCoreKey(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		key  string
		want bool
	}{
		{key: "openeverest.io/definition", want: true},
		{key: "core.openeverest.io/instance-cleanup", want: true},
		{key: "backup.openeverest.io/backup-cleanup", want: true},
		{key: "monitoring.openeverest.io/attached-destinations", want: true},
		{key: "extensions.openeverest.io/x", want: true},
		{key: "migration.openeverest.io/repo-slot-map", want: true},
		{key: "percona-postgresql.providers.openeverest.io/repo-slot", want: false},
		{key: "audit.plugins.openeverest.io/x", want: false},
		{key: "evilopeneverest.io/note", want: false},
		{key: "example.com/key", want: false},
		{key: "openeverest.io", want: false},
		{key: "app.kubernetes.io/managed-by", want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, contract.IsCoreKey(tc.key))
		})
	}
}

func TestProviderKeyPrefix(t *testing.T) {
	t.Parallel()
	prefix := contract.ProviderKeyPrefix("percona-postgresql")
	assert.Equal(t, "percona-postgresql.providers.openeverest.io/", prefix)
	assert.False(t, contract.IsCoreKey(prefix+"repo-slot"))
}

// Every finalizer is <group>/<kind>-<purpose>, in a core domain, and none is
// a legacy name.
func TestFinalizersFollowTheNamingRule(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "core.openeverest.io/instance-cleanup", contract.ProviderFinalizer)
	assert.True(t, contract.IsCoreKey(contract.ProviderFinalizer))
	assert.NotContains(t, contract.ProviderFinalizer, contract.LegacyGroup)
}

func TestIsStaleCoreCRD(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name   string
		crd    string
		labels map[string]string
		want   bool
	}{
		{name: "current core CRD", crd: "instances.core.openeverest.io", labels: map[string]string{contract.CoreCRDLabel: "true"}},
		{name: "pre-rename core CRD", crd: "instances.core.openeverest.io", labels: map[string]string{contract.LegacyCRDLabel: "true"}, want: true},
		{
			name: "2.0.0-alpha.1 core CRD", crd: "providers.core.openeverest.io",
			labels: map[string]string{contract.LegacyVersionLabel: "2.0.0-alpha.1"}, want: true,
		},
		{name: "CRD of a group core no longer serves", crd: "plugins.plugin.openeverest.io", labels: map[string]string{contract.LegacyCRDLabel: "true"}, want: true},
		{name: "1.x CRD", crd: "databaseclusters.everest.percona.com", labels: map[string]string{contract.LegacyCRDLabel: "true"}},
		{name: "unlabelled CRD", crd: "instances.core.openeverest.io"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, contract.IsStaleCoreCRD(tc.crd, tc.labels))
		})
	}
}
