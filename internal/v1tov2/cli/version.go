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

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/openeverest/openeverest/v2/internal/version"
)

// toolVersion returns the version of the tool, which `make build-v1-to-v2`
// sets as it sets everestctl's. The tool upgrades to the OpenEverest v2
// release it is built with, so this is also the version it upgrades to.
func toolVersion() version.Info {
	name := version.ProjectName
	if name == "" {
		name = Name
	}
	return version.Info{ProjectName: name, Version: version.Version, FullCommit: version.FullCommit}
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version of the tool",
		Long: `Print the version of the tool. It is also the version of OpenEverest v2
the tool upgrades to.`,
		Args:    cobra.NoArgs,
		GroupID: otherGroup,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), toolVersion())
			return err
		},
	}
}
