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

package platform

import (
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// keyServer is the values key of the server, in v1 and v2 alike.
const keyServer = "server"

// CarriedValues are the values of the v1 chart that the v2 chart has under
// the same keys and meaning, and that switch carries over: how the server
// is exposed and run, but for those of leftValues. The platform objects
// carry the accounts, the JWT key, the RBAC policy and OIDC over, rather
// than values.
func CarriedValues() [][]string {
	return [][]string{
		{keyServer, "tls"},
		{keyServer, "service"},
		{keyServer, "resources"},
		{keyServer, "env"},
		{keyServer, "apiRequestsRateLimit"},
		{keyServer, "nodeSelector"},
		{keyServer, "tolerations"},
		{keyServer, "affinity"},
		{keyServer, "topologySpreadConstraints"},
		{"ingress"},
		{"compatibility"},
	}
}

// tlsCertsPath is the certificate v1's chart rendered into the server's TLS
// Secret, which switch hands over with the platform objects, by name
// (keptNames), certificate and type as they are. v2's chart has no such
// value: it never renders that Secret, and its schema refuses the value.
func tlsCertsPath() []string { return []string{keyServer, "tls", "secret", "certs"} }

// servicePortPath is the port of v1's server, on which its Service exposed
// it without TLS; with TLS, the Service exposed it on 443. v2's
// server.service.port is the Service's port, which defaults to 443 with TLS.
func servicePortPath() []string { return []string{keyServer, "service", "port"} }

func tlsEnabledPath() []string { return []string{keyServer, "tls", "enabled"} }

// leftValues returns the paths, under CarriedValues, that CoreValues
// leaves out of the v1 values v1.
func leftValues(v1 map[string]any) [][]string {
	left := [][]string{tlsCertsPath()}
	if tlsOn(v1) {
		left = append(left, servicePortPath())
	}
	return left
}

// tlsOn reports whether values turn the server's TLS on.
func tlsOn(values map[string]any) bool {
	on, _ := lookupValue(values, tlsEnabledPath())
	b, _ := on.(bool)
	return b
}

// keptNames are the values that name what a migrated install keeps from
// v1, with v1's defaults: the server's Service, which switch hands over in
// place, and its TLS Secret, which it hands over with the platform
// objects. v2's chart defaults to openeverest-server and
// openeverest-server-tls, so CoreValues sets v1's names when v1's values
// don't.
func keptNames() []struct {
	path []string
	v1   string
} {
	return []struct {
		path []string
		v1   string
	}{
		{[]string{keyServer, "service", "name"}, names.DefaultServerService},
		{[]string{keyServer, "tls", "secret", "name"}, names.DefaultServerTLSSecret},
	}
}

// The ports of the server's Service in v1's chart and v2's alike, without
// TLS and with it.
const (
	defaultServerPort    = 8080
	defaultServerTLSPort = 443
)

// pluginHubURLPath is the core chart's value that tells the Plugin Hub
// where the server is (contract.URLValuePath, under the plugin-hub
// sub-chart). Unset, the Plugin Hub looks for v2's default Service,
// openeverest-server on 8080, which a migrated install doesn't have.
func pluginHubURLPath() []string { return []string{"plugin-hub", "openeverest", "url"} }

// serverURL returns the in-cluster URL of the server's Service that the v2
// values name, as <name>.<namespace>.svc, which resolves whatever the
// cluster's domain is: https on 443 with TLS, where v2's chart exposes it
// (leftValues drops v1's port then), and http on the Service's port
// otherwise.
func serverURL(values map[string]any) string {
	name, _ := lookupValue(values, []string{keyServer, "service", "name"})
	host := fmt.Sprintf("%v.%s.svc", name, SystemNamespace)
	if tlsOn(values) {
		return "https://" + host
	}
	port := any(defaultServerPort)
	if p, ok := lookupValue(values, servicePortPath()); ok {
		port = p
	}
	return "http://" + net.JoinHostPort(host, fmt.Sprint(port))
}

// pluginHubTLSNotice says, for v1 values that turn the server's TLS on, that
// the Plugin Hub can't verify the server's certificate at the URL CoreValues
// gives it, and what to set instead; it returns "" without TLS. CoreValues
// still writes that URL, so that the core chart renders (it refuses server
// TLS with no Plugin Hub URL) and the Plugin Hub's errors name the value;
// once the core chart takes a CA bundle, the URL is right as it is.
func pluginHubTLSNotice(v1 map[string]any) string {
	if !tlsOn(v1) {
		return ""
	}
	out, _ := CoreValues(v1)
	example := "https://<your Ingress host>"
	if host := ingressHost(v1); host != "" {
		example = "https://" + host + " (v1's Ingress host)"
	}
	return fmt.Sprintf("v1's server serves HTTPS, so the Plugin Hub is pointed at %s (%s), but it trusts the system roots only "+
		"and no public CA issues certificates for in-cluster *.svc names, so it can't verify the server's certificate: "+
		"after switch, helm upgrade the core release with --reset-then-reuse-values (Helm 3.14 or later) and --set %s=<a URL of the server with a publicly "+
		"trusted certificate>, such as %s, or with --set plugins.hub.enabled=false",
		serverURL(out), strings.Join(pluginHubURLPath(), "."), strings.Join(pluginHubURLPath(), "."), example)
}

// ingressHost returns the first host of v1's Ingress, when v1's values turn
// it on.
func ingressHost(v1 map[string]any) string {
	if on, _ := lookupValue(v1, []string{"ingress", "enabled"}); on != true {
		return ""
	}
	hosts, _ := lookupValue(v1, []string{"ingress", "hosts"})
	list, _ := hosts.([]any)
	if len(list) == 0 {
		return ""
	}
	first, _ := asValues(list[0])
	host, _ := first["host"].(string)
	return host
}

// ChangedValues returns a note for each v1 value that the migrated install
// uses differently, from the values the v1 release named
// ("<namespace>/<name>") was installed with: with server TLS, the Plugin Hub
// can't verify the server's certificate (pluginHubTLSNotice).
func ChangedValues(release string, v1 map[string]any) []Note {
	notice := pluginHubTLSNotice(v1)
	if notice == "" {
		return nil
	}
	return []Note{{Object: "Helm release " + release, Field: strings.Join(tlsEnabledPath(), "."), Message: notice}}
}

// CoreValues returns the values to install the v2 core chart with, from
// the values v1 was installed with (as given, not merged with the chart's),
// and the paths of the v1 values it leaves out, sorted. plan notes those,
// and switch prints them.
func CoreValues(v1 map[string]any) (map[string]any, []string) {
	out := make(map[string]any)
	for _, path := range CarriedValues() {
		v, ok := lookupValue(v1, path)
		if !ok {
			continue
		}
		setValue(out, path, v)
	}
	left := leftValues(v1)
	for _, path := range left {
		deleteOwnValue(out, path)
	}
	for _, k := range keptNames() {
		if _, ok := lookupValue(v1, k.path); !ok {
			setOwnValue(out, k.path, k.v1)
		}
	}
	setValue(out, pluginHubURLPath(), serverURL(out))
	// v1's telemetry is a switch, v2's an object.
	if t, ok := v1["telemetry"].(bool); ok {
		setValue(out, []string{"telemetry", "enabled"}, t)
	}
	var dropped []string
	walkValues(v1, nil, func(path []string) {
		for _, l := range left {
			if hasPrefix(path, l) {
				dropped = append(dropped, strings.Join(path, "."))
				return
			}
		}
		for _, c := range CarriedValues() {
			if hasPrefix(path, c) {
				return
			}
		}
		if len(path) == 1 && path[0] == "telemetry" {
			return
		}
		dropped = append(dropped, strings.Join(path, "."))
	})
	slices.Sort(dropped)
	return out, dropped
}

// DroppedValues returns a note for each value that CoreValues leaves out
// of v1, the values the v1 release named ("<namespace>/<name>") was
// installed with.
func DroppedValues(release string, v1 map[string]any) []Note {
	_, dropped := CoreValues(v1)
	out := make([]Note, 0, len(dropped))
	for _, path := range dropped {
		out = append(out, Note{Object: "Helm release " + release, Field: path, Message: droppedValueReason(path)})
	}
	return out
}

// droppedValueReason says why switch doesn't carry the v1 value at path
// over.
func droppedValueReason(path string) string {
	switch {
	case strings.HasPrefix(path, strings.Join(tlsCertsPath(), ".")+"."):
		return "v2's chart takes no certificate in its values: the certificate stays in v1's TLS Secret, which switch hands " +
			"over as it is and v2's server.tls.secret.name names; to change it later, update that Secret, or use cert-manager " +
			"with server.tls.certificate.create"
	case path == strings.Join(servicePortPath(), "."):
		return "with TLS on, v1's Service exposed the server on 443 whatever its port, and v2's does too"
	}
	top, _, _ := strings.Cut(path, ".")
	switch top {
	case "operator":
		return "the Everest operator it configures is gone in v2, where each provider runs its database operator: " +
			"set the provider chart's values instead, after the migration, if it needs the same"
	case "proxy":
		return "v2's chart has no proxy values: to keep using the HTTP proxy, set HTTP_PROXY, HTTPS_PROXY and NO_PROXY " +
			"in the core chart's server.env, and in the env of the providers' operators, after switch"
	case "versionMetadataURL":
		return "v2 has no version service: each provider publishes the engine versions it supports, " +
			"so nothing replaces it"
	case "pmm", "pmm3":
		return "v2's chart doesn't install PMM: install it with Percona's chart, percona/pmm, if you need one"
	default:
		return "v2's chart has no such value, so switch doesn't carry it over"
	}
}

func lookupValue(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, p := range path {
		mm, ok := asValues(cur)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func asValues(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case chartutil.Values:
		return m, true
	default:
		return nil, false
	}
}

func setValue(m map[string]any, path []string, v any) {
	for _, p := range path[:len(path)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = make(map[string]any)
			m[p] = next
		}
		m = next
	}
	m[path[len(path)-1]] = v
}

// setOwnValue sets path in m to v like setValue, but copies the objects on
// the way, which may be v1's own: CoreValues carries them over as they are.
func setOwnValue(m map[string]any, path []string, v any) {
	for _, p := range path[:len(path)-1] {
		cur, _ := asValues(m[p])
		next := maps.Clone(cur)
		if next == nil {
			next = make(map[string]any)
		}
		m[p] = next
		m = next
	}
	m[path[len(path)-1]] = v
}

// deleteOwnValue removes path from m, copying the objects on the way like
// setOwnValue, and the objects it leaves empty.
func deleteOwnValue(m map[string]any, path []string) {
	if len(path) == 1 {
		delete(m, path[0])
		return
	}
	cur, ok := asValues(m[path[0]])
	if !ok {
		return
	}
	next := maps.Clone(cur)
	deleteOwnValue(next, path[1:])
	if len(next) == 0 {
		delete(m, path[0])
		return
	}
	m[path[0]] = next
}

func hasPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

// walkValues calls f with the path of each leaf of m; an object is a leaf
// when it is empty.
func walkValues(m map[string]any, prefix []string, f func([]string)) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		path := append(slices.Clone(prefix), k)
		if child, ok := asValues(m[k]); ok && len(child) > 0 {
			walkValues(child, path, f)
			continue
		}
		f(path)
	}
}
