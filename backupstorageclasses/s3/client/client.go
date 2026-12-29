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

// Package client builds an AWS SDK client for a storage of the s3 class. It
// is apart from package s3 so that an executor that only decodes a storage
// links none of the AWS SDK.
package client

import (
	"crypto/tls"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/openeverest/openeverest/backupstorageclasses/v2/s3"
)

// New returns an S3 client for the decoded parameters and credentials of a
// storage, which verifies the server certificate with tlsConfig. A nil
// tlsConfig uses the system roots.
func New(params s3.Parameters, creds s3.Credentials, tlsConfig *tls.Config) *awss3.Client {
	httpClient := awshttp.NewBuildableClient().WithTransportOptions(func(tr *http.Transport) {
		if tlsConfig != nil {
			tr.TLSClientConfig = tlsConfig
		}
	})
	cfg := aws.Config{
		Region:      params.Region,
		Credentials: credentials.NewStaticCredentialsProvider(creds.AccessKeyID, creds.SecretAccessKey, ""),
		HTTPClient:  httpClient,
	}
	// S3-compatible gateways reject the checksums the SDK sends to Amazon S3
	// by default.
	whenRequired := params.EffectiveImplementation() != s3.ImplementationAWS
	return awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String(params.EndpointURL)
		o.UsePathStyle = params.ForcePathStyle
		if whenRequired {
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
}
