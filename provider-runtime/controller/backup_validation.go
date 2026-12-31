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

package controller

import (
	"errors"
	"fmt"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/api/v2/contract/referents"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/internal/backupclass"
)

// LimitsExceededReason is the reason string used on BackupConfigError and
// the BackupConfigured condition when an Instance violates the limits
// declared by its BackupClass.
const LimitsExceededReason = "LimitsExceeded"

// PITRConfigInvalidReason is the reason string used on BackupConfigError and
// the BackupConfigured condition when a per-storage PITR config on an
// Instance does not conform to the schema declared by its BackupClass.
const PITRConfigInvalidReason = "PITRConfigInvalid"

// ScheduleParametersInvalidReason is the reason used when a schedule's
// parameters do not conform to its BackupClass's parametersSchema.
const ScheduleParametersInvalidReason = "ScheduleParametersInvalid"

// ErrBackupClassLimitsExceeded is the sentinel returned by
// ValidateInstanceBackupAgainstClass when an Instance violates the limits
// declared by its BackupClass.
var ErrBackupClassLimitsExceeded = errors.New("backup class limits exceeded")

// ErrPITRConfigInvalid is the sentinel returned by
// ValidateInstanceBackupPITRParameters when per-storage PITR parameters do not
// conform to the BackupClass's providerManaged.pitrParametersSchema.
var ErrPITRConfigInvalid = errors.New("PITR config invalid")

// ErrBackupScheduleParametersInvalid is the sentinel returned by
// ValidateInstanceBackupScheduleParameters when a schedule's parameters do
// not conform to the BackupClass's parametersSchema.
var ErrBackupScheduleParametersInvalid = errors.New("backup schedule parameters invalid")

// ValidateInstanceNotStopped rejects backup and restore operations against
// an Instance that has requested a stop.
//
// Deprecated: use contract/referents.ValidateInstanceNotStopped.
func ValidateInstanceNotStopped(in *oecorev1.Instance) error {
	return referents.ValidateInstanceNotStopped(in)
}

// ValidateInstanceBackupAgainstClass enforces the generic limits declared on
// a ProviderManaged BackupClass against an Instance's backup configuration.
// It is safe to call with any combination of nil inputs:
//   - If the Instance has no backup config, no class is selected, or the
//     class is not ProviderManaged, the function is a no-op and returns nil.
//   - If the class has no limits set, the function is a no-op and returns nil.
//
// Engine-specific constraints (e.g. PSMDB's single PITR stream) are NOT
// enforced here; providers add those checks in their own Validate() and
// ConfigureBackup() implementations, typically by calling
// Context.BackupClassLimits() and adding extra rules on top.
func ValidateInstanceBackupAgainstClass(in *oecorev1.Instance, bc *backupv1.BackupClass) error {
	if errs := backupclass.LimitErrors(in, bc); len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrBackupClassLimitsExceeded, errs.ToAggregate())
	}
	return nil
}

// ValidateInstanceBackupPITRParameters validates each per-storage PITR
// parameters payload on the Instance (.spec.backup.storages[].pitr.parameters)
// against the OpenAPI v3 schema declared by the BackupClass under
// .spec.providerManaged.pitrParametersSchema.
//
// It is safe to call with any combination of nil inputs:
//   - If the Instance has no backup config, no class is selected, or the
//     class is not ProviderManaged, the function is a no-op and returns nil.
//   - Storages without PITR parameters are skipped.
//
// PITR parameters on a class that declares no pitrParametersSchema are
// rejected, mirroring ParametersSchema.Validate's behavior for backup and
// restore parameters.
func ValidateInstanceBackupPITRParameters(in *oecorev1.Instance, bc *backupv1.BackupClass) error {
	if errs := backupclass.PITRErrors(in, bc); len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrPITRConfigInvalid, errs.ToAggregate())
	}
	return nil
}

// ValidateInstanceBackupScheduleParameters validates each storage schedule's
// parameters against the BackupClass's parametersSchema. It is a no-op when
// backups are disabled, no class is available, or the class is not
// ProviderManaged.
func ValidateInstanceBackupScheduleParameters(in *oecorev1.Instance, bc *backupv1.BackupClass) error {
	if errs := backupclass.ScheduleParameterErrors(in, bc); len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrBackupScheduleParametersInvalid, errs.ToAggregate())
	}
	return nil
}

// ValidateClassSupportsProvider returns referents.ErrProviderUnsupported
// when the verdict core publishes on bc for provider (bc's status.providers,
// read through CurrentProviderVerdict) is Incompatible. A Pending verdict
// passes: the class may still become compatible on its own, and the provider
// holds the operation until it does. The class's execution mode is not
// consulted, so a mode this build does not know passes on a Compatible
// verdict. Callers are responsible for fetching the BackupClass themselves.
func ValidateClassSupportsProvider(bc *backupv1.BackupClass, provider string) error {
	if v := backupclass.ProviderVerdict(bc, provider); v.Compatibility == common.CompatibilityIncompatible {
		return fmt.Errorf("%w: class '%s', provider '%s': %s",
			referents.ErrProviderUnsupported, bc.GetName(), provider, backupclass.VerdictDetail(v),
		)
	}
	return nil
}
