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

package backup

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
)

func TestConvertStorages(t *testing.T) {
	t.Parallel()

	ownerRef := func(name, uid string) metav1.OwnerReference {
		return metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: name, UID: types.UID(uid), Controller: new(true)}
	}
	credentialsNote := func(storage, secret string) Note {
		return Note{
			Object:  "BackupStorage everest/" + storage,
			Field:   "spec.credentialsSecretName",
			Message: "the credentials Secret " + secret + " gets the labels of a v2 credentials Secret and loses its owner reference to the v1 BackupStorage, if it has one, so that removing v1 doesn't delete it",
		}
	}

	testCases := []struct {
		name     string
		fixtures []string
		mutate   func(t *testing.T, objs []*unstructured.Unstructured)
		// params are the spec.parameters of the storage, as JSON.
		params  string
		check   func(t *testing.T, r *StoragesResult)
		dropped []Note
		changed []Note
	}{
		{
			name:     "Amazon S3 without an endpoint",
			fixtures: []string{"bs-aws.yaml"},
			params:   `{"region":"eu-west-1","endpointURL":"https://s3.eu-west-1.amazonaws.com"}`,
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				bs := r.Storages[0]
				assert.Equal(t, metav1.TypeMeta{APIVersion: "backup.openeverest.io/v1alpha1", Kind: "BackupStorage"}, bs.TypeMeta)
				assert.Equal(t, metav1.ObjectMeta{Namespace: "everest", Name: "aws"}, bs.ObjectMeta)
				assert.Equal(t, common.ObjectRef{Name: "s3"}, bs.Spec.BackupStorageClassRef)
				assert.Equal(t, &backupv1alpha1.ObjectStoreLocation{Bucket: "everest-backups"}, bs.Spec.Location.ObjectStore)
				assert.Equal(t, common.Authentication{Mode: "AccessKey", CredentialsSecretRef: &common.SecretRef{Name: "aws"}}, bs.Spec.Authentication)
				assert.Nil(t, bs.Spec.TLS)
				want := []SecretChange{{
					Namespace: "everest",
					Name:      "aws",
					Labels: map[string]string{
						"openeverest.io/backup-storage-class": "s3",
						"openeverest.io/definition":           "AccessKey",
						"openeverest.io/managed":              "true",
					},
					RemoveOwnerReferences: []metav1.OwnerReference{ownerRef("aws", "0b5f2f1e-6a51-4a0e-9d0e-3c1f4f6e2a10")},
					Storages:              []string{"aws"},
				}}
				assert.Equal(t, want, r.Secrets)
			},
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses https://s3.eu-west-1.amazonaws.com"},
				credentialsNote("aws", "aws"),
			},
		},
		{
			name:     "an Amazon S3 endpoint",
			fixtures: []string{"bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "https://s3.eu-west-1.amazonaws.com", "spec", "endpointURL")
			},
			params:  `{"region":"eu-west-1","endpointURL":"https://s3.eu-west-1.amazonaws.com"}`,
			changed: []Note{credentialsNote("aws", "aws")},
		},
		{
			name:     "MinIO with path-style URLs",
			fixtures: []string{"bs-minio.yaml"},
			params:   `{"region":"us-east-1","endpointURL":"https://minio.minio.svc.cluster.local:9000","forcePathStyle":true,"implementation":"other"}`,
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				assert.Nil(t, r.Storages[0].Spec.TLS)
				assert.Equal(t, "true", r.Secrets[0].Labels["openeverest.io/managed"])
			},
			dropped: []Note{{Object: "BackupStorage everest/minio", Field: "spec.description", Message: `v2 BackupStorages have no description: "MinIO in the minio namespace" is not carried over`}},
			changed: []Note{
				{Object: "BackupStorage everest/minio", Field: "spec.endpointURL", Message: "the endpoint isn't Amazon S3, so v2 records the implementation other, an S3-compatible store; change it to minio or ceph if that is what serves https://minio.minio.svc.cluster.local:9000"},
				credentialsNote("minio", "minio"),
			},
		},
		{
			name:     "Ceph without TLS verification, and a Secret v1's API didn't create",
			fixtures: []string{"bs-ceph-insecure.yaml"},
			params:   `{"region":"default","endpointURL":"https://rgw.storage.example.com","forcePathStyle":true,"implementation":"other"}`,
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				assert.Equal(t, &common.TLSConfig{InsecureSkipVerify: true}, r.Storages[0].Spec.TLS)
				assert.Equal(t, "ceph-credentials", r.Storages[0].Spec.Authentication.CredentialsSecretRef.Name)
				want := map[string]string{
					"openeverest.io/backup-storage-class": "s3",
					"openeverest.io/definition":           "AccessKey",
				}
				assert.Equal(t, want, r.Secrets[0].Labels)
			},
			changed: []Note{
				{Object: "BackupStorage everest/ceph", Field: "spec.endpointURL", Message: "the endpoint isn't Amazon S3, so v2 records the implementation other, an S3-compatible store; change it to minio or ceph if that is what serves https://rgw.storage.example.com"},
				credentialsNote("ceph", "ceph-credentials"),
			},
		},
		{
			name:     "plain HTTP without TLS verification",
			fixtures: []string{"bs-minio.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "http://minio.minio.svc.cluster.local:9000", "spec", "endpointURL")
				set(t, objs[0], false, "spec", "verifyTLS")
				unstructured.RemoveNestedField(objs[0].Object, "spec", "description")
			},
			params: `{"region":"us-east-1","endpointURL":"http://minio.minio.svc.cluster.local:9000","forcePathStyle":true,"implementation":"other"}`,
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				assert.Nil(t, r.Storages[0].Spec.TLS)
			},
			dropped: []Note{{Object: "BackupStorage everest/minio", Field: "spec.verifyTLS", Message: "the endpoint http://minio.minio.svc.cluster.local:9000 is plain HTTP, so there is no certificate to verify or skip"}},
			changed: []Note{
				{Object: "BackupStorage everest/minio", Field: "spec.endpointURL", Message: "the endpoint isn't Amazon S3, so v2 records the implementation other, an S3-compatible store; change it to minio or ceph if that is what serves http://minio.minio.svc.cluster.local:9000"},
				credentialsNote("minio", "minio"),
			},
		},
		{
			name:     "no region and no endpoint",
			fixtures: []string{"bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				unstructured.RemoveNestedField(objs[0].Object, "spec", "region")
			},
			params: `{"region":"us-east-1","endpointURL":"https://s3.us-east-1.amazonaws.com"}`,
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.region", Message: "v1 sets no region; v2 needs one, and uses us-east-1"},
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses https://s3.us-east-1.amazonaws.com"},
				credentialsNote("aws", "aws"),
			},
		},
		{
			name:     "an Amazon S3 region in China",
			fixtures: []string{"bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "cn-north-1", "spec", "region")
			},
			params: `{"region":"cn-north-1","endpointURL":"https://s3.cn-north-1.amazonaws.com.cn"}`,
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses https://s3.cn-north-1.amazonaws.com.cn"},
				credentialsNote("aws", "aws"),
			},
		},
		{
			name:     "Google Cloud Storage",
			fixtures: []string{"bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "https://storage.googleapis.com", "spec", "endpointURL")
				set(t, objs[0], "auto", "spec", "region")
			},
			params: `{"region":"auto","endpointURL":"https://storage.googleapis.com","implementation":"gcs"}`,
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "the endpoint is Google Cloud Storage, which v2 records as the implementation gcs: some database engines can't write to it in v2"},
				credentialsNote("aws", "aws"),
			},
		},
		{
			name:     "a path in the bucket name, and allowed namespaces",
			fixtures: []string{"bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "everest-backups/prod/eu/", "spec", "bucket")
				set(t, objs[0], []any{"everest", "other"}, "spec", "allowedNamespaces")
			},
			params: `{"region":"eu-west-1","endpointURL":"https://s3.eu-west-1.amazonaws.com"}`,
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				assert.Equal(t, &backupv1alpha1.ObjectStoreLocation{Bucket: "everest-backups", Prefix: "prod/eu"}, r.Storages[0].Spec.Location.ObjectStore)
			},
			dropped: []Note{{Object: "BackupStorage everest/aws", Field: "spec.allowedNamespaces", Message: "deprecated in v1 and ignored since; a v2 BackupStorage serves its own namespace only"}},
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.bucket", Message: `the bucket "everest-backups/prod/eu/" is the bucket "everest-backups" with the prefix "prod/eu" in v2`},
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses https://s3.eu-west-1.amazonaws.com"},
				credentialsNote("aws", "aws"),
			},
		},
		{
			name:     "two storages sharing a Secret, sorted",
			fixtures: []string{"bs-ceph-insecure.yaml", "bs-aws.yaml"},
			mutate: func(t *testing.T, objs []*unstructured.Unstructured) {
				t.Helper()
				set(t, objs[0], "aws", "spec", "credentialsSecretName")
			},
			check: func(t *testing.T, r *StoragesResult) {
				t.Helper()
				require.Len(t, r.Storages, 2)
				assert.Equal(t, "aws", r.Storages[0].Name)
				assert.Equal(t, "ceph", r.Storages[1].Name)
				want := []SecretChange{{
					Namespace: "everest",
					Name:      "aws",
					Labels: map[string]string{
						"openeverest.io/backup-storage-class": "s3",
						"openeverest.io/definition":           "AccessKey",
						"openeverest.io/managed":              "true",
					},
					RemoveOwnerReferences: []metav1.OwnerReference{
						ownerRef("aws", "0b5f2f1e-6a51-4a0e-9d0e-3c1f4f6e2a10"),
						ownerRef("ceph", "9a1b3c5d-7e9f-4a2b-8c4d-6e8f0a2b4c6d"),
					},
					Storages: []string{"aws", "ceph"},
				}}
				assert.Equal(t, want, r.Secrets)
			},
			changed: []Note{
				{Object: "BackupStorage everest/aws", Field: "spec.endpointURL", Message: "v1 sets no endpoint, which is Amazon S3; v2 needs one, and uses https://s3.eu-west-1.amazonaws.com"},
				credentialsNote("aws", "aws"),
				{Object: "BackupStorage everest/ceph", Field: "spec.endpointURL", Message: "the endpoint isn't Amazon S3, so v2 records the implementation other, an S3-compatible store; change it to minio or ceph if that is what serves https://rgw.storage.example.com"},
				credentialsNote("ceph", "aws"),
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			objs := make([]*unstructured.Unstructured, 0, len(tc.fixtures))
			for _, f := range tc.fixtures {
				objs = append(objs, storageFixture(t, f))
			}
			if tc.mutate != nil {
				tc.mutate(t, objs)
			}

			r, err := ConvertStorages(objs, nil)
			require.NoError(t, err)
			require.Len(t, r.Storages, len(tc.fixtures))
			if tc.params != "" {
				require.NotNil(t, r.Storages[0].Spec.Parameters)
				assert.JSONEq(t, tc.params, string(r.Storages[0].Spec.Parameters.Raw))
			}
			if tc.check != nil {
				tc.check(t, r)
			}
			assert.Equal(t, tc.dropped, r.Dropped)
			assert.Equal(t, tc.changed, r.Changed)
		})
	}
}

