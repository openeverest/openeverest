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

package backupclass

import (
	"testing"

	"github.com/stretchr/testify/assert"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	apicommon "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func class(limits *backupv1.BackupClassLimits) *backupv1.BackupClass {
	return &backupv1.BackupClass{
		ObjectMeta: metav1.ObjectMeta{Name: "pbm"},
		Spec: backupv1.BackupClassSpec{
			ExecutionMode:   backupv1.BackupExecutionModeProviderManaged,
			ProviderManaged: &backupv1.ProviderManagedSpec{ProviderRef: apicommon.ObjectRef{Name: "mongo"}, Limits: limits},
		},
	}
}

func instance(storages ...oecorev1.InstanceBackupStorage) *oecorev1.Instance {
	return &oecorev1.Instance{Spec: oecorev1.InstanceSpec{
		ProviderRef: apicommon.ObjectRef{Name: "mongo"},
		Backup:      &oecorev1.InstanceBackupSpec{Enabled: true, Storages: storages},
	}}
}

func withPITR(raw string) oecorev1.InstanceBackupStorage {
	s := oecorev1.InstanceBackupStorage{PITR: &oecorev1.InstanceBackupStoragePITR{Enabled: true}}
	if raw != "" {
		s.PITR.Parameters = &runtime.RawExtension{Raw: []byte(raw)}
	}
	return s
}

func fields(errs field.ErrorList) []string {
	if len(errs) == 0 {
		return nil
	}
	out := make([]string, 0, len(errs))
	for _, err := range errs {
		out = append(out, err.Field)
	}
	return out
}

func TestProviderVerdict(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		entry  apicommon.ProviderVerdict
		want   apicommon.Compatibility
		detail string
	}{
		{
			name:  "compatible",
			entry: apicommon.ProviderVerdict{Compatibility: apicommon.CompatibilityCompatible},
			want:  apicommon.CompatibilityCompatible,
		},
		{
			name: "incompatible",
			entry: apicommon.ProviderVerdict{
				Compatibility: apicommon.CompatibilityIncompatible, Reason: backupv1.ReasonSpecDrift, Message: "spec.backupImport",
			},
			want:   apicommon.CompatibilityIncompatible,
			detail: "SpecDrift: spec.backupImport",
		},
		{
			name:   "pending",
			entry:  apicommon.ProviderVerdict{Compatibility: apicommon.CompatibilityPending, Reason: backupv1.ReasonClassNotAccepted},
			want:   apicommon.CompatibilityPending,
			detail: backupv1.ReasonClassNotAccepted,
		},
		{
			name:   "a level this release does not know",
			entry:  apicommon.ProviderVerdict{Compatibility: "BackupOnly", Reason: "RestoreUnsupported"},
			want:   apicommon.CompatibilityPending,
			detail: "RestoreUnsupported",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bc := class(nil)
			bc.Generation = 3
			tc.entry.Name, tc.entry.ClassGeneration = "mongo", 3
			bc.Status.Providers = []apicommon.ProviderVerdict{tc.entry}
			v := ProviderVerdict(bc, "mongo")
			assert.Equal(t, tc.want, v.Compatibility)
			assert.Equal(t, tc.detail, VerdictDetail(v))
		})
	}
}

func TestLimitErrors(t *testing.T) {
	t.Parallel()
	one := new(int32(1))
	a := oecorev1.InstanceBackupStorage{Schedules: make([]oecorev1.InstanceBackupSchedule, 2)}
	b := oecorev1.InstanceBackupStorage{}

	tests := []struct {
		name   string
		in     *oecorev1.Instance
		limits *backupv1.BackupClassLimits
		want   []string
	}{
		{name: "no limits", in: instance(a, b)},
		{name: "storages", in: instance(a, b), limits: &backupv1.BackupClassLimits{MaxStorages: one}, want: []string{"spec.backup.storages"}},
		{
			name:   "PITR storages",
			in:     instance(withPITR(""), withPITR("")),
			limits: &backupv1.BackupClassLimits{MaxPITREnabledStorages: one},
			want:   []string{"spec.backup.storages"},
		},
		{
			name:   "schedules per storage",
			in:     instance(b, a),
			limits: &backupv1.BackupClassLimits{MaxSchedulesPerStorage: one},
			want:   []string{"spec.backup.storages[1].schedules"},
		},
		{
			name: "volume snapshot schedules have a separate limit", in: withSnapshot(instance(), "", 2),
			limits: &backupv1.BackupClassLimits{MaxSchedulesPerStorage: one},
		},
		{
			name:   "backups off",
			in:     &oecorev1.Instance{Spec: oecorev1.InstanceSpec{Backup: &oecorev1.InstanceBackupSpec{}}},
			limits: &backupv1.BackupClassLimits{MaxStorages: new(int32(0))},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, fields(LimitErrors(tc.in, class(tc.limits))))
		})
	}
}

