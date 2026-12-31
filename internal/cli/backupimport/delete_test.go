// everest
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

package backupimport

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/openeverest/openeverest/v2/internal/cli/confirm"
)

func TestDelete(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		getStatus      int
		deleteStatus   int
		deleteBody     string
		noYes          bool
		ignoreNotFound bool
		wantDeletes    int32
		wantErrorIs    error
		wantError      string
	}{
		{
			name:         "deletes an existing import",
			getStatus:    http.StatusOK,
			deleteStatus: http.StatusNoContent,
			wantDeletes:  1,
		},
		{
			// The server answers 204 here, so the CLI has to find out itself.
			name:         "a missing import is an error",
			getStatus:    http.StatusNotFound,
			deleteStatus: http.StatusNoContent,
			wantError:    `backup import "old-cluster" not found in namespace "everest"`,
		},
		{
			name:           "a missing import with --ignore-not-found needs no confirmation",
			getStatus:      http.StatusNotFound,
			noYes:          true,
			ignoreNotFound: true,
		},
		{
			name:        "needs --yes without a terminal",
			getStatus:   http.StatusOK,
			noYes:       true,
			wantErrorIs: confirm.ErrNonInteractive,
		},
		{
			name:         "deletes without the read grant",
			getStatus:    http.StatusForbidden,
			deleteStatus: http.StatusNoContent,
			wantDeletes:  1,
		},
		{
			name:         "a missing delete grant",
			getStatus:    http.StatusOK,
			deleteStatus: http.StatusForbidden,
			deleteBody:   message("missing backup-imports:delete"),
			wantDeletes:  1,
			wantError:    "server error: missing backup-imports:delete",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var deletes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("GET "+importPath, func(w http.ResponseWriter, _ *http.Request) {
				respond(w, tc.getStatus, succeededImport)
			})
			mux.HandleFunc("DELETE "+importPath, func(w http.ResponseWriter, _ *http.Request) {
				deletes.Add(1)
				respond(w, tc.deleteStatus, tc.deleteBody)
			})

			opts := DeleteOptions{
				Name:           "old-cluster",
				Namespace:      "everest",
				Cluster:        "main",
				Yes:            !tc.noYes,
				IgnoreNotFound: tc.ignoreNotFound,
				IsTerminal:     func() bool { return false },
			}

			err := NewDeleter(Config{Pretty: true}, zap.NewNop().Sugar()).Run(t.Context(), opts, newServer(t, mux))

			switch {
			case tc.wantErrorIs != nil:
				require.ErrorIs(t, err, tc.wantErrorIs)
			case tc.wantError != "":
				require.EqualError(t, err, tc.wantError)
			default:
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantDeletes, deletes.Load())
		})
	}
}