func TestConvertStoragesNone(t *testing.T) {
	t.Parallel()

	r, err := ConvertStorages(nil, nil)
	require.NoError(t, err)
	assert.Equal(t, &StoragesResult{Storages: []backupv1alpha1.BackupStorage{}, Secrets: []SecretChange{}}, r)
}

func TestConvertStoragesErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		fixture string
		mutate  func(t *testing.T, u *unstructured.Unstructured)
		err     string
	}{
		{
			name:    "Azure",
			fixture: "bs-azure.yaml",
			err:     "BackupStorage everest/azure: v2 has no BackupStorageClass for Azure Blob Storage",
		},
		{
			name:    "an unknown type",
			fixture: "bs-aws.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				set(t, u, "gcs", "spec", "type")
			},
			err: `BackupStorage everest/aws: unknown storage type "gcs"`,
		},
		{
			name:    "not a BackupStorage",
			fixture: "bs-aws.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				u.SetKind("DatabaseCluster")
			},
			err: "not a v1 BackupStorage but everest.percona.com/v1alpha1, Kind=DatabaseCluster",
		},
		{
			name:    "no credentials Secret",
			fixture: "bs-aws.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				unstructured.RemoveNestedField(u.Object, "spec", "credentialsSecretName")
			},
			err: "BackupStorage everest/aws: no spec.credentialsSecretName",
		},
		{
			name:    "a bucket name v2's s3 class refuses",
			fixture: "bs-aws.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				set(t, u, "-backups", "spec", "bucket")
			},
			err: "BackupStorage everest/aws: v2 would not accept the converted BackupStorage: InvalidLocation: an s3 bucket name must be 3 to 63 lowercase letters",
		},
		{
			name:    "an endpoint without a scheme",
			fixture: "bs-minio.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				set(t, u, "minio.minio.svc.cluster.local:9000", "spec", "endpointURL")
			},
			err: "BackupStorage everest/minio: v2 would not accept the converted BackupStorage: InvalidParameters: parameters rejected by the parametersSchema",
		},
		{
			name:    "an empty bucket",
			fixture: "bs-aws.yaml",
			mutate: func(t *testing.T, u *unstructured.Unstructured) {
				t.Helper()
				set(t, u, "", "spec", "bucket")
			},
			err: "BackupStorage everest/aws: v2 would refuse the converted BackupStorage: spec.location.objectStore.bucket",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := storageFixture(t, tc.fixture)
			if tc.mutate != nil {
				tc.mutate(t, u)
			}
			_, err := ConvertStorages([]*unstructured.Unstructured{u}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestConvertStoragesReportsEveryError(t *testing.T) {
	t.Parallel()

	bad := storageFixture(t, "bs-aws.yaml")
	set(t, bad, "-backups", "spec", "bucket")
	objs := []*unstructured.Unstructured{storageFixture(t, "bs-minio.yaml"), storageFixture(t, "bs-azure.yaml"), bad}
	r, err := ConvertStorages(objs, nil)
	require.Error(t, err)
	assert.Nil(t, r)
	assert.Contains(t, err.Error(), "BackupStorage everest/aws: ")
	assert.Contains(t, err.Error(), "BackupStorage everest/azure: ")
	assert.NotContains(t, err.Error(), "everest/minio")
}

func TestConvertStoragesManagedLabel(t *testing.T) {
	t.Parallel()
	secret := func(mutate func(*metav1.ObjectMeta)) []metav1.Object {
		meta := &metav1.ObjectMeta{Namespace: "everest", Name: "aws"}
		if mutate != nil {
			mutate(meta)
		}
		return []metav1.Object{meta}
	}
	tests := []struct {
		name    string
		secrets []metav1.Object
		// manager is what the note names, empty when the label is set.
		manager string
	}{
		{name: "no metadata", secrets: nil},
		{name: "created by v1's API", secrets: secret(nil)},
		{name: "another Secret's metadata", secrets: []metav1.Object{&metav1.ObjectMeta{
			Namespace: "everest", Name: "minio",
			Annotations: map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}"},
		}}},
		{
			name: "kubectl apply",
			secrets: secret(func(m *metav1.ObjectMeta) {
				m.Annotations = map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}"}
			}),
			manager: "kubectl apply",
		},
		{
			name: "Argo CD annotation tracking",
			secrets: secret(func(m *metav1.ObjectMeta) {
				m.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "app:/Secret:everest/aws"}
			}),
			manager: "Argo CD",
		},
		{
			name:    "Argo CD label tracking",
			secrets: secret(func(m *metav1.ObjectMeta) { m.Labels = map[string]string{"app.kubernetes.io/instance": "app"} }),
			manager: "Argo CD or Helm",
		},
		{
			name:    "Flux",
			secrets: secret(func(m *metav1.ObjectMeta) { m.Labels = map[string]string{"kustomize.toolkit.fluxcd.io/name": "infra"} }),
			manager: "Flux",
		},
		{
			name:    "Helm",
			secrets: secret(func(m *metav1.ObjectMeta) { m.Annotations = map[string]string{"meta.helm.sh/release-name": "storages"} }),
			manager: "Helm",
		},
		{
			name: "server-side apply",
			secrets: secret(func(m *metav1.ObjectMeta) {
				m.ManagedFields = []metav1.ManagedFieldsEntry{
					{Manager: "everest", Operation: metav1.ManagedFieldsOperationUpdate},
					{Manager: "tofu", Operation: metav1.ManagedFieldsOperationApply},
				}
			}),
			manager: "tofu (server-side apply)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r, err := ConvertStorages([]*unstructured.Unstructured{storageFixture(t, "bs-aws.yaml")}, tt.secrets)
			require.NoError(t, err)
			require.Len(t, r.Secrets, 1)
			note := Note{
				Object: "Secret everest/aws",
				Field:  "metadata.labels[openeverest.io/managed]",
				Message: "not set, though the Secret is named after its storage as v1's API names the Secrets it creates: " + tt.manager +
					" manages it, and would undo what v2's API changes in it",
			}
			if tt.manager == "" {
				assert.Equal(t, "true", r.Secrets[0].Labels["openeverest.io/managed"])
				assert.NotContains(t, r.Changed, note)
				return
			}
			assert.NotContains(t, r.Secrets[0].Labels, "openeverest.io/managed")
			assert.Contains(t, r.Changed, note)
			assert.Equal(t, "s3", r.Secrets[0].Labels["openeverest.io/backup-storage-class"])
		})
	}
}

