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

package kubernetes

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsSystemNamespace(t *testing.T) {
	t.Parallel()

	system := GetSystemNamespaces("openeverest-system")
	for name, want := range map[string]bool{
		"openeverest-system": true,
		"kube-system":        true,
		"openshift":          true,
		"openshift-console":  true,
		"default":            false,
		"my-openshift-dbs":   false,
		"openshiftdatabases": false,
	} {
		assert.Equal(t, want, isSystemNamespace(name, system), name)
	}
}
