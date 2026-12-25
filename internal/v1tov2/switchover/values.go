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

package switchover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/convert/platform"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/helmx"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// exportReleasesDir is where prepare exports the record Secret of each v1
// release revision, as JSON: export/releases/<ns>/<name>/v<rev>.json.
const exportReleasesDir = "export/releases"

// v1Values returns the values the main v1 release was installed with, as
// given (not merged with the chart's): from its record Secret while it
// exists, from the export once remove-v1-release deleted it.
func v1Values(ctx context.Context, sc *steps.Context, l *state.Ledger) (map[string]any, error) {
	if len(l.V1Releases) == 0 {
		return make(map[string]any), nil
	}
	main := l.V1Releases[0]
	record, err := liveRecord(ctx, sc, main)
	if err != nil {
		return nil, err
	}
	if record == nil {
		if record, err = exportedRecord(sc.Workdir, main); err != nil {
			return nil, err
		}
	}
	rel, err := helmx.ReleaseFromRecord(record)
	if err != nil {
		return nil, err
	}
	if rel.Config == nil {
		return make(map[string]any), nil
	}
	return rel.Config, nil
}

// liveRecord returns the record Secret of the revision of rel that the
// ledger records, nil when it is gone.
func liveRecord(ctx context.Context, sc *steps.Context, rel state.ReleaseRecord) (*corev1.Secret, error) {
	for _, r := range rel.Records {
		if r.Kind != kindSecret {
			continue
		}
		u, err := getRecorded(ctx, sc.Client, r)
		if err != nil {
			return nil, err
		}
		if u == nil {
			continue
		}
		s := &corev1.Secret{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, s); err != nil {
			return nil, fmt.Errorf("read %s: %w", r, err)
		}
		if rev, ok := revisionOf(s); ok && rev == rel.Revision {
			return s, nil
		}
	}
	return nil, nil //nolint:nilnil // gone: the export has it
}

// exportedRecord returns the record Secret of the revision of rel that
// prepare exported.
func exportedRecord(workdir string, rel state.ReleaseRecord) (*corev1.Secret, error) {
	path := filepath.Join(workdir, filepath.FromSlash(exportReleasesDir), rel.Namespace, rel.Name, fmt.Sprintf("v%d.json", rel.Revision))
	b, err := os.ReadFile(path) //nolint:gosec // the work directory the user chose.
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("the record of the v1 release %s/%s is gone, and the export has no copy of it (%s)", rel.Namespace, rel.Name, path)
		}
		return nil, err
	}
	record := &corev1.Secret{}
	if err := json.Unmarshal(b, record); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return record, nil
}

func revisionOf(s *corev1.Secret) (int, bool) {
	var rev int
	if _, err := fmt.Sscan(s.Labels["version"], &rev); err != nil {
		return 0, false
	}
	return rev, true
}

// keyServer is the values key of the server, in v1 and v2 alike.
const (
	keyServer = "server"
	keyTLS    = "tls"
)

// serverTLS returns whether v1 serves HTTPS, and the name of its
// certificate's Secret.
func serverTLS(v1 map[string]any) (bool, string) {
	enabled := lookup(v1, []string{keyServer, keyTLS, "enabled"})
	on, _ := enabled.(bool)
	name := lookup(v1, []string{keyServer, keyTLS, "secret", "name"})
	s, _ := name.(string)
	if s == "" {
		s = platform.DefaultServerTLSSecretName
	}
	return on, s
}

// certificateCreated reports whether v1's chart created the server's
// certificate with cert-manager.
func certificateCreated(v1 map[string]any) bool {
	create := lookup(v1, []string{keyServer, keyTLS, "certificate", "create"})
	on, _ := create.(bool)
	return on
}

// lookup returns the value at path in m, nil if there is none.
func lookup(m map[string]any, path []string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := asMap(cur)
		if !ok {
			return nil
		}
		if cur, ok = mm[p]; !ok {
			return nil
		}
	}
	return cur
}

func asMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case chartutil.Values:
		return m, true
	default:
		return nil, false
	}
}
