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

package gcs_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/openeverest/openeverest/v2/backupstorageclasses"
	"github.com/openeverest/openeverest/v2/backupstorageclasses/gcs"
)

func TestDecode(t *testing.T) {
	t.Parallel()

	location := gcs.Location{Bucket: "team-a-backups", Prefix: "everest"}

	t.Run("decodes empty parameters", func(t *testing.T) {
		t.Parallel()

		got, err := gcs.Decode(location, nil)
		require.NoError(t, err)
		assert.Equal(t, gcs.Parameters{}, got)

		got, err = gcs.Decode(location, []byte(`{}`))
		require.NoError(t, err)
		assert.Equal(t, gcs.Parameters{}, got)
	})

	tests := []struct {
		name       string
		bucket     string
		parameters string
		wantErr    error
	}{
		{name: "unknown parameter", parameters: `{"region":"us-central1"}`, wantErr: backupstorageclasses.ErrUnsupportedParameter},
		{name: "bucket too short", bucket: "ab", wantErr: backupstorageclasses.ErrInvalidLocation},
		{name: "bucket with uppercase", bucket: "Backups", wantErr: backupstorageclasses.ErrInvalidLocation},
		{name: "bucket with double dot", bucket: "a..b", wantErr: backupstorageclasses.ErrInvalidLocation},
		{name: "no bucket", bucket: "-", wantErr: backupstorageclasses.ErrInvalidLocation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			loc := location
			switch tt.bucket {
			case "":
			case "-":
				loc = gcs.Location{}
			default:
				loc.Bucket = tt.bucket
			}
			params := tt.parameters
			if params == "" {
				params = `{}`
			}
			_, err := gcs.Decode(loc, []byte(params))
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestDecodeCredentials(t *testing.T) {
	t.Parallel()

	keys := map[string][]byte{
		gcs.KeyGCSServiceAccountJSON: []byte(`{"type":"service_account"}`),
		"unrelated":                  []byte("ignored"),
	}
	creds, err := gcs.DecodeCredentials(gcs.AuthModeServiceAccount, keys)
	require.NoError(t, err)
	assert.Equal(t, gcs.Credentials{ServiceAccountJSON: `{"type":"service_account"}`}, creds)

	_, err = gcs.DecodeCredentials("AccessKey", keys)
	require.ErrorIs(t, err, backupstorageclasses.ErrAuthModeUnsupported)
	_, err = gcs.DecodeCredentials(gcs.AuthModeServiceAccount, make(map[string][]byte))
	require.ErrorIs(t, err, backupstorageclasses.ErrCredentialsMissing)
}
