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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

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
			want:   &GitOps{Manager: GitOpsArgoCD, Mark: "label app.kubernetes.io/instance=dbs, which Argo CD tracks by default and other tools set too"},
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
			name:        "Flux, by annotation",
			annotations: map[string]string{"kustomize.toolkit.fluxcd.io/checksum": "x"},
			want:        &GitOps{Manager: GitOpsFlux, Mark: "annotation kustomize.toolkit.fluxcd.io/checksum"},
		},
		{
			name:        "Rancher Fleet",
			annotations: map[string]string{"objectset.rio.cattle.io/id": "default-dbs"},
			labels:      map[string]string{"objectset.rio.cattle.io/hash": "0123"},
			want:        &GitOps{Manager: GitOpsFleet, Mark: "annotation objectset.rio.cattle.io/id"},
		},
		{
			name:   "Rancher Fleet, by its own label",
			labels: map[string]string{"fleet.cattle.io/bundle-name": "dbs"},
			want:   &GitOps{Manager: GitOpsFleet, Mark: "label fleet.cattle.io/bundle-name"},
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
		"GCS":                    {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://storage.googleapis.com"}, want: true},
		"GCS, upper case":        {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://Storage.GoogleAPIs.com/"}, want: true},
		"Amazon S3":              {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://s3.us-east-2.amazonaws.com"}},
		"no endpoint":            {bs: BackupStorage{Type: BackupStorageTypeS3}},
		"Azure":                  {bs: BackupStorage{Type: BackupStorageTypeAzure, EndpointURL: "https://storage.googleapis.com"}},
		"not a URL":              {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "::"}},
		"GCS, without a scheme":  {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "storage.googleapis.com"}, want: true},
		"GCS, with a port":       {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://storage.googleapis.com:443"}, want: true},
		"a host that ends alike": {bs: BackupStorage{Type: BackupStorageTypeS3, EndpointURL: "https://evilstorage.googleapis.com.example"}},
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
		case o.GetName() == systemNamespace && o.GetNamespace() == "":
			o.SetAnnotations(map[string]string{"argocd.argoproj.io/tracking-id": "everest:/Namespace:everest-system"})
		case o.GetName() == "mig-pxc" && o.GetObjectKind().GroupVersionKind().Kind == "DatabaseCluster",
			o.GetName() == "mig-s3":
			o.SetAnnotations(map[string]string{"argocd.argoproj.io/tracking-id": "dbs:x"})
		case o.GetName() == "mig-pmm" && o.GetObjectKind().GroupVersionKind().Kind == "MonitoringConfig":
			u, ok := o.(*unstructured.Unstructured)
			require.True(t, ok)
			require.NoError(t, unstructured.SetNestedField(u.Object, false, "spec", "verifyTLS"))
			require.NoError(t, unstructured.SetNestedField(u.Object, "https://admin:s3cret@pmm.example.com", "spec", "pmm", "url"))
		}
	}
	inv, err := Discover(t.Context(), v1test.NewClient(t, servedKinds(), objs...), systemNamespace, releaseName)
	require.NoError(t, err)

	argo := &GitOps{Manager: GitOpsArgoCD, Mark: "annotation argocd.argoproj.io/tracking-id"}
	assert.Equal(t, argo, inv.NamespaceGitOps)
	require.NotNil(t, inv.Release)
	assert.Nil(t, inv.Release.GitOps, "Helm installed it")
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
	assert.Equal(t, "https://admin:xxxxx@pmm.example.com", mc.URL, "the URL's password is redacted")
	assert.Equal(t, "everest/mig-pmm", mc.Key())

	// spec.verifyTLS defaults to true, as in v1's CRD.
	objs = v1test.Installation(t)
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "MonitoringConfig" {
			unstructured.RemoveNestedField(u.Object, "spec", "verifyTLS")
		}
	}
	inv, err = Discover(t.Context(), v1test.NewClient(t, servedKinds(), objs...), systemNamespace, releaseName)
	require.NoError(t, err)
	require.Len(t, inv.MonitoringConfigs, 1)
	assert.True(t, inv.MonitoringConfigs[0].VerifyTLS, "verifyTLS unset")
	assert.Nil(t, inv.NamespaceGitOps)

	// Flux's helm-controller installs the release: the mark its
	// post-renderer leaves in the manifest reaches the inventory.
	objs = slices.DeleteFunc(v1test.Installation(t), func(o client.Object) bool {
		return o.GetLabels()[helmOwnerLabel] == helmOwner
	})
	flux := v1test.NewHelmRelease(releaseName, 1, release.StatusDeployed, v1test.Version)
	flux.Manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: everest-server\n  labels:\n" +
		"    helm.toolkit.fluxcd.io/name: everest\n"
	objs = append(objs, v1test.ReleaseSecrets(t, flux)...)
	inv, err = Discover(t.Context(), v1test.NewClient(t, servedKinds(), objs...), systemNamespace, releaseName)
	require.NoError(t, err)
	require.NotNil(t, inv.Release)
	assert.Equal(t,
		&GitOps{Manager: GitOpsFlux, Mark: "label helm.toolkit.fluxcd.io/name", Object: "Deployment everest-server"},
		inv.Release.GitOps,
	)
}

func TestGitOpsOfManifest(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		manifest string
		want     *GitOps
	}{
		"Helm alone": {manifest: `---
# Source: everest/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-server
  labels:
    app.kubernetes.io/instance: everest
`},
		"Flux's helm-controller": {
			manifest: `---
# Source: everest/templates/sa.yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: everest
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: everest-server
  labels:
    helm.toolkit.fluxcd.io/name: everest
    helm.toolkit.fluxcd.io/namespace: flux-system
`,
			want: &GitOps{Manager: GitOpsFlux, Mark: "label helm.toolkit.fluxcd.io/name", Object: "Deployment everest-server"},
		},
		"Rancher Fleet": {
			manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  annotations:\n    objectset.rio.cattle.io/id: default-everest\n",
			want:     &GitOps{Manager: GitOpsFleet, Mark: "annotation objectset.rio.cattle.io/id", Object: "ConfigMap c"},
		},
		"empty":               {},
		"not YAML":            {manifest: "\t: ["},
		"comments, no object": {manifest: "# Source: x\n---\n"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, gitOpsOfManifest(tc.manifest))
		})
	}
}
