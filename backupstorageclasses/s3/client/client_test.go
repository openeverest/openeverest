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

package client_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"

	"github.com/openeverest/openeverest/backupstorageclasses/v2/s3"
	"github.com/openeverest/openeverest/backupstorageclasses/v2/s3/client"
)

func TestNew(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		params       s3.Parameters
		wantChecksum aws.RequestChecksumCalculation
	}{
		{
			name:         "Amazon S3 keeps the SDK checksums",
			params:       s3.Parameters{Region: "us-east-1", EndpointURL: "https://s3.amazonaws.com"},
			wantChecksum: 0, // unset: the SDK default
		},
		{
			name:         "a gateway gets checksums only when required",
			params:       s3.Parameters{Region: "us-east-1", EndpointURL: "https://minio.example:9000", ForcePathStyle: true, Implementation: s3.ImplementationMinIO},
			wantChecksum: aws.RequestChecksumCalculationWhenRequired,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := client.New(tt.params, s3.Credentials{AccessKeyID: "id", SecretAccessKey: "secret"}, nil).Options()

			assert.Equal(t, tt.params.Region, opts.Region)
			assert.Equal(t, tt.params.EndpointURL, aws.ToString(opts.BaseEndpoint))
			assert.Equal(t, tt.params.ForcePathStyle, opts.UsePathStyle)
			assert.Equal(t, tt.wantChecksum, opts.RequestChecksumCalculation)
		})
	}
}
