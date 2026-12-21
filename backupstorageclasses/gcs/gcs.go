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

package gcs

const (
	// ClassName is the name of the gcs BackupStorageClass, for Google Cloud
	// Storage via its native API.
	ClassName = "gcs"
	// AuthModeServiceAccount authenticates with a Google Cloud service
	// account JSON key.
	AuthModeServiceAccount = "ServiceAccount"
	// KeyGCSServiceAccountJSON is the service account JSON key in a
	// ServiceAccount credentials Secret.
	KeyGCSServiceAccountJSON = "GCS_SERVICE_ACCOUNT_JSON"
)

// Parameters are the connection parameters of the gcs class, the
// spec.parameters of a gcs BackupStorage. Native GCS needs none beyond
// location; the type exists so the class schema and decoder stay aligned.
type Parameters struct{}
