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

package cli

import (
	"github.com/spf13/pflag"

	"github.com/openeverest/openeverest/api/v2/contract"
)

// AddOpenEverestNamespaceFlag adds --openeverest-namespace to flags, for a
// command that reaches OpenEverest through kubeconfig. Its value is read
// with cmd.Flag(FlagOpenEverestNamespace) and resolved by
// utils.OpenEverestNamespace.
func AddOpenEverestNamespaceFlag(flags *pflag.FlagSet) {
	flags.String(FlagOpenEverestNamespace, "",
		"Namespace OpenEverest runs in. If not set, uses the "+contract.NamespaceEnv+" env var, "+
			"else openeverest-system. Installs migrated from v1 run in everest-system")
}
