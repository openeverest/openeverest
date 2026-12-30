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
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

// The types of a v1 BackupStorage.
const (
	BackupStorageTypeS3    = "s3"
	BackupStorageTypeAzure = "azure"
)

// BackupStorage is a v1 BackupStorage: where the databases of its namespace
// keep their backups.
type BackupStorage struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Type is spec.type: s3 or azure.
	Type string `json:"type"`
	// Bucket is spec.bucket, the S3 bucket or Azure container.
	Bucket string `json:"bucket"`
	// EndpointURL is spec.endpointURL, "" for Amazon S3.
	EndpointURL string `json:"endpointUrl,omitempty"`
	// GitOps is the GitOps controller that applies the BackupStorage, if
	// its metadata shows one.
	GitOps *gitops.Controller `json:"gitOps,omitempty"`
}

// GCSHost is the host of Google Cloud Storage's S3 interoperability API,
// which v1 reaches Google Cloud Storage through.
const GCSHost = "storage.googleapis.com"

// GCS reports whether the storage is Google Cloud Storage: S3 storage whose
// endpoint is GCSHost.
func (bs *BackupStorage) GCS() bool {
	return bs.Type == BackupStorageTypeS3 && EndpointHost(bs.EndpointURL) == GCSHost
}

// EndpointHost returns the host of a storage endpoint, in lower case and
// without its port, or "". An endpoint without a scheme, which v1's API
// refuses but a manifest applied with kubectl may have, is read as HTTPS.
func EndpointHost(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

// MonitoringConfig is a v1 MonitoringConfig: a PMM server the databases of
// its namespace send metrics to.
type MonitoringConfig struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Type is spec.type, always pmm.
	Type string `json:"type"`
	// URL is spec.pmm.url, the PMM server's, without the password it may
	// hold: reports show it, and the API key is what the tool sends.
	URL string `json:"url"`
	// PMMServerVersion is status.pmmServerVersion, the version of the PMM
	// server v1 last read, e.g. 3.4.1. It is "" when v1 couldn't reach the
	// server.
	PMMServerVersion string `json:"pmmServerVersion,omitempty"`
	// CredentialsSecretName is spec.credentialsSecretName, the Secret of
	// the PMM server's API key, under apiKey.
	CredentialsSecretName string `json:"credentialsSecretName,omitempty"`
	// VerifyTLS is spec.verifyTLS: whether v1 verifies the PMM server's
	// certificate. v1 does unless it is false.
	VerifyTLS bool `json:"verifyTls"`
	// GitOps is the GitOps controller that applies the MonitoringConfig, if
	// its metadata shows one.
	GitOps *gitops.Controller `json:"gitOps,omitempty"`
}

// MonitoringConfigAPIKey is the key of the PMM server's API key in the
// Secret of a MonitoringConfig.
const MonitoringConfigAPIKey = "apiKey"

// Key returns the MonitoringConfig's namespace/name.
func (mc *MonitoringConfig) Key() string {
	return mc.Namespace + "/" + mc.Name
}

// BackupStorageGVK returns the kind of v1's BackupStorage.
func BackupStorageGVK() schema.GroupVersionKind {
	return everestGVK("BackupStorage")
}

// MonitoringConfigGVK returns the kind of v1's MonitoringConfig.
func MonitoringConfigGVK() schema.GroupVersionKind {
	return everestGVK("MonitoringConfig")
}

func everestGVK(kind string) schema.GroupVersionKind {
	return DatabaseClusterGVK().GroupVersion().WithKind(kind)
}

// v1BackupStorage is the part of v1's BackupStorage the tool reads.
type v1BackupStorage struct {
	Spec struct {
		Type        string `json:"type"`
		Bucket      string `json:"bucket"`
		EndpointURL string `json:"endpointURL"` //nolint:tagliatelle // v1's field name
	} `json:"spec"`
}

// v1MonitoringConfig is the part of v1's MonitoringConfig the tool reads.
type v1MonitoringConfig struct {
	Spec struct {
		Type                  string `json:"type"`
		CredentialsSecretName string `json:"credentialsSecretName"`
		PMM                   struct {
			URL string `json:"url"`
		} `json:"pmm"`
		VerifyTLS *bool `json:"verifyTLS"` //nolint:tagliatelle // v1's field name
	} `json:"spec"`
	Status struct {
		PMMServerVersion string `json:"pmmServerVersion"`
	} `json:"status"`
}

func backupStorages(ctx context.Context, c client.Reader, namespace string) ([]BackupStorage, error) {
	return listAs(ctx, c, BackupStorageGVK(), namespace, func(u *unstructured.Unstructured, v1 *v1BackupStorage) BackupStorage {
		return BackupStorage{
			Namespace:   u.GetNamespace(),
			Name:        u.GetName(),
			Type:        v1.Spec.Type,
			Bucket:      v1.Spec.Bucket,
			EndpointURL: v1.Spec.EndpointURL,
			GitOps:      gitops.Of(u),
		}
	})
}

func monitoringConfigs(ctx context.Context, c client.Reader, namespace string) ([]MonitoringConfig, error) {
	return listAs(ctx, c, MonitoringConfigGVK(), namespace, func(u *unstructured.Unstructured, v1 *v1MonitoringConfig) MonitoringConfig {
		return MonitoringConfig{
			Namespace:             u.GetNamespace(),
			Name:                  u.GetName(),
			Type:                  v1.Spec.Type,
			URL:                   withoutPassword(v1.Spec.PMM.URL),
			PMMServerVersion:      v1.Status.PMMServerVersion,
			CredentialsSecretName: v1.Spec.CredentialsSecretName,
			VerifyTLS:             v1.Spec.VerifyTLS == nil || *v1.Spec.VerifyTLS,
			GitOps:                gitops.Of(u),
		}
	})
}

// listAs lists the objects of gvk in namespace, decodes each into a V, the
// part of the kind the tool reads, and returns what newT makes of them,
// sorted by name.
func listAs[V, T any](
	ctx context.Context, c client.Reader, gvk schema.GroupVersionKind, namespace string,
	newT func(u *unstructured.Unstructured, v *V) T,
) ([]T, error) {
	objs, err := kube.List(ctx, c, gvk, namespace)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(objs, func(a, b unstructured.Unstructured) int { return cmp.Compare(a.GetName(), b.GetName()) })
	out := make([]T, 0, len(objs))
	for i := range objs {
		u := &objs[i]
		var v V
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &v); err != nil {
			return nil, fmt.Errorf("decode %s %s/%s: %w", gvk.Kind, u.GetNamespace(), u.GetName(), err)
		}
		out = append(out, newT(u, &v))
	}
	return out, nil
}

// withoutPassword returns rawURL with the password it may hold redacted.
func withoutPassword(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.User == nil {
		return rawURL
	}
	return u.Redacted()
}
