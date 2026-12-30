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

import "strings"

// Keys core and the provider runtime both set or read on the objects they
// share.
const (
	// ProviderLabel names the Provider that manages an Instance. The
	// provider runtime sets it when it picks the Instance up.
	ProviderLabel = "core.openeverest.io/provider"

	// ProviderFinalizer is the finalizer the provider runtime adds to an
	// Instance when it picks the Instance up, and removes once cleanup is
	// done. A provider built on a runtime from before the rename sets
	// LegacyProviderFinalizer instead.
	ProviderFinalizer = "core.openeverest.io/instance-cleanup"

	// DefinitionLabel names the definition a Secret or ConfigMap follows
	// within its source: a key of Provider.spec.secrets or
	// Provider.spec.configMaps, or an authentication mode of a
	// MonitoringClass or BackupStorageClass.
	DefinitionLabel = "openeverest.io/definition"
)

// ProviderStatusFieldOwner returns the server-side-apply field manager under
// which the runtime of the named provider writes the status it shares with
// other writers: the fields it owns on Instance.status, the Accepted
// condition of the BackupClasses the provider claims, and the contract
// version observed on its Provider.
func ProviderStatusFieldOwner(provider string) string {
	return "openeverest-provider/" + provider
}

// IsCoreKey reports whether a label, annotation or finalizer key is in a
// domain core reserves for itself: openeverest.io, a core API group or
// migration.openeverest.io. Extensions keep their private keys elsewhere,
// first-party providers under ProviderKeyPrefix and third-party extensions
// under a domain of their own.
func IsCoreKey(key string) bool {
	domain, _, found := strings.Cut(key, "/")
	if !found {
		return false
	}
	switch domain {
	case "openeverest.io",
		"core.openeverest.io",
		"backup.openeverest.io",
		"monitoring.openeverest.io",
		"extensions.openeverest.io",
		"migration.openeverest.io":
		return true
	}
	return false
}

// ProviderKeyPrefix returns the prefix of the private keys of the named
// first-party provider, <provider>.providers.openeverest.io/. provider is the
// name of its Provider, such as percona-server-mongodb.
func ProviderKeyPrefix(provider string) string {
	return provider + ".providers.openeverest.io/"
}