func withSnapshot(in *oecorev1.Instance, className string, schedules int) *oecorev1.Instance {
	in.Spec.Backup.VolumeSnapshot = &oecorev1.InstanceBackupVolumeSnapshot{
		ClassName: className,
		Schedules: make([]oecorev1.InstanceVolumeSnapshotSchedule, schedules),
	}
	return in
}

func TestVolumeSnapshotIssue(t *testing.T) {
	t.Parallel()
	snapshots := func(className backupv1.VolumeSnapshotOptionSupport) *backupv1.BackupClass {
		c := class(nil)
		c.Spec.VolumeSnapshot = &backupv1.BackupClassVolumeSnapshot{ClassName: className}
		return c
	}

	tests := []struct {
		name  string
		in    *oecorev1.Instance
		class *backupv1.BackupClass
		want  string
	}{
		{name: "no volume snapshot", in: instance(), class: class(nil)},
		{name: "class takes volume snapshots", in: withSnapshot(instance(), "", 1), class: snapshots("")},
		{name: "class takes none", in: withSnapshot(instance(), "", 1), class: class(nil), want: oecorev1.ReasonVolumeSnapshotUnsupported},
		{
			name: "className the class supports", in: withSnapshot(instance(), "csi-snap", 0),
			class: snapshots(backupv1.VolumeSnapshotOptionSupported),
		},
		{
			name: "className the class does not support", in: withSnapshot(instance(), "csi-snap", 0),
			class: snapshots(backupv1.VolumeSnapshotOptionNone), want: oecorev1.ReasonVolumeSnapshotOptionUnsupported,
		},
		{
			name: "className with the support unset", in: withSnapshot(instance(), "csi-snap", 0),
			class: snapshots(""), want: oecorev1.ReasonVolumeSnapshotOptionUnsupported,
		},
		{name: "no class", in: withSnapshot(instance(), "", 1)},
		{
			name:  "backups off",
			in:    &oecorev1.Instance{Spec: oecorev1.InstanceSpec{Backup: &oecorev1.InstanceBackupSpec{VolumeSnapshot: &oecorev1.InstanceBackupVolumeSnapshot{}}}},
			class: class(nil),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reason, message := VolumeSnapshotIssue(tc.in, tc.class)
			assert.Equal(t, tc.want, reason)
			assert.Equal(t, tc.want == "", message == "")
		})
	}
}

func TestPITRErrors(t *testing.T) {
	t.Parallel()
	assert.Equal(t,
		[]string{"spec.backup.storages[1].pitr.parameters"},
		fields(PITRErrors(instance(withPITR(""), withPITR(`{"interval":"10m"}`)), class(nil))),
		"PITR parameters on a class without a schema",
	)
}

func TestScheduleParameterErrors(t *testing.T) {
	t.Parallel()

	bc := class(nil)
	bc.Spec.ParametersSchema.OpenAPIV3Schema = &apiextensionsv1.JSONSchemaProps{
		Type:     "object",
		Required: []string{"type"},
		Properties: map[string]apiextensionsv1.JSONSchemaProps{
			"type": {
				Type: "string",
				Enum: []apiextensionsv1.JSON{{Raw: []byte(`"full"`)}},
			},
		},
	}
	in := instance(oecorev1.InstanceBackupStorage{
		Schedules: []oecorev1.InstanceBackupSchedule{{
			Parameters: &runtime.RawExtension{Raw: []byte(`{"type":"invalid"}`)},
		}},
	})

	assert.Equal(t,
		[]string{"spec.backup.storages[0].schedules[0].parameters"},
		fields(ScheduleParameterErrors(in, bc)),
	)

	in.Spec.Backup.Storages[0].Schedules[0].Parameters = &runtime.RawExtension{
		Raw: []byte(`{"type":"full"}`),
	}
	assert.Empty(t, ScheduleParameterErrors(in, bc))
	in.Spec.Backup.Storages[0].Schedules[0].Parameters = nil
	assert.Empty(t, ScheduleParameterErrors(in, bc), "unset parameters use engine defaults")
}
