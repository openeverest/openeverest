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

package ledger

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/v1test"
)

// TestNoV2FinalizerIsV1s fails when a finalizer of v2 is one switch tells
// for v1's and strips: v1's group, everest.percona.com, means v1 only.
func TestNoV2FinalizerIsV1s(t *testing.T) {
	t.Parallel()
	finalizers := v1test.V2Finalizers(t)
	assert.Contains(t, finalizers, "backup.openeverest.io/backup-cleanup", "the provider runtime's are read")
	for _, f := range finalizers {
		assert.False(t, isFinalizerSwitchStrips(f, false), "switch would strip v2's finalizer %s", f)
		assert.False(t, isFinalizerSwitchStrips(f, true), "switch would strip v2's finalizer %s from a backup", f)
	}
}
