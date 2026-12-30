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
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"

	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	"k8s.io/client-go/rest"
	certutil "k8s.io/client-go/util/cert"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"

	"github.com/openeverest/openeverest/v2/internal/config"
)

// metricsServer serves the metrics endpoint. Served securely, the default,
// it speaks HTTPS and lets through only a scrape the Kubernetes API
// authenticates and authorizes to get the /metrics non-resource URL, with
// the filter the controller's metrics use (controller-runtime's
// filters.WithAuthenticationAndAuthorization), so one ClusterRole lets a
// scraper read both. Its certificate is read from a directory and reloaded
// when it changes, or else self-signed, as the controller's is.
type metricsServer struct {
	server *http.Server
	// certFile and keyFile are the certificate served, when one is
	// configured; a secure server with none serves a self-signed one.
	certFile, keyFile string
	secure            bool
	log               *zap.SugaredLogger
}

// newMetricsServer returns the server of handler that c configures, or nil
// when c disables the metrics. A secure server checks scrapes against the
// Kubernetes API restConfig reaches.
func newMetricsServer(c *config.EverestConfig, handler http.Handler, restConfig *rest.Config, l *zap.SugaredLogger) (*metricsServer, error) {
	if !c.MetricsEnabled() {
		return nil, nil //nolint:nilnil // no server is the disabled metrics
	}
	s := &metricsServer{
		server: &http.Server{
			Addr:              c.MetricsBindAddress,
			Handler:           handler,
			ReadHeaderTimeout: httpReadHeaderTimeout,
		},
		secure: c.MetricsSecure,
		log:    l,
	}
	if !s.secure {
		return s, nil
	}
	httpClient, err := rest.HTTPClientFor(restConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to create the metrics authorization client: %w", err)
	}
	filter, err := filters.WithAuthenticationAndAuthorization(restConfig, httpClient)
	if err != nil {
		return nil, fmt.Errorf("failed to create the metrics authorization filter: %w", err)
	}
	if s.server.Handler, err = filter(zapr.NewLogger(l.Desugar()), handler); err != nil {
		return nil, fmt.Errorf("failed to protect the metrics endpoint: %w", err)
	}
	if c.MetricsCertPath != "" {
		s.certFile = filepath.Join(c.MetricsCertPath, c.MetricsCertName)
		s.keyFile = filepath.Join(c.MetricsCertPath, c.MetricsCertKey)
	}
	return s, nil
}

// serve serves the metrics until the server shuts down or ctx is done.
func (s *metricsServer) serve(ctx context.Context) error {
	listener, err := s.listen(ctx)
	if err != nil {
		return err
	}
	s.log.Infof("Serving metrics on %s/metrics (secure: %t)", listener.Addr(), s.secure)
	if err := s.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// listen opens the server's listener: TLS when it is secure.
func (s *metricsServer) listen(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	listener, err := lc.Listen(ctx, "tcp", s.server.Addr)
	if err != nil || !s.secure {
		return listener, err
	}
	cfg, err := s.tlsConfig(ctx)
	if err != nil {
		listener.Close() //nolint:errcheck,gosec // the error that matters is cfg's
		return nil, err
	}
	return tls.NewListener(listener, cfg), nil
}

// tlsConfig returns the TLS configuration of a secure server. HTTP/2 is
// off, as for the controller's metrics, against its stream reset attacks.
func (s *metricsServer) tlsConfig(ctx context.Context) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
	if s.certFile != "" {
		watcher, err := certwatcher.New(s.certFile, s.keyFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load the metrics certificate: %w", err)
		}
		go func() {
			if err := watcher.Start(ctx); err != nil {
				s.log.Error(fmt.Errorf("metrics certificate watcher failed: %w", err))
			}
		}()
		cfg.GetCertificate = watcher.GetCertificate
		return cfg, nil
	}
	cert, key, err := certutil.GenerateSelfSignedCertKeyWithFixtures("localhost", []net.IP{{127, 0, 0, 1}}, nil, "")
	if err != nil {
		return nil, fmt.Errorf("failed to generate a self-signed metrics certificate: %w", err)
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("failed to load the self-signed metrics certificate: %w", err)
	}
	cfg.Certificates = []tls.Certificate{pair}
	return cfg, nil
}

// shutdown stops the server gracefully.
func (s *metricsServer) shutdown(ctx context.Context) error {
	return s.server.Shutdown(ctx)
}
