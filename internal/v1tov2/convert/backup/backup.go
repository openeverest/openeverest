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

// Package backup converts the backup configuration of an OpenEverest v1
// installation to v2:
//
//   - ConvertStorages turns v1 BackupStorages into v2 BackupStorages of the
//     s3 class, and says which labels the credentials Secrets they reference
//     need and which owner references they must lose;
//   - ConvertInstanceBackup turns the backup schedules and point-in-time
//     recovery of a v1 DatabaseCluster into the spec.backup of its v2
//     Instance.
//
// The converters read v1 objects as unstructured and write core's API
// types. They read nothing else and write nothing anywhere. Each result
// lists the v1 settings v2 won't keep (Dropped) and the values the
// conversion changed in a way the user should know about (Changed). Each
// converted object is checked offline the way v2 would check it: against
// the schema and validation rules of its CRD and, for a BackupStorage, the
// s3 BackupStorageClass core ships.
//
// v2 writes the backups of an Instance under
// <prefix>/backups/<namespace>/<instance>/<instance UID>/<storage>, so a
// converted database starts a new backup chain. v1's backups stay where v1
// wrote them, <cluster>/<cluster UID>/ in the bucket.
package backup

import "fmt"

// Note is something about a v1 object the conversion couldn't carry over or
// changed.
type Note struct {
	// Object is the kind and namespace/name of the v1 object, e.g.
	// "BackupStorage everest/minio".
	Object string `json:"object"`
	// Field is the JSON path of the v1 field, empty if the note isn't about
	// one field.
	Field string `json:"field,omitempty"`
	// Message says what happened to it.
	Message string `json:"message"`
}

// notes collects the notes of a conversion.
type notes struct {
	dropped []Note
	changed []Note
}

func (n *notes) dropf(object, field, format string, args ...any) {
	n.dropped = append(n.dropped, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}

func (n *notes) changef(object, field, format string, args ...any) {
	n.changed = append(n.changed, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}
