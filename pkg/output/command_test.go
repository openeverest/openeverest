// everest
// Copyright (C) 2023 Percona LLC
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

package output

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/commands/common"
)

func TestPrintErrorPretty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stderr")
	stderr, err := os.Create(path)
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = stderr
	t.Cleanup(func() { os.Stderr = original })

	PrintError(errors.New("first failure"), nil, true)
	PrintError(common.ErrExitWithError, nil, true)
	PrintError(errors.New("second failure"), nil, true)
	require.NoError(t, stderr.Close())

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, Failure("first failure")+Failure("second failure"), string(got))
}
