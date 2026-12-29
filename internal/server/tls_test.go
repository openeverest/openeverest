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

package server

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/config"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

func TestEnsureServerTLSSecret(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	kube := kubernetes.NewEmpty(zap.NewNop().Sugar(), "oe").WithKubernetesClient(c)
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	s := serverTLSSecret{namespace: "oe", name: "openeverest-server-tls", service: "oe-api", release: "openeverest"}

	secret, err := ensureServerTLSSecret(ctx, kube, s, now)
	require.NoError(t, err)
	assert.Equal(t, corev1.SecretTypeTLS, secret.Type)
	assert.Equal(t, "openeverest", secret.Annotations["meta.helm.sh/release-name"], "the release can adopt it once values set the certificate")
	_, err = tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	require.NoError(t, err)
	block, _ := pem.Decode(secret.Data[corev1.TLSCertKey])
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	for _, name := range []string{"oe-api", "oe-api.oe", "oe-api.oe.svc", "oe-api.oe.svc.cluster.local", "localhost"} {
		require.NoError(t, cert.VerifyHostname(name), name)
	}
	require.NoError(t, cert.VerifyHostname("127.0.0.1"))
	assert.Equal(t, now.Add(selfSignedValidity), cert.NotAfter)

	again, err := ensureServerTLSSecret(ctx, kube, s, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, secret.Data, again.Data, "an existing Secret is not regenerated")
}

func TestServerCertificate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))

	t.Run("mounted files", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		certPEM, keyPEM, err := selfSignedServerCert("mounted", "oe", time.Now())
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.crt"), certPEM, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tls.key"), keyPEM, 0o600))
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		e := &EverestServer{
			config:        &config.EverestConfig{TLSCertsPath: dir, TLSSecretName: "tls", Namespace: "oe"},
			kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "oe").WithKubernetesClient(c),
			l:             zap.NewNop().Sugar(),
		}
		get, err := e.serverCertificate(ctx)
		require.NoError(t, err)
		cert, err := get(&tls.ClientHelloInfo{})
		require.NoError(t, err)
		assert.Equal(t, "mounted.oe.svc", cert.Leaf.Subject.CommonName)
		assert.True(t, k8serrors.IsNotFound(c.Get(ctx, client.ObjectKey{Namespace: "oe", Name: "tls"}, &corev1.Secret{})),
			"with the files mounted, no Secret is created")
	})

	t.Run("empty mount", func(t *testing.T) {
		t.Parallel()
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		e := &EverestServer{
			config: &config.EverestConfig{
				TLSCertsPath: t.TempDir(), TLSSecretName: "tls", ServiceName: "api", Namespace: "oe",
			},
			kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "oe").WithKubernetesClient(c),
			l:             zap.NewNop().Sugar(),
		}
		get, err := e.serverCertificate(ctx)
		require.NoError(t, err)
		cert, err := get(&tls.ClientHelloInfo{})
		require.NoError(t, err)
		assert.Equal(t, "api.oe.svc", cert.Leaf.Subject.CommonName, "the certificate of the Secret it created")
		secret := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "oe", Name: "tls"}, secret))
	})

	// v1's chart rendered the Secret without a type, and a migrated install
	// keeps it: the server serves its certificate and leaves it as it is.
	t.Run("an existing Opaque Secret", func(t *testing.T) {
		t.Parallel()
		certPEM, keyPEM, err := selfSignedServerCert("everest", "everest-system", time.Now())
		require.NoError(t, err)
		existing := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "everest-system", Name: "everest-server-tls"},
			Type:       corev1.SecretTypeOpaque,
			Data:       map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
		e := &EverestServer{
			config: &config.EverestConfig{
				TLSCertsPath: t.TempDir(), TLSSecretName: "everest-server-tls", ServiceName: "openeverest-server", Namespace: "everest-system",
			},
			kubeConnector: kubernetes.NewEmpty(zap.NewNop().Sugar(), "everest-system").WithKubernetesClient(c),
			l:             zap.NewNop().Sugar(),
		}
		get, err := e.serverCertificate(ctx)
		require.NoError(t, err)
		cert, err := get(&tls.ClientHelloInfo{})
		require.NoError(t, err)
		assert.Equal(t, "everest.everest-system.svc", cert.Leaf.Subject.CommonName, "the certificate of the existing Secret")
		secret := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "everest-system", Name: "everest-server-tls"}, secret))
		assert.Equal(t, corev1.SecretTypeOpaque, secret.Type)
		assert.Equal(t, existing.Data, secret.Data)
	})
}

func TestMountedCertificateSwitchesToTheFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	fallbackPEM, fallbackKey, err := selfSignedServerCert("fallback", "oe", time.Now())
	require.NoError(t, err)
	fallback, err := tls.X509KeyPair(fallbackPEM, fallbackKey)
	require.NoError(t, err)
	c := &mountedCertificate{fallback: &fallback}
	go c.waitForMount(t.Context(), certFile, keyFile, 10*time.Millisecond, zap.NewNop().Sugar())

	got, err := c.get(&tls.ClientHelloInfo{})
	require.NoError(t, err)
	assert.Same(t, &fallback, got)

	certPEM, keyPEM, err := selfSignedServerCert("mounted", "oe", time.Now())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	assert.Eventually(t, func() bool {
		got, err := c.get(&tls.ClientHelloInfo{})
		return err == nil && got.Leaf != nil && got.Leaf.Subject.CommonName == "mounted.oe.svc"
	}, 5*time.Second, 10*time.Millisecond)
}
