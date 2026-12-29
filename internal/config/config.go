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

	"github.com/openeverest/openeverest/api/v2/contract"
)

const (
	// AES256BitKeySize is the size (bytes) of a 256-bit key.
	AES256BitKeySize = 2 * aes.BlockSize
)

//nolint:gochecknoglobals
var (
	// TelemetryURL is the default telemetry endpoint. Only release and RC
	// builds set it, through ldflags, so no other build sends telemetry
	// unless TELEMETRY_URL is set.
	TelemetryURL string
	// BuildChannel is "release", "rc" or "feature" for those builds, set
	// through ldflags, and empty otherwise.
	BuildChannel string
)

// EverestConfig stores the configuration for the application.
type EverestConfig struct {
	DSN string `default:"postgres://admin:pwd@127.0.0.1:5432/postgres?sslmode=disable" envconfig:"DSN"`
	// Deprecated: Use ListenPort instead.
	HTTPPort   int  `envconfig:"HTTP_PORT"`
	ListenPort int  `default:"8080" envconfig:"PORT"`
	Verbose    bool `default:"false" envconfig:"VERBOSE"`
	// TelemetryURL is where the telemetry report is sent. It overrides the endpoint the build sets.
	TelemetryURL string `envconfig:"TELEMETRY_URL"`
	// TelemetryInterval is how often the telemetry report is sent: 24h when empty, at least 1h.
	TelemetryInterval string `envconfig:"TELEMETRY_INTERVAL"`
	// TelemetryDryRun logs the telemetry report instead of sending it.
	TelemetryDryRun bool `default:"false" envconfig:"TELEMETRY_DRY_RUN"`
	// DisableTelemetry turns telemetry off.
	DisableTelemetry bool `default:"false" envconfig:"DISABLE_TELEMETRY"`
	// DoNotTrack is the cross-tool opt-out of telemetry (https://consoledonottrack.com).
	DoNotTrack string `envconfig:"DO_NOT_TRACK"`
	// APIRequestsRateLimit allowed amount of API requests per second
	APIRequestsRateLimit int `default:"100" envconfig:"API_REQUESTS_RATE_LIMIT"`
	// LoginRateLimit is the maximum number of login (password grant) requests per second per IP.
	LoginRateLimit int `default:"5" envconfig:"LOGIN_RATE_LIMIT"`
	// SSOTokenExchangeRateLimit is the maximum number of SSO token exchange requests per second per IP.
	// It is looser than LoginRateLimit: every open tab renews its SSO session, and users behind one NAT share an IP.
	SSOTokenExchangeRateLimit int `default:"10" envconfig:"SSO_TOKEN_EXCHANGE_RATE_LIMIT"`
	// PasswordHashConcurrency is the most password hashes and verifications the API server runs
	// at once. A login waits for a slot for about two seconds, and is answered 503 with
	// Retry-After if none frees up: a hash takes long at the chart's CPU limit, and a burst of
	// logins must not starve the server. At the chart's limit of 200m a second slot only splits
	// the same fifth of a CPU, so each concurrent login takes as long as both together
	// (hack/bench-login.sh); raise it with the server's CPU limit.
	PasswordHashConcurrency int `default:"1" envconfig:"PASSWORD_HASH_CONCURRENCY"`
	// ReviewRequestsInFlightPerUser is the most self-access review requests a user may have in flight
	// at once on one replica; above it the API answers 429 with Retry-After. Normal use of the UI,
	// several tabs each sending its pages' reviews as independent requests, never reaches it. A
	// review whose client goes away stops at its next item and gives its slot back. A plugin calling
	// with a delegated token of the user has a limit of its own.
	ReviewRequestsInFlightPerUser int `default:"16" envconfig:"REVIEW_REQUESTS_IN_FLIGHT_PER_USER"`
	// EventStreamsPerUser is the most event streams (/events with watch=true) a user may hold open
	// at once on each API server replica; above it the API answers 429 with Retry-After. Each stream
	// holds a Kubernetes watch, and the UI needs at most one per tab. The default stays below the six
	// connections a browser opens to a plain-HTTP origin, so a user at the limit can still make other
	// requests. A plugin calling with a delegated token of the user has a limit of its own.
	EventStreamsPerUser int `default:"5" envconfig:"EVENT_STREAMS_PER_USER"`
	// MetricsBindAddress is the address the Prometheus metrics endpoint, /metrics, listens on,
	// such as :8443. It is separate from the API's listener so the metrics are not exposed
	// wherever the API is. "0" or empty disables it.
	MetricsBindAddress string `default:"0" envconfig:"METRICS_BIND_ADDRESS"`
	// MetricsSecure serves the metrics over HTTPS, and allows a scrape only to a caller the
	// Kubernetes API authenticates (TokenReview) and authorizes to get the /metrics non-resource
	// URL (SubjectAccessReview), as the controller does (--metrics-secure). Set it to false to
	// serve plain HTTP to anyone who can reach the port.
	MetricsSecure bool `default:"true" envconfig:"METRICS_SECURE"`
	// MetricsCertPath is the directory holding the metrics server's certificate and key, reloaded
	// when they change. Empty serves a self-signed certificate.
	MetricsCertPath string `envconfig:"METRICS_CERT_PATH"`
	// MetricsCertName and MetricsCertKey are the files of the certificate and its key in
	// MetricsCertPath.
	MetricsCertName string `default:"tls.crt" envconfig:"METRICS_CERT_NAME"`
	MetricsCertKey  string `default:"tls.key" envconfig:"METRICS_CERT_KEY"`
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
	// TLSCertsPath contains the path to the directory with the TLS certificates.
	// Setting this will enable HTTPS on ListenPort.
	TLSCertsPath string `envconfig:"TLS_CERTS_PATH"`
	// TLSSecretName is the Secret mounted at TLSCertsPath. When the mount is
	// empty, the server serves the certificate in this Secret, which it
	// creates with a self-signed certificate if it is missing. Empty, the
	// server only serves the files at TLSCertsPath.
	TLSSecretName string `envconfig:"TLS_SECRET_NAME"`
	// ServiceName is the name of the server's Service, which a self-signed
	// certificate is valid for, at every name it has in the cluster.
	ServiceName string `default:"openeverest-server" envconfig:"SERVICE_NAME"`
	// HelmRelease is the Helm release that installs OpenEverest: the
	// objects the server creates when they are missing get its ownership
	// metadata, so that the release adopts them once its values set them.
	HelmRelease string `envconfig:"HELM_RELEASE"`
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

	if c.TLSCertsPath != "" {
		c.TLSCertsPath = filepath.Clean(c.TLSCertsPath)
	}

	// Access tokens carry their expiry in whole seconds, and a token that never
	// expires could only be revoked by keeping it on the blocklist forever.
	if c.AccessTokenTTL < time.Second {
		return nil, fmt.Errorf("ACCESS_TOKEN_TTL must be at least 1s, got %s", c.AccessTokenTTL)
	}

	if c.ReviewRequestsInFlightPerUser < 1 {
		return nil, fmt.Errorf("REVIEW_REQUESTS_IN_FLIGHT_PER_USER must be at least 1, got %d", c.ReviewRequestsInFlightPerUser)
	}

	if c.PasswordHashConcurrency < 1 {
		return nil, fmt.Errorf("PASSWORD_HASH_CONCURRENCY must be at least 1, got %d", c.PasswordHashConcurrency)
	}

	if c.EventStreamsPerUser < 1 {
		return nil, fmt.Errorf("EVENT_STREAMS_PER_USER must be at least 1, got %d", c.EventStreamsPerUser)
	}

	if c.WorkloadTokenAudience == "" {
		c.WorkloadTokenAudience = DefaultWorkloadTokenAudience(c.Namespace)
	}
	if err := ValidateWorkloadTokenAudience(c.WorkloadTokenAudience); err != nil {
		return nil, err
	}

	return c, nil
}

// MetricsEnabled reports whether the metrics endpoint is served.
func (c *EverestConfig) MetricsEnabled() bool {
	return c.MetricsBindAddress != "" && c.MetricsBindAddress != "0"
}

// DefaultWorkloadTokenAudience returns the workload token audience of an
// installation in namespace, the one extensions expect
// (contract.DefaultWorkloadAudience). The Helm chart sets the same value
// explicitly.
func DefaultWorkloadTokenAudience(namespace string) string {
	return contract.DefaultWorkloadAudience(namespace)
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
