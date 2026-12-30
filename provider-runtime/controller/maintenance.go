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

// Maintenance gating.
//
// Providers declare each unit of disruptive work through
// Context.RequestMaintenance during Sync, classified by its observable
// database impact. The runtime authorizes anything within the Instance's
// standing tolerance (spec.maintenance.autoApproveUpTo) or explicitly
// approved by token (spec.maintenance.approved); everything else is held and
// flushed to status.pendingMaintenance by the reconciler, so a provider
// upgrade never causes surprise downtime.

import (
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

// MaintenanceSeverity re-exports the Instance API severity scale for provider
// ergonomics.
type MaintenanceSeverity = oecorev1.MaintenanceSeverity

// Severity levels, ordered by observable impact.
const (
	MaintenanceNonDisruptive  = oecorev1.MaintenanceNonDisruptive
	MaintenanceRollingRestart = oecorev1.MaintenanceRollingRestart
	MaintenanceDowntime       = oecorev1.MaintenanceDowntime
)

// severityRank orders severities for tolerance comparison. Unknown values
// rank above Downtime so a misclassified action is held, never auto-applied.
func severityRank(s MaintenanceSeverity) int {
	switch s {
	case MaintenanceNonDisruptive:
		return 0
	case MaintenanceRollingRestart:
		return 1
	case MaintenanceDowntime:
		return 2
	default:
		return 3
	}
}

// RequestMaintenance declares a unit of work with the given observable impact
// and reports whether the provider may perform it this reconcile.
//
// token identifies the action occurrence: it must be unique per occurrence
// and stable while the action is pending (e.g. "upgrade-to-0.3",
// "rotate-certs-2026H2"). It is both the action's identity on
// status.pendingMaintenance and the value the user echoes into
// spec.maintenance.approved. The framework treats it as an opaque string.
//
// When the result is false the provider MUST NOT perform the action this
// reconcile; the runtime records it on status.pendingMaintenance instead.
// The pending list is rebuilt every reconcile from the calls the provider
// makes, so an action the provider stops requesting disappears on its own.
//
// An approved action whose Sync keeps failing eventually exhausts its
// retries: the runtime then holds it despite the approval, so a
// crash-looping provider cannot repeatedly disrupt the database. Clearing
// and re-setting spec.maintenance.approved re-arms the retries.
//
// While the Instance is stopping, stopped, or starting, every action above
// NonDisruptive is held, whatever the tolerance or approval. This keeps a
// start from also rolling an unrelated change before the engine converges.
func (c *Context) RequestMaintenance(token, description string, severity MaintenanceSeverity) bool {
	c.maintenanceRequested = true
	disruptive := severityRank(severity) > severityRank(MaintenanceNonDisruptive)
	switch {
	case disruptive && lifecycleTransitioning(c.in):
		c.maintenanceStopHeld = true
	case c.maintenanceApproved(token, severity):
		if _, blocked := c.blockedMaintenance[token]; !blocked {
			if disruptive && !slices.Contains(c.approvedMaintenance, token) {
				c.approvedMaintenance = append(c.approvedMaintenance, token)
			}
			return true
		}
		c.maintenanceBreakerHeld = true
	}
	c.pendingMaintenance = append(c.pendingMaintenance, oecorev1.PendingMaintenanceAction{
		Description:   description,
		Severity:      severity,
		ApprovalToken: token,
	})
	return false
}

func lifecycleTransitioning(in *oecorev1.Instance) bool {
	if in.StopRequested() {
		return true
	}
	stopped := meta.FindStatusCondition(in.Status.Conditions, oecorev1.ConditionStopped)
	return stopped != nil &&
		(stopped.Status == metav1.ConditionTrue || stopped.Reason == oecorev1.ReasonStarting)
}

// maintenanceApproved reports whether an action is within the Instance's
// standing tolerance or explicitly approved by token.
func (c *Context) maintenanceApproved(token string, severity MaintenanceSeverity) bool {
	tolerance := MaintenanceNonDisruptive
	approved := ""
	if m := c.in.Spec.Maintenance; m != nil {
		if m.AutoApproveUpTo != "" {
			tolerance = m.AutoApproveUpTo
		}
		approved = m.Approved
	}
	if severityRank(severity) <= severityRank(tolerance) {
		return true
	}
	return token != "" && token == approved
}

// GetPendingMaintenance returns the actions RequestMaintenance held this
// reconcile pass, in request order. Used by the reconciler to flush
// status.pendingMaintenance.
func (c *Context) GetPendingMaintenance() []oecorev1.PendingMaintenanceAction {
	return c.pendingMaintenance
}

// GetApprovedMaintenance returns the tokens of disruptive actions approved
// this pass (used internally by the reconciler to count Sync failures
// against them).
func (c *Context) GetApprovedMaintenance() []string {
	return c.approvedMaintenance
}

// BlockMaintenance marks tokens whose retries are exhausted (used internally
// by the reconciler before Sync). RequestMaintenance holds them despite
// approval.
func (c *Context) BlockMaintenance(tokens ...string) {
	if c.blockedMaintenance == nil {
		c.blockedMaintenance = make(map[string]struct{}, len(tokens))
	}
	for _, t := range tokens {
		c.blockedMaintenance[t] = struct{}{}
	}
}

// MaintenanceBreakerHeld reports whether at least one action was held this
// pass because its retries were exhausted (used internally by the reconciler
// to pick the MaintenancePending condition reason).
func (c *Context) MaintenanceBreakerHeld() bool {
	return c.maintenanceBreakerHeld
}

// MaintenanceStopHeld reports whether at least one action was held this
// pass because the Instance is stopped (used internally by the reconciler
// to pick the MaintenancePending condition reason).
func (c *Context) MaintenanceStopHeld() bool {
	return c.maintenanceStopHeld
}

// MaintenanceRequested reports whether the provider invoked
// RequestMaintenance this pass (used internally by the reconciler: only then
// is the staged pending set authoritative on early-exit paths).
func (c *Context) MaintenanceRequested() bool {
	return c.maintenanceRequested
}
