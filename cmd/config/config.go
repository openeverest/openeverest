// everest
// Copyright (C) 2023 Percona LLC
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

// Package config ...
package config

import (
	"crypto/aes"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kelseyhightower/envconfig"
)

const (
	// AES256BitKeySize is the size (bytes) of a 256-bit key.
	AES256BitKeySize = 2 * aes.BlockSize
)

//nolint:gochecknoglobals
var (
	// TelemetryURL Everest telemetry endpoint. The variable is set for the release builds via ldflags
	// to have the correct default telemetry url.
	TelemetryURL string
	// TelemetryInterval Everest telemetry sending frequency. The variable is set for the release builds via ldflags
	// to have the correct default telemetry interval.
	TelemetryInterval string
)

// EverestConfig stores the configuration for the application.
type EverestConfig struct {
	DSN string `default:"postgres://admin:pwd@127.0.0.1:5432/postgres?sslmode=disable" envconfig:"DSN"`
	// Deprecated: Use ListenPort instead.
	HTTPPort   int  `envconfig:"HTTP_PORT"`
	ListenPort int  `default:"8080" envconfig:"PORT"`
	Verbose    bool `default:"false" envconfig:"VERBOSE"`
	// TelemetryURL Everest telemetry endpoint.
	TelemetryURL string `envconfig:"TELEMETRY_URL"`
	// TelemetryInterval Everest telemetry sending frequency.
	TelemetryInterval string `envconfig:"TELEMETRY_INTERVAL"`
	// DisableTelemetry disable Everest and the upstream operators telemetry
	DisableTelemetry bool `default:"false" envconfig:"DISABLE_TELEMETRY"`
	// APIRequestsRateLimit allowed amount of API requests per second
	APIRequestsRateLimit int `default:"100" envconfig:"API_REQUESTS_RATE_LIMIT"`
	// LoginRateLimit is the maximum number of login (password grant) requests per second per IP.
	LoginRateLimit int `default:"5" envconfig:"LOGIN_RATE_LIMIT"`
	// SSOTokenExchangeRateLimit is the maximum number of SSO token exchange requests per second per IP.
	// It is looser than LoginRateLimit: every open tab renews its SSO session, and users behind one NAT share an IP.
	SSOTokenExchangeRateLimit int `default:"10" envconfig:"SSO_TOKEN_EXCHANGE_RATE_LIMIT"`
	// WorkloadTokenExchangeRateLimit is the maximum number of plugin workload token exchange
	// requests per second per IP. It is separate from the SSO limit, so daemons and users never
	// throttle each other.
	WorkloadTokenExchangeRateLimit int `default:"10" envconfig:"WORKLOAD_TOKEN_EXCHANGE_RATE_LIMIT"`
	// WorkloadTokenAudience is the audience of the projected ServiceAccount tokens plugin
	// daemons exchange for API tokens (spec 005 §4.12). It must be specific to this
	// installation and must not be an audience the Kubernetes API accepts. Empty means
	// DefaultWorkloadTokenAudience(Namespace).
	WorkloadTokenAudience string `envconfig:"WORKLOAD_TOKEN_AUDIENCE"`
	// TrustedProxies lists, comma separated, the CIDRs of proxies with public addresses whose
	// X-Forwarded-For and X-Forwarded-Proto headers are trusted. Proxies on loopback, link-local
	// and private addresses, such as an in-cluster ingress controller, are always trusted.
	TrustedProxies []string `envconfig:"TRUSTED_PROXIES"`
	// AccessTokenTTL is the lifetime of access JWTs. It must be at least one second.
	AccessTokenTTL time.Duration `default:"15m" envconfig:"ACCESS_TOKEN_TTL"`
	// RefreshTokenTTL is the lifetime of refresh tokens.
	// The window is sliding: every refresh token rotation grants a fresh TTL.
	RefreshTokenTTL time.Duration `default:"720h" envconfig:"REFRESH_TOKEN_TTL"`
	// VersionServiceURL contains the URL of the version service.
	VersionServiceURL string `default:"https://check.percona.com" envconfig:"VERSION_SERVICE_URL"`
	// TLSCertsPath contains the path to the directory with the TLS certificates.
	// Setting this will enable HTTPS on ListenPort.
	TLSCertsPath string `envconfig:"TLS_CERTS_PATH"`
	// Namespace is the namespace where OpenEverest is installed.
	// Must be provided via the NAMESPACE env var (set by the Helm chart).
	Namespace string `envconfig:"NAMESPACE" required:"true"`
}

// ParseConfig parses env vars and fills EverestConfig.
func ParseConfig() (*EverestConfig, error) {
	c := &EverestConfig{}
	err := envconfig.Process("", c)
	if err != nil {
		return nil, err
	}

	if c.TelemetryURL == "" {
		c.TelemetryURL = TelemetryURL
	}
	if c.TelemetryInterval == "" {
		c.TelemetryInterval = TelemetryInterval
	}

	if c.TLSCertsPath != "" {
		c.TLSCertsPath = filepath.Clean(c.TLSCertsPath)
	}

	// Access tokens carry their expiry in whole seconds, and a token that never
	// expires could only be revoked by keeping it on the blocklist forever.
	if c.AccessTokenTTL < time.Second {
		return nil, fmt.Errorf("ACCESS_TOKEN_TTL must be at least 1s, got %s", c.AccessTokenTTL)
	}

	if c.WorkloadTokenAudience == "" {
		c.WorkloadTokenAudience = DefaultWorkloadTokenAudience(c.Namespace)
	}
	if err := ValidateWorkloadTokenAudience(c.WorkloadTokenAudience); err != nil {
		return nil, err
	}

	return c, nil
}

// DefaultWorkloadTokenAudience returns the workload token audience of an
// installation in namespace. The Helm chart sets the same value explicitly.
func DefaultWorkloadTokenAudience(namespace string) string {
	return "openeverest-workload:" + namespace
}

// kubernetesAPIAudiences are audiences a Kubernetes API server accepts by
// default. A token projected for one of them would also be a credential for
// the Kubernetes API, and an ordinary ServiceAccount token could be
// exchanged for a plugin's.
//
//nolint:gochecknoglobals // immutable lookup table
var kubernetesAPIAudiences = []string{
	"api",
	"kubernetes",
	"kubernetes.default.svc",
	"kubernetes.default.svc.cluster.local",
	"https://kubernetes.default.svc",
	"https://kubernetes.default.svc.cluster.local",
}

// ValidateWorkloadTokenAudience rejects an empty workload token audience and
// the audiences the Kubernetes API accepts by default. The server also
// checks it against the audiences of its own ServiceAccount token at start.
func ValidateWorkloadTokenAudience(audience string) error {
	if strings.TrimSpace(audience) == "" {
		return errors.New("WORKLOAD_TOKEN_AUDIENCE must not be empty")
	}
	if slices.Contains(kubernetesAPIAudiences, strings.TrimSuffix(audience, "/")) {
		return fmt.Errorf("WORKLOAD_TOKEN_AUDIENCE %q is an audience of the Kubernetes API; use one specific to OpenEverest, such as %q",
			audience, DefaultWorkloadTokenAudience("<namespace>"),
		)
	}
	return nil
}
