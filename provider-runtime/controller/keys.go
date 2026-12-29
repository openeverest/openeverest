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

package controller

import "github.com/openeverest/openeverest/api/v2/contract"

// PrivateKey returns the key of a label, annotation or finalizer private to
// the named provider: <provider>.providers.openeverest.io/<name>. provider
// is the name of its Provider, such as percona-postgresql, and name the
// key's name within that prefix, such as repo-slot.
//
// openeverest.io/ and the domains of the core API groups belong to core
// (contract.IsCoreKey): a first-party provider keeps every key of its own
// under this prefix, and a third-party provider under a domain of its own.
func PrivateKey(provider, name string) string {
	return contract.ProviderKeyPrefix(provider) + name
}
