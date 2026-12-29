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

package commands

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/cli/skew"
	"github.com/openeverest/openeverest/v2/internal/version"
)

func TestVersionInfo(t *testing.T) {
	t.Parallel()

	server := "v2.1.0"
	v := versionInfo{
		Info:             version.Info{ProjectName: "openeverest", Version: "v2.0.0", FullCommit: "abc", ServerVersion: &server},
		SupportedServers: &skew.Range{Lowest: skew.Release{Major: 2}, Highest: skew.Release{Major: 2, Minor: 1}},
	}
	assert.Equal(t, `ProjectName: openeverest
Version: v2.0.0
FullCommit: abc
Supported servers: 2.0 to 2.1
ServerVersion: v2.1.0`, v.String())

	b, err := json.Marshal(v)
	require.NoError(t, err)
	assert.JSONEq(t, `{"projectName":"openeverest","version":"v2.0.0","fullCommit":"abc","serverVersion":"v2.1.0",
		"supportedServers":{"lowest":"2.0","highest":"2.1"}}`, string(b))

	// A development build has no range.
	v.SupportedServers = nil
	assert.NotContains(t, v.String(), "Supported servers")
}
