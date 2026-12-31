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

package instance

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/openeverest/openeverest/client/v2"
	"github.com/openeverest/openeverest/v2/internal/cli"
)

// serverPopulatedMetadata returns the metadata fields the API server fills
// in. A manifest committed with them is not the user's desired state: a
// stale resourceVersion or uid makes the next apply conflict, and committed
// managedFields break the next server-side apply.
func serverPopulatedMetadata() []string {
	return []string{"managedFields", "uid", "resourceVersion", "creationTimestamp", "generation"}
}

// writeManifest writes inst as a manifest ready to commit to Git: the
// object the server returned without status and without the metadata fields
// the server populates. Everything else, labels, annotations and the whole
// spec included, is written as the server returned it.
func writeManifest(w io.Writer, inst *client.Instance, asYAML bool) error {
	manifest, err := manifestOf(inst)
	if err != nil {
		return err
	}
	if err := cli.Encode(w, manifest, asYAML); err != nil {
		return fmt.Errorf("failed to encode instance: %w", err)
	}
	return nil
}

// manifestOf returns inst as a generic object with status and the
// server-populated metadata removed. It goes through JSON so that a zero
// creationTimestamp, which metav1.ObjectMeta always marshals, is dropped too.
func manifestOf(inst *client.Instance) (map[string]any, error) {
	raw, err := json.Marshal(inst)
	if err != nil {
		return nil, fmt.Errorf("failed to encode instance: %w", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("failed to decode instance: %w", err)
	}
	delete(manifest, "status")
	if metadata, ok := manifest["metadata"].(map[string]any); ok {
		for _, key := range serverPopulatedMetadata() {
			delete(metadata, key)
		}
	}
	return manifest, nil
}
