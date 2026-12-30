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

package v1test

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/api/v2/contract"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
)

// finalizerSources are the files, from the repository's root, that
// declare v2 finalizers unexported, as name = "<finalizer>" or
// name <type> = "<finalizer>", with Finalizer in the name.
//
//nolint:gochecknoglobals // read-only
var finalizerSources = []string{
	"provider-runtime/reconciler/finalizers.go",
	"internal/controller/backup/backupstorage_controller.go",
}

// finalizerDecl matches the declaration of an unexported finalizer.
var finalizerDecl = regexp.MustCompile(`(?m)^\s*\w*[Ff]inalizer\w*(?:\s+\w+)?\s*=\s*"([^"]+)"`)

// V2Finalizers returns the finalizers OpenEverest v2 puts on objects:
// core's, the provider runtime's, and core's in-use protections.
func V2Finalizers(t *testing.T) []string {
	t.Helper()
	out := []string{
		contract.ProviderFinalizer,
		common.OpenEverestInUseProtectionFinalizer,
		monitoringv1.InUseProtectionFinalizer,
	}
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	for _, src := range finalizerSources {
		b, err := os.ReadFile(filepath.Join(root, src)) //nolint:gosec // a file of the repository
		require.NoError(t, err)
		m := finalizerDecl.FindAllStringSubmatch(string(b), -1)
		require.NotEmpty(t, m, "%s declares no finalizer", src)
		for _, f := range m {
			out = append(out, f[1])
		}
	}
	return out
}
