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

// Package main is everest-v1-to-v2, the tool that upgrades an OpenEverest v1
// installation to v2 in place. It is removed when v1 reaches end of life
// (https://github.com/openeverest/openeverest/issues/3923).
package main

import (
	"fmt"
	"os"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/cli"
)

func main() {
	err := cli.Execute()
	if err == nil {
		return
	}
	status := cli.ExitStatus(err)
	if status == cli.ExitBlocked {
		// Not an error: the phase did its job, and found blockers.
		fmt.Fprintln(os.Stderr, err)
	} else {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	os.Exit(status)
}
