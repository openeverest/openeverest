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

func planPhase() phase {
	// plan chooses the provider releases as assess does, with the same
	// flags, to convert the databases for them.
	o := &providerOptions{}
	return phase{
		name:  "plan",
		short: "Write the v2 objects the upgrade will create, for review",
		long: `plan converts the DatabaseClusters, their backups and monitoring, and the
v1 accounts, settings and RBAC into the v2 objects the upgrade will create,
for the provider releases it chooses as assess does, and writes them to
the work directory for review, with lock.json, which pins the v2 charts the
upgrade installs. It changes nothing.`,
		flags: o.addFlags,
		issue: 3907,
	}
}
