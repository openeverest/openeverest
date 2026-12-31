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
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/internal/cli"
)

// bareEverest matches "Everest" without "Open" in front.
var bareEverest = regexp.MustCompile(`(^|[^A-Za-z])Everest`)

//nolint:paralleltest // the root command is shared.
func TestRootHelp(t *testing.T) {
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	t.Cleanup(func() { rootCmd.SetOut(nil) })
	require.NoError(t, rootCmd.Help())
	help := out.String()

	api := strings.Index(help, "API commands (preview):")
	admin := strings.Index(help, "Administration through kubeconfig:")
	require.NotEqual(t, -1, api, help)
	require.NotEqual(t, -1, admin, help)
	for _, name := range []string{"auth", "instance", "backup", "backup-class", "backup-import", "backup-storage", "restore", "provider"} {
		at := strings.Index(help, "\n  "+name+" ")
		assert.True(t, api < at && at < admin, "%s is listed under the API commands", name)
	}
	for _, name := range []string{"accounts", "settings", "version"} {
		assert.Greater(t, strings.Index(help, "\n  "+name+" "), admin, "%s is listed under the administration commands", name)
	}
	for _, removed := range []string{"install", "upgrade", "uninstall", "namespaces", "status"} {
		assert.NotContains(t, help, "\n  "+removed+" ")
	}
	assert.NotContains(t, help, "Percona")
	assert.NotRegexp(t, bareEverest, help)
}

// TestHelpText checks the Short and Long of every command: OpenEverest is
// never Everest or Percona Everest, and every API command says that it is
// a preview.
func TestHelpText(t *testing.T) {
	t.Parallel()

	var walk func(c *cobra.Command, preview bool)
	walk = func(c *cobra.Command, preview bool) {
		for _, text := range []string{c.Short, c.Long, c.Example} {
			assert.NotContains(t, text, "Percona Everest", c.CommandPath())
			assert.NotRegexp(t, bareEverest, text, c.CommandPath())
		}
		if preview {
			assert.True(t, strings.HasSuffix(c.Long, previewNote), "%s: the Long of an API command ends in the preview note", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub, preview || sub.GroupID == groupAPI)
		}
	}
	walk(rootCmd, false)

	for _, c := range rootCmd.Commands() {
		if c.GroupID == groupAPI {
			assert.True(t, strings.HasSuffix(c.Short, " (preview)"), "%s: %q", c.Name(), c.Short)
		}
	}
}

// Every command that reaches OpenEverest through kubeconfig takes
// --openeverest-namespace, and no API command does: they use --namespace
// for a database's namespace.
//
//nolint:paralleltest // Flag merges the persistent flags into the shared commands.
func TestOpenEverestNamespaceFlag(t *testing.T) {
	var walk func(c *cobra.Command, admin bool)
	walk = func(c *cobra.Command, admin bool) {
		if c.Runnable() && c != rootCmd {
			got := c.Flag(cli.FlagOpenEverestNamespace) != nil
			assert.Equal(t, admin, got, "%s: --openeverest-namespace", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub, admin || sub.GroupID == groupAdmin)
		}
	}
	walk(rootCmd, false)
}
