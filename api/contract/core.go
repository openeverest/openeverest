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

package contract

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Core publishes nothing for its extensions to discover: whoever installs an
// extension tells it where core is, through the Helm values below, which the
// extension's chart maps to URLEnv and NamespaceEnv. LocateCore applies the
// defaults when they are not set. ENVIRONMENT.md documents the precedence.
const (
	// URLValuePath is the Helm value of an extension chart that holds the
	// in-cluster base URL of the API server, which the chart passes to the
	// extension as URLEnv.
	URLValuePath = "openeverest.url"

	// NamespaceValuePath is the Helm value of an extension chart that holds
	// the namespace core runs in, which the chart passes to the extension as
	// NamespaceEnv.
	NamespaceValuePath = "openeverest.namespace"

	// CABundleValuePath is reserved for the CA bundle that will verify the
	// API server's certificate. No chart or extension uses it yet.
	CABundleValuePath = "openeverest.caBundle"

	// DefaultServiceName and DefaultServicePort are the name and port of the
	// API server's Service when the core chart's values leave them alone,
	// and server TLS is off.
	DefaultServiceName = "openeverest-server"
	DefaultServicePort = 8080

	// workloadAudiencePrefix starts the default audience of the projected
	// ServiceAccount tokens extensions exchange at POST /v1/auth/token.
	workloadAudiencePrefix = "openeverest-workload:"
)

// DefaultURL returns the API server's in-cluster URL when core runs in
// namespace with the core chart's default Service: plain HTTP to
// DefaultServiceName on DefaultServicePort. It names the Service
// <name>.<namespace>.svc, which resolves whatever the cluster's domain is.
func DefaultURL(namespace string) string {
	return fmt.Sprintf("http://%s.%s.svc:%d", DefaultServiceName, namespace, DefaultServicePort)
}

// DefaultWorkloadAudience returns the audience the API server expects, unless
// its chart sets another, on the projected ServiceAccount tokens extensions
// exchange at POST /v1/auth/token, when core runs in namespace.
func DefaultWorkloadAudience(namespace string) string {
	return workloadAudiencePrefix + namespace
}

// CoreLocation is where an extension finds core, and where each part of it
// came from, so that its errors can say what to set.
type CoreLocation struct {
	// URL is the API server's base URL, scheme included, with no trailing
	// slash.
	URL string
	// URLFrom is URLEnv when that variable set URL, or empty when URL is
	// DefaultURL of Namespace.
	URLFrom string
	// Namespace is the namespace core runs in.
	Namespace string
	// NamespaceFrom is the variable that set Namespace: NamespaceEnv, or
	// PodNamespaceEnv when the extension assumes core runs beside it.
	NamespaceFrom string
}

// LocateCore works out where core is from the environment that getenv, such
// as os.Getenv, reads:
//
//   - the namespace is NamespaceEnv, or, when that is unset, the extension's
//     own namespace, PodNamespaceEnv;
//   - the URL is URLEnv, or, when that is unset, DefaultURL of that
//     namespace.
//
// Values are trimmed of surrounding spaces, and an empty value is unset. It
// fails, naming the variables and the Helm values to set, when it finds no
// namespace, or when URLEnv is not an http or https URL with a host. It
// never reads service-link variables and never assumes a namespace.
func LocateCore(getenv func(string) string) (CoreLocation, error) {
	var loc CoreLocation
	for _, env := range []string{NamespaceEnv, PodNamespaceEnv} {
		if ns := strings.TrimSpace(getenv(env)); ns != "" {
			loc.Namespace, loc.NamespaceFrom = ns, env
			break
		}
	}
	if loc.Namespace == "" {
		return CoreLocation{}, fmt.Errorf("the namespace OpenEverest runs in is unknown: set %s (Helm value %s), or %s to the namespace this extension runs in when OpenEverest runs there too",
			NamespaceEnv, NamespaceValuePath, PodNamespaceEnv,
		)
	}

	raw := strings.TrimSpace(getenv(URLEnv))
	if raw == "" {
		loc.URL = DefaultURL(loc.Namespace)
		return loc, nil
	}
	if err := checkURL(raw); err != nil {
		return CoreLocation{}, fmt.Errorf("%s %q (Helm value %s): %w", URLEnv, raw, URLValuePath, err)
	}
	loc.URL, loc.URLFrom = strings.TrimRight(raw, "/"), URLEnv
	return loc, nil
}

// checkURL accepts an absolute http or https URL with a host and no query or
// fragment.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("not a URL")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("must start with http:// or https://")
	case u.Host == "":
		return errors.New("has no host")
	case u.RawQuery != "" || u.Fragment != "":
		return errors.New("must not have a query or a fragment")
	}
	return nil
}

// URLHint is the sentence an extension adds to an error reaching the API
// server, such as a refused connection, a failed DNS lookup or a certificate
// it does not trust: where it looked, and what to set.
func (l CoreLocation) URLHint() string {
	if l.URLFrom == "" {
		return fmt.Sprintf("OpenEverest's API server was expected at %s, the default for OpenEverest in namespace %s (from %s); if it runs elsewhere, or serves TLS, set %s (Helm value %s) to its URL",
			l.URL, l.Namespace, l.NamespaceFrom, URLEnv, URLValuePath,
		)
	}
	return fmt.Sprintf("OpenEverest's API server was expected at %s (from %s); check %s (Helm value %s)",
		l.URL, l.URLFrom, URLEnv, URLValuePath,
	)
}

// AudienceHint is the sentence an extension adds to a 401 from
// POST /v1/auth/token: the audience it should project its ServiceAccount
// token with, and what sets it.
func (l CoreLocation) AudienceHint() string {
	return fmt.Sprintf("the API server accepts ServiceAccount tokens projected with the audience %s by default, for OpenEverest in namespace %s (from %s); if OpenEverest runs in another namespace, set %s (Helm value %s)",
		DefaultWorkloadAudience(l.Namespace), l.Namespace, l.NamespaceFrom, NamespaceEnv, NamespaceValuePath,
	)
}
