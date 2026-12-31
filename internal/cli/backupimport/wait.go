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
	"context"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli/wait"
)

// backupImportCondition maps Succeeded/Failed to terminal outcomes and
// everything else to Pending. Error is deliberately non-terminal: the
// provider retries the import with backoff. Its message goes along with the
// state, so a wait that cannot succeed (say, on wrong credentials) shows why.
func backupImportCondition(bi *client.BackupImport) (wait.Outcome, string) {
	switch bi.Status.State {
	case backupv1.BackupImportStateSucceeded:
		return wait.Succeeded, string(bi.Status.State)
	case backupv1.BackupImportStateFailed:
		return wait.Failed, withMessage("backup import entered the Failed state", bi.Status.Message)
	case backupv1.BackupImportStatePending, backupv1.BackupImportStateRunning, backupv1.BackupImportStateError:
	}
	return wait.Pending, withMessage(dashIfEmpty(string(bi.Status.State)), bi.Status.Message)
}

func withMessage(text, message string) string {
	if message == "" {
		return text
	}
	return text + ": " + message
}

// newBackupImportPoll returns a PollFunc for the backup import; a 404 is
// terminal, since the import is expected to exist until it completes.
func newBackupImportPoll(c *client.ClientWithResponses, cluster, namespace, name string) wait.PollFunc[*client.BackupImport] {
	return wait.FetchPoll("backup import", name, wait.NotFoundTerminal,
		func(ctx context.Context) (int, string, *client.BackupImport, error) {
			resp, err := c.GetBackupImportWithResponse(ctx, cluster, namespace, name)
			if err != nil {
				return 0, "", nil, err
			}
			statusText := resp.Status()
			if msg, ok := getErrorMessage(resp); ok {
				statusText = msg
			}
			return resp.StatusCode(), statusText, resp.JSON200, nil
		})
}
