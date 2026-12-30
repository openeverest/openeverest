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
	"strings"

	"github.com/openeverest/openeverest/v2/internal/upgrade"
)

// v1Advice ends every message about OpenEverest 1.x: which CLI to use with
// it, and how to move it to OpenEverest 2.
const v1Advice = "Use everestctl with OpenEverest 1.x, or move the installation to OpenEverest 2 with openeverest-v1-to-v2: " + upgrade.MigrationDocsURL

// V1Error says that a command reached OpenEverest 1.x, which this CLI
// doesn't manage, and stopped. One of Server and Namespace is set.
type V1Error struct {
	// Server is the URL of the API server the command asked, when it
	// asked over the API.
	Server string
	// Namespace is the namespace the command looked in, when it reached
	// the cluster through kubeconfig.
	Namespace string
	// Version is the version OpenEverest 1.x reports, "" when unknown.
	Version string
}

func (e *V1Error) Error() string {
	where := "The server at " + e.Server
	if e.Server == "" {
		where = "Namespace " + e.Namespace
	}
	runs := "OpenEverest 1.x"
	if e.Version != "" {
		runs = "OpenEverest " + strings.TrimPrefix(e.Version, "v")
	}
	return fmt.Sprintf("%s runs %s, which openeverest doesn't manage: it manages OpenEverest 2. %s", where, runs, v1Advice)
}

// NotV2ServerError says that a server has none of the endpoints that
// OpenEverest 2 serves to log in: it may run OpenEverest 1.x, whose
// version can't be read without logging in.
type NotV2ServerError struct {
	// Server is the URL of the server.
	Server string
	// Status is the status it answered with.
	Status string
}

func (e *NotV2ServerError) Error() string {
	return fmt.Sprintf("The server at %s answered %s to OpenEverest 2's login request, so it isn't an OpenEverest 2 API server. %s",
		e.Server, e.Status, v1Advice)
}
