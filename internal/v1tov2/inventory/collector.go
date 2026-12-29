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

package inventory

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// PXCCollectorIssue is the bug of PXC's binlog collector that has it exit
// on "update timeline file: open /tmp/pitr-timeline: no such file or
// directory" after a restart, which leaves its cluster in error.
const PXCCollectorIssue = "https://github.com/openeverest/provider-percona-xtradb-cluster/issues/100"

// CollectorFailing reports whether the Percona custom resource cr is a
// PerconaXtraDBCluster in error because of its binlog collector, as
// PXCCollectorIssue leaves it.
func CollectorFailing(cr *unstructured.Unstructured) bool {
	if cr == nil || cr.GetKind() != "PerconaXtraDBCluster" {
		return false
	}
	if state, _, _ := unstructured.NestedString(cr.Object, "status", "state"); state != "error" {
		return false
	}
	messages, _, _ := unstructured.NestedStringSlice(cr.Object, "status", "message")
	for _, m := range messages {
		if strings.Contains(m, "binlog collector") {
			return true
		}
	}
	return false
}

// CollectorHint says what CollectorFailing finds of the PXC database name,
// and what to do about it.
func CollectorHint(name string) string {
	return "its binlog collector, the pod " + name + "-pitr-…, keeps exiting, as " + PXCCollectorIssue +
		" has it do after a restart (its log ends on \"update timeline file: open /tmp/pitr-timeline: no such file or directory\"). " +
		"It usually stops within minutes; if it doesn't, restart it: kubectl rollout restart deployment " + name + "-pitr"
}
