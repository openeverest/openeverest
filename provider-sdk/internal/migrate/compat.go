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

// compatDir is the directory of the compat package in the provider's module.
const compatDir = "internal/" + compatName

// compatHeader opens every file of the compat package.
const compatHeader = `// provider-sdk migrate wrote this file. It is yours now: change it, or
// replace its calls by the APIs it uses and delete it.
`

// compatStorage is the compat file the migration writes when the provider
// calls either helper. It imports only what decoding a storage needs, so a
// provider that does not build an S3 client links no AWS SDK.
const compatStorage = compatHeader + `
// Package openeverestcompat keeps the BackupStorage helpers provider-runtime
// had up to OpenEverest v2.0.0-alpha.2, on top of the APIs that replace them:
// Context.BackupStorageSettings, controller.ReadBackupStorage and
// controller.BackupStorageTLSConfig in provider-runtime, s3.DecodeStorage
// and the s3/client package in backupstorageclasses.
package openeverestcompat

import (
	"fmt"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	s3class "github.com/openeverest/openeverest/backupstorageclasses/v2/s3"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// BackupStorageS3 decodes a BackupStorage of the s3 class: its connection
// parameters and the credentials of its authentication mode. It was
// (*controller.Context).BackupStorageS3.
func BackupStorageS3(c *controller.Context, bs *backupv1.BackupStorage) (s3class.Parameters, s3class.Credentials, error) {
	if err := checkS3Class(bs); err != nil {
		return s3class.Parameters{}, s3class.Credentials{}, err
	}
	settings, err := c.BackupStorageSettings(bs)
	if err != nil {
		return s3class.Parameters{}, s3class.Credentials{}, err
	}
	return decodeS3(settings)
}

// checkS3Class returns an error unless bs is of the s3 BackupStorageClass.
func checkS3Class(bs *backupv1.BackupStorage) error {
	if class := bs.Spec.BackupStorageClassRef.Name; class != s3class.ClassName {
		return fmt.Errorf("BackupStorage %q is of BackupStorageClass %q, not %q", bs.Name, class, s3class.ClassName)
	}
	return nil
}

// decodeS3 decodes the settings of an s3 storage.
func decodeS3(settings controller.StorageSettings) (s3class.Parameters, s3class.Credentials, error) {
	return s3class.DecodeStorage(
		s3class.Location{Bucket: settings.Bucket, Prefix: settings.Prefix},
		settings.Parameters, settings.AuthMode, settings.Credentials,
	)
}
`

// compatS3Client is the compat file the migration writes when the provider
// calls controller.NewS3Client.
const compatS3Client = compatHeader + `
package openeverestcompat

import (
	"context"
	"errors"
	"fmt"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"sigs.k8s.io/controller-runtime/pkg/client"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	s3client "github.com/openeverest/openeverest/backupstorageclasses/v2/s3/client"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// NewS3Client builds an S3 client for a BackupStorage of the s3 class. It
// reads the credentials and CA bundle the storage references with c, and
// verifies TLS unless the storage turns verification off. It was
// controller.NewS3Client.
func NewS3Client(ctx context.Context, c client.Client, storage *backupv1.BackupStorage) (*awss3.Client, error) {
	if storage == nil {
		return nil, errors.New("nil BackupStorage")
	}
	if err := checkS3Class(storage); err != nil {
		return nil, err
	}
	settings, err := controller.ReadBackupStorage(ctx, c, storage)
	if err != nil {
		return nil, err
	}
	params, creds, err := decodeS3(settings)
	if err != nil {
		return nil, fmt.Errorf("BackupStorage %q: %w", storage.Name, err)
	}
	tlsConfig, err := controller.BackupStorageTLSConfig(ctx, c, storage)
	if err != nil {
		return nil, err
	}
	return s3client.New(params, creds, tlsConfig), nil
}
`

// compatTLS is the compat file the migration writes when the provider sets
// ConnectionTLS.Required to a value only known at run time.
const compatTLS = compatHeader + `
package openeverestcompat

import oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"

// ConnectionTLSMode returns the mode of a ConnectionTLS that refuses plain
// connections when required is true, and no mode, which means
// ConnectionTLSOptional, when it is false, as an unset Required was. It
// replaces ConnectionTLS.Required, which the v1 API made the enum
// ConnectionTLS.Mode.
func ConnectionTLSMode(required bool) oecorev1.ConnectionTLSMode {
	if required {
		return oecorev1.ConnectionTLSRequired
	}
	return ""
}
`

// The files of the compat package, in compatDir.
const (
	compatStorageFile  = "storage.go"
	compatS3ClientFile = "s3client.go"
	compatTLSFile      = "tls.go"
)
