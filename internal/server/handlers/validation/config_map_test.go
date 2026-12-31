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

package validation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateConfigMapName(t *testing.T) {
	t.Parallel()

	for name, valid := range map[string]bool{
		"pg-config":             true,
		"a":                     true,
		strings.Repeat("a", 22): true,
		strings.Repeat("a", 23): false,
		"1config":               false,
		"config-":               false,
		"Config":                false,
		"my_config":             false,
		"":                      false,
	} {
		err := validateConfigMapName(name)
		if valid {
			assert.NoError(t, err, name)
		} else {
			assert.Error(t, err, name)
		}
	}
}
