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

func runAllPhase() phase {
	return phase{
		name:  "run",
		short: "Run every phase in order, up to finalize",
		long: `run runs assess, plan, prepare, switch and adopt in order, and stops at the
first phase that fails, or before finalize, which it prints. It asks to
type the name of the kubeconfig context before switch, and again before the
first adoption, the point of no return.`,
		mutating: true,
		issue:    3921,
	}
}
