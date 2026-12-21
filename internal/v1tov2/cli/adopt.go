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

import "github.com/spf13/cobra"

func adoptPhase() phase {
	return phase{
		name:  "adopt",
		use:   "adopt [<namespace>/<name>...]",
		short: "Hand each database over to its v2 provider",
		long: `adopt creates the v2 Instance of each database given, or of every database
with --all, waits for its provider to take over the existing Percona
cluster, and checks that the cluster, its volumes and its credentials were
kept. Once a database is adopted, rollback to v1 is no longer available.`,
		args:     cobra.ArbitraryArgs,
		mutating: true,
		issue:    3920,
	}
}
