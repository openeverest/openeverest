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
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"

	"github.com/openeverest/openeverest/v2/internal/common"
)

const (
	// selfSignedValidity is how long a self-signed server certificate is
	// valid for, as the chart's used to be.
	selfSignedValidity = 10 * 365 * 24 * time.Hour
	// mountPollInterval is how often the server looks for the mounted
	// certificate while it serves the one it read from the Secret.
	mountPollInterval = 10 * time.Second
)

// getCertificateFunc is the GetCertificate of a tls.Config.
type getCertificateFunc func(*tls.ClientHelloInfo) (*tls.Certificate, error)

// serverCertificate returns the certificate the API server serves HTTPS
// with: the files mounted at TLSCertsPath, reloaded when they change. The
// chart mounts the TLS Secret optionally, and renders it only when values
// set the certificate, so the mount may be empty: then, when TLSSecretName
// names the Secret, the server serves the certificate in it, creating the
// Secret with a self-signed certificate when it is missing, and switches to
// the files once the kubelet mounts them.
func (e *EverestServer) serverCertificate(ctx context.Context) (getCertificateFunc, error) {
	certFile := path.Join(e.config.TLSCertsPath, corev1.TLSCertKey)
	keyFile := path.Join(e.config.TLSCertsPath, corev1.TLSPrivateKeyKey)
	if e.config.TLSSecretName == "" || filesExist(certFile, keyFile) {
		watcher, err := startCertWatcher(ctx, certFile, keyFile, e.l)
		if err != nil {
			return nil, err
		}
		return watcher.GetCertificate, nil
	}
	secret, err := ensureServerTLSSecret(ctx, e.kubeConnector, serverTLSSecret{
		namespace: e.config.Namespace, name: e.config.TLSSecretName,
		service: e.config.ServiceName, release: e.config.HelmRelease,
	}, time.Now())
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	if err != nil {
		return nil, fmt.Errorf("load the certificate of the Secret %s/%s: %w", secret.Namespace, secret.Name, err)
	}
	e.l.Infof("Serving the certificate of the Secret %s/%s until it is mounted at %s", secret.Namespace, secret.Name, e.config.TLSCertsPath)
	cert := &mountedCertificate{fallback: &pair}
	go cert.waitForMount(ctx, certFile, keyFile, mountPollInterval, e.l)
	return cert.get, nil
}

// startCertWatcher returns a CertWatcher of certFile and keyFile that runs
// until ctx ends.
func startCertWatcher(ctx context.Context, certFile, keyFile string, l *zap.SugaredLogger) (*certwatcher.CertWatcher, error) {
	watcher, err := certwatcher.New(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to create cert watcher: %w", err)
	}
	go func() {
		if err := watcher.Start(ctx); err != nil {
			l.Error(errors.Join(err, errors.New("failed to start cert watcher")))
		}
	}()
	return watcher, nil
}

func filesExist(files ...string) bool {
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			return false
		}
	}
	return true
}

// mountedCertificate serves fallback until waitForMount finds the mounted
// files, and then the files.
type mountedCertificate struct {
	fallback *tls.Certificate
	watcher  atomic.Pointer[certwatcher.CertWatcher]
}

func (c *mountedCertificate) get(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	if w := c.watcher.Load(); w != nil {
		return w.GetCertificate(hello)
	}
	return c.fallback, nil
}

// waitForMount looks for certFile and keyFile every interval until it
// finds them, then watches them, until ctx ends.
func (c *mountedCertificate) waitForMount(ctx context.Context, certFile, keyFile string, interval time.Duration, l *zap.SugaredLogger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !filesExist(certFile, keyFile) {
			continue
		}
		watcher, err := startCertWatcher(ctx, certFile, keyFile, l)
		if err != nil {
			l.Error(err)
			continue
		}
		c.watcher.Store(watcher)
		l.Infof("Serving the certificate mounted at %s", path.Dir(certFile))
		return
	}
}

// serverTLSSecret is the Secret of the server's certificate.
type serverTLSSecret struct {
	namespace, name string
	// service is the name of the server's Service, which a self-signed
	// certificate is valid for.
	service string
	// release is the Helm release a created Secret gets the ownership
	// metadata of (common.SetHelmRelease).
	release string
}

// ensureServerTLSSecret returns the Secret s, which it creates with a
// self-signed certificate, valid from now, when it is missing.
func ensureServerTLSSecret(ctx context.Context, client bootstrapSecretClient, s serverTLSSecret, now time.Time) (*corev1.Secret, error) {
	return getOrCreateSecret(ctx, client, types.NamespacedName{Namespace: s.namespace, Name: s.name},
		func() (*corev1.Secret, error) {
			certPEM, keyPEM, err := selfSignedServerCert(s.service, s.namespace, now)
			if err != nil {
				return nil, err
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: s.name, Namespace: s.namespace},
				Type:       corev1.SecretTypeTLS,
				Data:       map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
			}
			// The chart renders it when server.tls.secret.certs is set.
			common.SetHelmRelease(secret, s.release)
			return secret, nil
		})
}

// selfSignedServerCert returns a self-signed certificate, and its key, for
// the Service service of namespace at every name it has in the cluster, and
// for localhost, which a port-forward uses.
func selfSignedServerCert(service, namespace string, now time.Time) ([]byte, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048) //nolint:mnd // the chart's genSignedCert used RSA 2048 too
	if err != nil {
		return nil, nil, fmt.Errorf("generate the server's key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128)) //nolint:mnd // a 128-bit serial number
	if err != nil {
		return nil, nil, fmt.Errorf("generate a serial number: %w", err)
	}
	fqdn := service + "." + namespace + ".svc"
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: fqdn},
		DNSNames:              []string{service, service + "." + namespace, fqdn, fqdn + ".cluster.local", "localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, //nolint:mnd // localhost
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(selfSignedValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create the server's certificate: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, nil
}
