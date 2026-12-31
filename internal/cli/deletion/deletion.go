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

// Package deletion holds the plumbing shared by every `<resource> delete`
// command.
package deletion

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/cli/output"
	"github.com/openeverest/openeverest/v2/internal/cli/wait"
)

// GoneCondition returns a wait.Condition for a delete-poll: nil means the
// resource is gone (Succeeded); a non-nil value is Pending, with its
// message computed by pendingMsg (which may inspect the live object, e.g.
// to report phase/progress).
func GoneCondition[T any](goneMsg string, pendingMsg func(*T) string) wait.Condition[*T] {
	return func(v *T) (wait.Outcome, string) {
		if v == nil {
			return wait.Succeeded, goneMsg
		}
		return wait.Pending, pendingMsg(v)
	}
}

// GonePoll builds a wait.PollFunc for a delete-poll around fetch: a 404 means
// the resource is gone (nil, nil). Everything else is classified the same way
// every polling command is, via wait.FetchPoll.
func GonePoll[T any](
	kind, name string,
	fetch func(ctx context.Context) (statusCode int, statusText string, body *T, err error),
) wait.PollFunc[*T] {
	return wait.FetchPoll(kind, name, wait.NotFoundIsSuccess, fetch)
}

// CheckDeleteResponse maps a DELETE response's status to (alreadyGone, error):
// 404 is --ignore-not-found success or "not found"; other non-2xx uses errBody.
func CheckDeleteResponse(status int, statusText, kind, name, namespace string, ignoreNotFound bool, errBody func() (string, bool)) (bool, error) {
	switch {
	case status == http.StatusNotFound:
		if !ignoreNotFound {
			return false, fmt.Errorf("%s %q not found in namespace %q", kind, name, namespace)
		}
		return true, nil
	case status != http.StatusOK && status != http.StatusNoContent:
		if msg, ok := errBody(); ok {
			return false, fmt.Errorf("server error: %s", msg)
		}
		return false, fmt.Errorf("unexpected response deleting %s: %s", kind, statusText)
	default:
		return false, nil
	}
}

// EmitDeleted prints success: a line in pretty mode, JSON/YAML otherwise.
func EmitDeleted(pretty, asYAML bool, kind, name, namespace string) error {
	if pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("%s %q deleted", titleFirst(kind), name))
		return nil
	}
	return writeResult(name, namespace, true, asYAML)
}

// EmitAlreadyGone reports a --ignore-not-found short-circuit: nothing was
// deleted, so "deleted" must stay false — it should only ever mean this
// run actually deleted something.
func EmitAlreadyGone(pretty, asYAML bool, kind, name, namespace string) error {
	if pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Info("%s %q not found in namespace %q; nothing to delete", titleFirst(kind), name, namespace))
		return nil
	}
	return writeResult(name, namespace, false, asYAML)
}

// EmitWaitSucceeded prints the --wait completion line: a line in pretty
// mode, JSON/YAML otherwise. Wording ("is deleted") deliberately differs from
// EmitDeleted's ("deleted") — this is reported after waiting *for* the
// resource to become gone, not immediately after issuing the delete.
func EmitWaitSucceeded(pretty, asYAML bool, kind, name, namespace string) error {
	if pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("%s %q is deleted", titleFirst(kind), name))
		return nil
	}
	return writeResult(name, namespace, true, asYAML)
}

// EmitDryRun reports a delete previewed with --dry-run (mode is client or
// server): nothing was deleted, so "deleted" stays false.
func EmitDryRun(pretty, asYAML bool, mode, kind, name, namespace string) error {
	if pretty {
		if mode == cli.DryRunServer {
			_, _ = fmt.Fprint(os.Stdout, output.Success("Dry run for deleting %s %q accepted by the server, nothing deleted", kind, name))
		} else {
			_, _ = fmt.Fprint(os.Stdout, output.Info("Dry run for deleting %s %q in namespace %q, nothing sent", kind, name, namespace))
		}
		return nil
	}
	return writeResult(name, namespace, false, asYAML)
}

func writeResult(name, namespace string, deleted, asYAML bool) error {
	result := struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Deleted   bool   `json:"deleted"`
	}{Name: name, Namespace: namespace, Deleted: deleted}
	if err := cli.Encode(os.Stdout, result, asYAML); err != nil {
		return fmt.Errorf("failed to encode delete result: %w", err)
	}
	return nil
}

func titleFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
