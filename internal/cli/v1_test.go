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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestV1Messages(t *testing.T) {
	t.Parallel()

	const advice = "Use everestctl with OpenEverest 1.x, or move the installation to OpenEverest 2 with openeverest-v1-to-v2: " +
		"https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/"
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "a server",
			err:  &V1Error{Server: "https://everest.example", Version: "v1.17.1"},
			want: "The server at https://everest.example runs OpenEverest 1.17.1, which openeverest doesn't manage: it manages OpenEverest 2. " + advice,
		},
		{
			name: "a namespace",
			err:  &V1Error{Namespace: "everest-system", Version: "1.17.1"},
			want: "Namespace everest-system runs OpenEverest 1.17.1, which openeverest doesn't manage: it manages OpenEverest 2. " + advice,
		},
		{
			name: "an unknown version",
			err:  &V1Error{Namespace: "everest-system"},
			want: "Namespace everest-system runs OpenEverest 1.x, which openeverest doesn't manage: it manages OpenEverest 2. " + advice,
		},
		{
			name: "no OpenEverest 2 login",
			err:  &NotV2ServerError{Server: "https://everest.example", Status: "404 Not Found"},
			want: "The server at https://everest.example answered 404 Not Found to OpenEverest 2's login request, so it isn't an OpenEverest 2 API server. " + advice,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.EqualError(t, tt.err, tt.want)
		})
	}
}
