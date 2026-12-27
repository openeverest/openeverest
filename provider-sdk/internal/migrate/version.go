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

package migrate

import (
	"fmt"

	"golang.org/x/mod/modfile"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/compat"
)

// LinkedVersion returns the version of the api module this provider-sdk
// binary links, the version of the OpenEverest release it belongs to, which
// a migration requires by default. A binary built from a local checkout
// carries no such version.
func LinkedVersion() (string, error) {
	linked, err := compat.LinkedCore()
	if err != nil {
		return "", err
	}
	return versionOf(linked)
}

// versionOf returns the version of the module m, unless its code comes
// from a local directory.
func versionOf(m compat.Module) (string, error) {
	switch {
	case m.Replace != nil && modfile.IsDirectoryPath(m.Replace.Path):
		return "", fmt.Errorf("this provider-sdk is built from a local checkout (%s); pass --version", m)
	case m.Replace != nil:
		return m.Replace.Version, nil
	case m.Version == "" || m.Version == "(devel)":
		return "", fmt.Errorf("this provider-sdk is a development build of %s; pass --version", m.Path)
	}
	return m.Version, nil
}
