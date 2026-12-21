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

package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

func TestGitOpsOf(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		want        *GitOps
	}{
		{name: "nothing"},
		{
			name:        "Argo CD's tracking annotation",
			annotations: map[string]string{"argocd.argoproj.io/tracking-id": "app:/Namespace:everest"},
			want:        &GitOps{Manager: GitOpsArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"},
		},
		{
			name:   "Argo CD's custom tracking label",
			labels: map[string]string{"argocd.argoproj.io/instance": "app"},
			want:   &GitOps{Manager: GitOpsArgoCD, Mark: "label argocd.argoproj.io/instance"},
		},
		{
			name:   "Argo CD's default tracking label",
			labels: map[string]string{"app.kubernetes.io/instance": "dbs"},
			want:   &GitOps{Manager: GitOpsArgoCD, Mark: "label app.kubernetes.io/instance=dbs"},
		},
		{
			name:        "Helm's instance label",
			labels:      map[string]string{"app.kubernetes.io/instance": "everest", "app.kubernetes.io/managed-by": "Helm"},
			annotations: map[string]string{"meta.helm.sh/release-name": "everest"},
		},
		{
			name:   "Flux's Kustomization",
			labels: map[string]string{"kustomize.toolkit.fluxcd.io/name": "dbs", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"},
			want:   &GitOps{Manager: GitOpsFlux, Mark: "label kustomize.toolkit.fluxcd.io/name"},
		},
		{
			name:   "Flux's HelmRelease",
			labels: map[string]string{"helm.toolkit.fluxcd.io/name": "dbs"},
			want:   &GitOps{Manager: GitOpsFlux, Mark: "label helm.toolkit.fluxcd.io/name"},
		},
		{
			name:        "kubectl apply",
			annotations: map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}"},
		},
		{
			name:   "v1's own label",
			labels: map[string]string{DBNamespaceLabel: DBNamespaceLabelValue},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			meta := &metav1.ObjectMeta{Labels: tc.labels, Annotations: tc.annotations}
			assert.Equal(t, tc.want, GitOpsOf(meta))
		})
	}
	assert.Nil(t, GitOpsOf(nil))
}

func TestBackupStorageGCS(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		bs   BackupStorage
		want bool
	}{
		"GCS":             {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://storage.googleapis.com"}, want: true},
		"GCS, upper case": {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://Storage.GoogleAPIs.com/"}, want: true},
		"Amazon S3":       {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://s3.us-east-2.amazonaws.com"}},
		"no endpoint":     {bs: BackupStorage{Type: BackupStorageTypeS3}},
		"Azure":           {bs: BackupStorage{Type: BackupStorageTypeAzure, EndpointURL: "https://storage.googleapis.com"}},
		"not a URL":       {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "::"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.bs.GCS())
		})
	}
}

// TestDiscoverGitOpsAndPMMSettings reads the GitOps marks of the objects
// the migration changes, and the settings assess asks a PMM server with.
func TestDiscoverGitOpsAndPMMSettings(t *testing.T) {
	t.Parallel()

	objs := v1test.Installation(t)
	for _, o := range objs {
		switch {
		case o.GetName() == dbNamespace && o.GetNamespace() == "":
			o.SetLabels(map[string]string{DBNamespaceLabel: DBNamespaceLabelValue, "kustomize.toolkit.fluxcd.io/name": "ns"})
		case o.GetName() == "mig-pxc" && o.GetObjectKind().GroupVersionKind().Kind == "DatabaseCluster",
			o.GetName() == "mig-s3":
			o.SetAnnotations(map[string]string{"argocd.argoproj.io/tracking-id": "dbs:x"})
		case o.GetName() == "mig-pmm" && o.GetObjectKind().GroupVersionKind().Kind == "MonitoringConfig":
			u, ok := o.(*unstructured.Unstructured)
			require.True(t, ok)
			require.NoError(t, unstructured.SetNestedField(u.Object, false, "spec", "verifyTLS"))
		}
	}
	inv, err := Discover(t.Context(), v1test.NewClient(t, servedKinds(), objs...), systemNamespace, releaseName)
	require.NoError(t, err)

	argo := &GitOps{Manager: GitOpsArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"}
	assert.Equal(t, map[string]GitOps{dbNamespace: {Manager: GitOpsFlux, Mark: "label kustomize.toolkit.fluxcd.io/name"}}, inv.DBNamespacesGitOps)
	for _, db := range inv.Databases {
		if db.Name == "mig-pxc" {
			assert.Equal(t, argo, db.GitOps)
		} else {
			assert.Nil(t, db.GitOps, db.Key())
		}
	}
	require.Len(t, inv.BackupStorages, 1)
	assert.Equal(t, argo, inv.BackupStorages[0].GitOps)
	require.Len(t, inv.MonitoringConfigs, 1)
	mc := inv.MonitoringConfigs[0]
	assert.Nil(t, mc.GitOps)
	assert.False(t, mc.VerifyTLS)
	assert.Equal(t, "mig-pmm", mc.CredentialsSecretName)
	assert.Equal(t, "everest/mig-pmm", mc.Key())
}
