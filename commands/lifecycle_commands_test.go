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

package commands

import "testing"

func TestV1LifecycleCommandsAreNotExposed(t *testing.T) {
	t.Parallel()

	unsupported := map[string]bool{
		"install":   true,
		"upgrade":   true,
		"uninstall": true,
	}

	for _, command := range rootCmd.Commands() {
		if unsupported[command.Name()] {
			t.Errorf("v1 lifecycle command %q must not be exposed by the v2 CLI", command.Name())
		}
	}
}