// TestSecretChangeV1Owners checks that the plan removes every owner
// reference of a credentials Secret to a v1 object, not only the one v1's
// operator puts there, and none to anything else: finalize deletes v1's
// objects, and the garbage collector the Secret with them.
func TestSecretChangeV1Owners(t *testing.T) {
	t.Parallel()
	storage := metav1.OwnerReference{
		APIVersion: "everest.percona.com/v1alpha1", Kind: "BackupStorage", Name: "aws", UID: "0b5f2f1e-6a51-4a0e-9d0e-3c1f4f6e2a10", Controller: new(true),
	}
	db := metav1.OwnerReference{APIVersion: "everest.percona.com/v1alpha1", Kind: "DatabaseCluster", Name: "db", UID: "db-uid"}
	feature := metav1.OwnerReference{APIVersion: "enginefeatures.everest.percona.com/v1alpha1", Kind: "SplitHorizonDNSConfig", Name: "dns", UID: "dns-uid"}
	user := metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Vault", Name: "v", UID: "vault-uid"}
	meta := &metav1.ObjectMeta{Namespace: "everest", Name: "aws", OwnerReferences: []metav1.OwnerReference{storage, db, feature, user}}
	r, err := ConvertStorages([]*unstructured.Unstructured{storageFixture(t, "bs-aws.yaml")}, []metav1.Object{meta})
	require.NoError(t, err)
	require.Len(t, r.Secrets, 1)
	assert.Equal(t, []metav1.OwnerReference{storage, db, feature}, r.Secrets[0].RemoveOwnerReferences)
}
