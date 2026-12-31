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

package rbac

import (
	"encoding/json"
	"fmt"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"k8s.io/client-go/util/retry"
)

// A merge patch the RBAC handler checks is written pinned to the version of
// the object the checks ran against, so a change made in between can't ride
// in unchecked. A patch that names no version is documented as
// unconditional, so when the pin conflicts because something else wrote the
// object in between, such as a status update, the read, the checks and the
// pinned write run again on the new version, a bounded number of times. A
// patch that names a version is conditional on it and is never retried: a
// stale one fails with 409.

// patchPinned runs attempt, which reads the object, checks the patch against
// it and writes the patch pinned to version, or to the version it read when
// version is empty. attempt is retried on a conflict only when the patch
// names no version.
func patchPinned[T any](patch []byte, attempt func(version string) (T, error)) (T, error) {
	if version := patchResourceVersion(patch); version != "" {
		return attempt(version)
	}
	var result T
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var err error
		result, err = attempt("")
		return err
	})
	return result, err
}

// pinResourceVersion returns patch with metadata.resourceVersion set to
// version, or to stored when version is empty.
func pinResourceVersion(patch []byte, version, stored string) ([]byte, error) {
	if version == "" {
		version = stored
	}
	pin, err := json.Marshal(map[string]any{"metadata": map[string]any{"resourceVersion": version}})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal resource version: %w", err)
	}
	pinned, err := jsonpatch.MergePatch(patch, pin)
	if err != nil {
		return nil, fmt.Errorf("failed to pin resource version: %w", err)
	}
	return pinned, nil
}

// patchResourceVersion returns the metadata.resourceVersion a merge patch
// names, or "" when it names none: a version set to null or "" names none.
// A patch that can't be read names none; the merge onto the stored object
// rejects it.
func patchResourceVersion(patch []byte) string {
	var doc struct {
		Metadata *struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(patch, &doc); err != nil || doc.Metadata == nil {
		return ""
	}
	return doc.Metadata.ResourceVersion
}
