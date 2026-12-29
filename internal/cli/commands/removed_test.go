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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // rootCmd.Find initialises the shared root command.
func TestRemovedCommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{args: []string{"install", "--namespaces", "everest", "--skip-wizard"}, want: []string{"Helm", docsInstallURL}},
		{args: []string{"upgrade", "--version", "1.10.0"}, want: []string{"Helm", docsUpgradeURL}},
		{args: []string{"uninstall", "-y"}, want: []string{"Helm", docsUninstallURL}},
		{args: []string{"namespaces", "add", "everest", "--take-ownership"}, want: []string{"any namespace", "kubectl create namespace"}},
		{args: []string{"status"}, want: []string{"helm status", "kubectl get pods"}},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			cmd, args, err := rootCmd.Find(tc.args)
			require.NoError(t, err)
			assert.Equal(t, tc.args[0], cmd.Name())
			assert.True(t, cmd.Hidden, "removed commands stay out of --help")
			assert.True(t, cmd.DisableFlagParsing, "the old flags must not fail first with an unknown flag")

			err = cmd.RunE(cmd, args)
			require.Error(t, err)
			for _, w := range tc.want {
				assert.Contains(t, err.Error(), w)
			}
		})
	}
}
