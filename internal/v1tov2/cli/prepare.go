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

func preparePhase() phase {
	return phase{
		name:  "prepare",
		short: "Export the v1 state the upgrade and a rollback need",
		long: `prepare checks that nothing blocks the upgrade and that each database has a
recent backup, then exports the v1 state to the cluster and the work
directory: what switch carries over to v2, and what a rollback restores.
It changes nothing v1 runs on.`,
		mutating: true,
		issue:    3917,
	}
}
