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
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	common "github.com/openeverest/openeverest/api/v2/common/v1"
	"github.com/openeverest/openeverest/api/v2/contract/referents"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func ptrInt32(v int32) *int32 { return &v }

func mkStorage(name string, pitr bool, schedules int) oecorev1.InstanceBackupStorage {
	s := oecorev1.InstanceBackupStorage{
		StorageRef: common.ObjectRef{Name: name},
	}
	if pitr {
		s.PITR = &oecorev1.InstanceBackupStoragePITR{Enabled: true}
	}
	for i := 0; i < schedules; i++ {
		s.Schedules = append(s.Schedules, oecorev1.InstanceBackupSchedule{
			Name:    name + "-sched",
			Enabled: true,
			Cron:    "0 * * * *",
		})
	}
	return s
}

func mkInstance(storages ...oecorev1.InstanceBackupStorage) *oecorev1.Instance {
	return &oecorev1.Instance{
		Spec: oecorev1.InstanceSpec{
			Backup: &oecorev1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: common.ObjectRef{Name: "bc"},
				Storages: storages,
			},
		},
	}
}

func mkClass(limits *backupv1.BackupClassLimits) *backupv1.BackupClass {
	return &backupv1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: "bc"},
		Spec: backupv1.BackupClassSpec{
			ExecutionMode: backupv1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1.ProviderManagedSpec{
				Limits: limits,
			},
		},
	}
}

// otherMode is an execution mode the provider runtime does not execute.
const otherMode = backupv1.BackupExecutionMode("Other")

