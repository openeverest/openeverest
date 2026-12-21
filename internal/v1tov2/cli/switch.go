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

func switchPhase() phase {
	return phase{
		name:  "switch",
		short: "Replace the v1 control plane with v2; databases keep running",
		long: `switch removes the v1 control plane without deleting any database, then
installs OpenEverest v2 and the providers that take over the engines in use.
The databases keep running, unmanaged, until adopt hands them over. Until
the first adoption, rollback restores v1.`,
		mutating: true,
		issue:    3918,
	}
}
