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

package inventory

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOperationInProgress(t *testing.T) {
	t.Parallel()

	// The states of each kind, from v1 1.17.1, and whether v1 is still
	// working on an object in that state.
	testCases := []struct {
		kind   string
		states map[string]bool
		// inProgress reports whether an object of kind in state, being
		// deleted or not, is in progress.
		inProgress func(state string, deleting bool) bool
	}{
		{
			kind: "DatabaseClusterBackup",
			states: map[string]bool{
				"": true, "Starting": true, "Running": true, "Deleting": true,
				"Succeeded": false, "Failed": false,
			},
			inProgress: func(state string, deleting bool) bool {
				b := DatabaseClusterBackup{Operation: Operation{State: state, Deleting: deleting}}
				return b.InProgress()
			},
		},
		{
			kind: "DatabaseClusterRestore",
			states: map[string]bool{
				"": true, "Starting": true, "Restoring": true,
				"Succeeded": false, "Failed": false, "Unknown": false,
			},
			inProgress: func(state string, deleting bool) bool {
				r := DatabaseClusterRestore{Operation: Operation{State: state, Deleting: deleting}}
				return r.InProgress()
			},
		},
		{
			kind: "DataImportJob",
			states: map[string]bool{
				"": true, "Pending": true, "Running": true, "Error": true,
				"Succeeded": false, "Failed": false,
			},
			inProgress: func(state string, deleting bool) bool {
				j := DataImportJob{Operation: Operation{State: state, Deleting: deleting}}
				return j.InProgress()
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			for state, want := range tc.states {
				assert.Equal(t, want, tc.inProgress(state, false), "state %q", state)
				assert.True(t, tc.inProgress(state, true), "state %q, being deleted", state)
			}
		})
	}
}
