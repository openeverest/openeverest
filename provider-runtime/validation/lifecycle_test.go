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

package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func stopped(in *oecorev1.Instance) {
	in.Spec.Lifecycle = &oecorev1.InstanceLifecycleSpec{RunPolicy: oecorev1.InstanceLifecycleRunPolicyStopped}
}

func scaled(in *oecorev1.Instance) {
	engine := in.Spec.Components["engine"]
	engine.Replicas = new(int32(5))
	in.Spec.Components["engine"] = engine
}

func TestRunStop(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		unsupported bool
		old         *oecorev1.Instance
		instance    *oecorev1.Instance
		want        []string
	}{
		{
			name:     "stopped create is rejected",
			instance: replicaSet(stopped),
			want: []string{
				"spec.lifecycle.runPolicy: Forbidden: an instance cannot be created with runPolicy Stopped; create it running, then stop it",
			},
		},
		{
			name:        "a provider without stop support",
			unsupported: true,
			old:         replicaSet(nil),
			instance:    replicaSet(stopped),
			want: []string{
				"spec.lifecycle.runPolicy: Forbidden: provider psmdb does not support stopping instances",
			},
		},
		{
			name:        "stopped false needs no support",
			unsupported: true,
			instance: replicaSet(func(in *oecorev1.Instance) {
				in.Spec.Lifecycle = &oecorev1.InstanceLifecycleSpec{}
			}),
		},
		{
			name:     "stop alone",
			old:      replicaSet(nil),
			instance: replicaSet(stopped),
		},
		{
			name:     "start alone",
			old:      replicaSet(stopped),
			instance: replicaSet(nil),
		},
		{
			name:     "metadata changes while stopped",
			old:      replicaSet(stopped),
			instance: replicaSet(func(in *oecorev1.Instance) { stopped(in); in.Labels = map[string]string{"team": "a"} }),
		},
		{
			name:     "changes while running",
			old:      replicaSet(nil),
			instance: replicaSet(scaled),
		},
		{
			name: "changes while stopped",
			old:  replicaSet(stopped),
			instance: replicaSet(func(in *oecorev1.Instance) {
				stopped(in)
				scaled(in)
				in.Spec.Maintenance = &oecorev1.MaintenanceSpec{Approved: "upgrade-to-0.3"}
			}),
			want: []string{
				"spec.components: Forbidden: cannot change while the instance is stopped; start it first",
				"spec.maintenance: Forbidden: cannot change while the instance is stopped; start it first",
			},
		},
		{
			name:     "changes in the update that stops",
			old:      replicaSet(nil),
			instance: replicaSet(func(in *oecorev1.Instance) { stopped(in); scaled(in) }),
			want: []string{
				"spec.components: Forbidden: cannot change in the update that stops the instance",
			},
		},
		{
			name: "changes in the update that starts",
			old:  replicaSet(stopped),
			instance: replicaSet(func(in *oecorev1.Instance) {
				in.Spec.Version = "7.0"
			}),
		},
		{
			name: "deletion policy before deleting a stopped instance",
			old:  replicaSet(stopped),
			instance: replicaSet(func(in *oecorev1.Instance) {
				stopped(in)
				in.Spec.DeletionPolicy = oecorev1.InstanceDeletionPolicyOrphan
			}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t)
			provider.Spec.Lifecycle = &oecorev1.ProviderLifecycle{Stop: &oecorev1.ProviderLifecycleStop{}}
			if tc.unsupported {
				provider.Spec.Lifecycle = nil
			}
			for _, in := range []*oecorev1.Instance{tc.old, tc.instance} {
				if in != nil {
					in.Spec.ProviderRef.Name = "psmdb"
				}
			}
			v := &recordingValidator{}

			res := RunAdmission(t.Context(), v, controller.ValidationInput{Instance: tc.instance, Old: tc.old, Provider: provider})

			assert.Equal(t, tc.want, errorStrings(res.Errors))
			assert.Equal(t, len(tc.want) == 0, v.called, "Validate runs only when the declared checks pass")
		})
	}
}