func TestValidateInstanceBackupAgainstClass(t *testing.T) {
	tests := []struct {
		name    string
		in      *oecorev1.Instance
		bc      *backupv1.BackupClass
		wantErr bool
	}{
		{
			name:    "nil inputs are no-ops",
			in:      nil,
			bc:      nil,
			wantErr: false,
		},
		{
			name:    "backup disabled is a no-op",
			in:      &oecorev1.Instance{Spec: oecorev1.InstanceSpec{Backup: &oecorev1.InstanceBackupSpec{Enabled: false}}},
			bc:      mkClass(&backupv1.BackupClassLimits{MaxStorages: ptrInt32(1)}),
			wantErr: false,
		},
		{
			name:    "class of another execution mode is ignored",
			in:      mkInstance(mkStorage("a", false, 0), mkStorage("b", false, 0)),
			bc:      &backupv1.BackupClass{Spec: backupv1.BackupClassSpec{ExecutionMode: otherMode}},
			wantErr: false,
		},
		{
			name:    "unset limits = unlimited",
			in:      mkInstance(mkStorage("a", true, 5), mkStorage("b", true, 5)),
			bc:      mkClass(nil),
			wantErr: false,
		},
		{
			name:    "max storages violated",
			in:      mkInstance(mkStorage("a", false, 0), mkStorage("b", false, 0)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxStorages: ptrInt32(1)}),
			wantErr: true,
		},
		{
			name:    "max storages satisfied",
			in:      mkInstance(mkStorage("a", false, 0)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxStorages: ptrInt32(1)}),
			wantErr: false,
		},
		{
			name:    "max pitr storages violated",
			in:      mkInstance(mkStorage("a", true, 0), mkStorage("b", true, 0)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxPITREnabledStorages: ptrInt32(1)}),
			wantErr: true,
		},
		{
			name:    "max pitr storages satisfied",
			in:      mkInstance(mkStorage("a", true, 0), mkStorage("b", false, 0)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxPITREnabledStorages: ptrInt32(1)}),
			wantErr: false,
		},
		{
			name:    "max schedules per storage violated",
			in:      mkInstance(mkStorage("a", false, 3)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxSchedulesPerStorage: ptrInt32(2)}),
			wantErr: true,
		},
		{
			name:    "max schedules per storage satisfied",
			in:      mkInstance(mkStorage("a", false, 2), mkStorage("b", false, 1)),
			bc:      mkClass(&backupv1.BackupClassLimits{MaxSchedulesPerStorage: ptrInt32(2)}),
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateInstanceBackupAgainstClass(tc.in, tc.bc)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !errors.Is(err, ErrBackupClassLimitsExceeded) {
					t.Fatalf("expected ErrBackupClassLimitsExceeded, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// mkPITRSchema returns a ParametersSchema holding an OpenAPI v3 schema
// fragment with a single integer property "oplogSpanMin" (minimum 1) and a
// string enum property "compressionType".
func mkPITRSchema(t *testing.T) *common.ParametersSchema {
	t.Helper()
	var props apiextensionsv1.JSONSchemaProps
	require.NoError(t, json.Unmarshal([]byte(`{
		"type": "object",
		"properties": {
			"oplogSpanMin": {"type": "integer", "minimum": 1},
			"compressionType": {"type": "string", "enum": ["none", "snappy", "zstd"]}
		}
	}`), &props))
	return &common.ParametersSchema{OpenAPIV3Schema: &props}
}

func mkPITRClass(schema *common.ParametersSchema) *backupv1.BackupClass {
	return &backupv1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: "bc"},
		Spec: backupv1.BackupClassSpec{
			ExecutionMode: backupv1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1.ProviderManagedSpec{
				PITR:                 backupv1.BackupCapabilitySupported,
				PITRParametersSchema: schema,
			},
		},
	}
}

func withPITRParameters(s oecorev1.InstanceBackupStorage, raw string) oecorev1.InstanceBackupStorage {
	if s.PITR == nil {
		s.PITR = &oecorev1.InstanceBackupStoragePITR{Enabled: true}
	}
	s.PITR.Parameters = &runtime.RawExtension{Raw: []byte(raw)}
	return s
}

func TestValidateInstanceBackupPITRParameters(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      *oecorev1.Instance
		bc      *backupv1.BackupClass
		wantErr bool
	}{
		{
			name:    "nil inputs are no-ops",
			in:      nil,
			bc:      nil,
			wantErr: false,
		},
		{
			name:    "backup disabled is a no-op",
			in:      &oecorev1.Instance{Spec: oecorev1.InstanceSpec{Backup: &oecorev1.InstanceBackupSpec{Enabled: false}}},
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: false,
		},
		{
			name:    "class of another execution mode is ignored",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"bogus": true}`)),
			bc:      &backupv1.BackupClass{Spec: backupv1.BackupClassSpec{ExecutionMode: otherMode}},
			wantErr: false,
		},
		{
			name:    "storages without pitr parameters are skipped",
			in:      mkInstance(mkStorage("a", true, 0), mkStorage("b", false, 0)),
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: false,
		},
		{
			name:    "valid parameters pass",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"oplogSpanMin": 10, "compressionType": "zstd"}`)),
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: false,
		},
		{
			name:    "unknown field is rejected",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"unknownField": 1}`)),
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: true,
		},
		{
			name:    "constraint violation is rejected",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"oplogSpanMin": 0}`)),
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: true,
		},
		{
			name:    "enum violation is rejected",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"compressionType": "gzip"}`)),
			bc:      mkPITRClass(mkPITRSchema(t)),
			wantErr: true,
		},
		{
			name:    "parameters without declared schema are rejected",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"oplogSpanMin": 10}`)),
			bc:      mkPITRClass(nil),
			wantErr: true,
		},
		{
			name:    "schema wrapper without openAPIV3Schema is rejected",
			in:      mkInstance(withPITRParameters(mkStorage("a", true, 0), `{"oplogSpanMin": 10}`)),
			bc:      mkPITRClass(&common.ParametersSchema{}),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := ValidateInstanceBackupPITRParameters(tc.in, tc.bc)
			if tc.wantErr {
				require.Error(t, err)
				require.ErrorIs(t, err, ErrPITRConfigInvalid)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateInstanceBackupScheduleParameters(t *testing.T) {
	t.Parallel()

	bc := mkClass(nil)
	bc.Spec.ParametersSchema.OpenAPIV3Schema = &apiextensionsv1.JSONSchemaProps{
		Type: "object",
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"type": {Type: "string"},
		},
	}
	in := mkInstance(mkStorage("a", false, 0))
	in.Spec.Backup.Storages[0].Schedules = []oecorev1.InstanceBackupSchedule{{
		Parameters: &runtime.RawExtension{Raw: []byte(`{"unknown":true}`)},
	}}

	err := ValidateInstanceBackupScheduleParameters(in, bc)
	require.ErrorIs(t, err, ErrBackupScheduleParametersInvalid)
}

func TestValidateClassSupportsProvider(t *testing.T) {
	t.Parallel()

	// The verdict is what core publishes; the class's spec is not consulted.
	class := func(mode backupv1.BackupExecutionMode, verdicts ...common.ProviderVerdict) *backupv1.BackupClass {
		bc := &backupv1.BackupClass{
			ObjectMeta: metav1.ObjectMeta{Name: "bc", Generation: 2},
			Spec:       backupv1.BackupClassSpec{ExecutionMode: mode},
			Status:     backupv1.BackupClassStatus{Providers: verdicts},
		}
		if mode == backupv1.BackupExecutionModeProviderManaged {
			bc.Spec.ProviderManaged = &backupv1.ProviderManagedSpec{ProviderRef: common.ObjectRef{Name: "postgresql"}}
		}
		return bc
	}
	verdict := func(provider string, c common.Compatibility, reason string) common.ProviderVerdict {
		return common.ProviderVerdict{
			Name: provider, Compatibility: c, Reason: reason, ClassGeneration: 2,
		}
	}
	managed := backupv1.BackupExecutionModeProviderManaged

	tests := []struct {
		name     string
		bc       *backupv1.BackupClass
		provider string
		wantText string
	}{
		{
			name:     "compatible passes",
			bc:       class(managed, verdict("postgresql", common.CompatibilityCompatible, "")),
			provider: "postgresql",
		},
		{
			name:     "not judged yet is pending and passes",
			bc:       class(managed),
			provider: "mongodb",
		},
		{
			name: "a verdict for another generation is pending and passes",
			bc: func() *backupv1.BackupClass {
				bc := class(managed, verdict("postgresql", common.CompatibilityIncompatible, backupv1.ReasonSpecDrift))
				bc.Status.Providers[0].ClassGeneration = 1
				return bc
			}(),
			provider: "postgresql",
		},
		{
			name:     "a provider absent from a current list fails",
			bc:       class(managed, verdict("postgresql", common.CompatibilityCompatible, "")),
			provider: "mongodb",
			wantText: backupv1.ReasonProviderUnsupported,
		},
		{
			name:     "the executor's own incompatible verdict fails",
			bc:       class(managed, verdict("postgresql", common.CompatibilityIncompatible, backupv1.ReasonSpecDrift)),
			provider: "postgresql",
			wantText: backupv1.ReasonSpecDrift,
		},
		{
			// Only the verdict decides, so a later execution mode is additive.
			name:     "an execution mode this build does not know passes on a compatible verdict",
			bc:       class("Job", verdict("postgresql", common.CompatibilityCompatible, "")),
			provider: "postgresql",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateClassSupportsProvider(tc.bc, tc.provider)
			if tc.wantText == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, referents.ErrProviderUnsupported)
			require.ErrorContains(t, err, tc.wantText)
		})
	}
}
