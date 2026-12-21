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

// Package switchover replaces the v1 control plane with v2's while every
// database keeps running: the switch phase of everest-v1-to-v2 (the
// package isn't named switch, a Go keyword).
//
// Its steps act only on the v1 objects prepare recorded in the ledger, by
// UID: deletes carry a UID precondition and patches are JSON patches that
// test the UID first, so that running switch again never touches what v2
// created under a v1 name, such as the Deployment everest-server. A step
// that removes something rollback must put back records it in the ledger
// before it removes it. Every step converges: it computes what is left to
// do from the cluster, so running a done step again changes nothing, and
// running an interrupted one completes it.
//
// It never runs helm uninstall on a v1 release, whose pre-delete hook
// deletes every DatabaseCluster, never deletes a CustomResourceDefinition,
// the system namespace or a DB namespace, and installs v2 only from the
// chart archives prepare pulled, so it fetches no chart. Before it installs
// v2, it renders the v2 charts: the v1 objects they render are gone, but
// those it keeps, which the core release leaves out, and nothing else they
// render exists, so that Helm neither refuses the install nor takes over a
// v1 object.
package switchover

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// Step IDs, stable: the progress record, status and the fault injection
// name the steps by them.
const (
	StepSnapshot         = "snapshot"
	StepFreezeV1         = "freeze-v1"
	StepOwnerAudit       = "owner-audit"
	StepDetach           = "detach"
	StepPinInitImages    = "pin-init-images"
	StepRemoveOLM        = "remove-olm"
	StepApplyCRDs        = "apply-crds"
	StepRemoveV1Release  = "remove-v1-release"
	StepCreatePlatform   = "create-platform"
	StepCheckOverlap     = "check-overlap"
	StepInstallCore      = "install-core"
	StepInstallProviders = "install-providers"
	StepCreateStorages   = "create-storages"
	StepVerify           = "verify"
)

// Defaults of the options.
const (
	DefaultInstallTimeout = 10 * time.Minute
	DefaultReadyTimeout   = 10 * time.Minute
)

// FieldManager is the field manager of what switch applies itself.
const FieldManager = "everest-v1-to-v2"

// Options configure the switch.
type Options struct {
	// SystemNamespace is the namespace v1 runs in, and v2 is installed in.
	SystemNamespace string
	// ProvidersNamespace is the namespace the providers are installed in,
	// SystemNamespace when "".
	ProvidersNamespace string
	// InstallTimeout bounds each Helm install, DefaultInstallTimeout when 0.
	InstallTimeout time.Duration
	// ReadyTimeout bounds the wait for the databases to be ready at the
	// end, DefaultReadyTimeout when 0.
	ReadyTimeout time.Duration
	// Poll is the interval of the waits; 2s when 0. Tests shorten it.
	Poll time.Duration
	// PinSettle is how long the pin step watches the StatefulSets for a
	// roll after pinning; 15s when 0.
	PinSettle time.Duration
}

func (o Options) providersNamespace() string {
	if o.ProvidersNamespace == "" {
		return o.SystemNamespace
	}
	return o.ProvidersNamespace
}

func (o Options) installTimeout() time.Duration {
	if o.InstallTimeout == 0 {
		return DefaultInstallTimeout
	}
	return o.InstallTimeout
}

func (o Options) readyTimeout() time.Duration {
	if o.ReadyTimeout == 0 {
		return DefaultReadyTimeout
	}
	return o.ReadyTimeout
}

func (o Options) poll() time.Duration {
	if o.Poll == 0 {
		return 2 * time.Second
	}
	return o.Poll
}

func (o Options) pinSettle() time.Duration {
	if o.PinSettle == 0 {
		return 15 * time.Second
	}
	return o.PinSettle
}

// Impacts of a failure, by window: until remove-olm the v1 operators still
// run the databases; from remove-olm until install-providers no operator
// does.
const (
	impactBeforeOLM  = "Databases keep running; the Percona operators still manage them. Re-running switch, or a rollback, is safe."
	impactNoOperator = "Databases keep running, but no operator manages them until switch completes: no failover, no backups." +
		" Re-run switch soon, or roll back."
	impactAfter = "Databases keep running under the v2 operators."
)

// Steps returns the steps of switch, in order.
func Steps(o Options) []steps.Step {
	return (&switcher{o: o}).stepList()
}

func (s *switcher) stepList() []steps.Step {
	o := s.o
	return []steps.Step{
		step(StepSnapshot, "Record the pods of the databases", 2*time.Minute, impactBeforeOLM, s.snapshot, nil),
		step(StepFreezeV1, "Stop the v1 operator and server", 5*time.Minute, impactBeforeOLM, s.freeze, s.verifyFreeze),
		step(StepOwnerAudit, "Remove the owner references to v1 objects", 5*time.Minute, impactBeforeOLM, s.ownerAudit, s.verifyOwnerAudit),
		step(StepDetach, "Remove the v1 finalizers and the backup-deleting finalizers", 5*time.Minute, impactBeforeOLM, s.detach, s.verifyDetach),
		step(StepPinInitImages, "Pin the init image of each PXC and PSMDB cluster", 3*time.Minute, impactBeforeOLM, s.pinInitImages, nil),
		step(StepRemoveOLM, "Remove the v1 OLM operators", 8*time.Minute, impactNoOperator, s.removeOLM, nil),
		step(StepApplyCRDs, "Apply the Percona CRDs of the providers", 3*time.Minute, impactNoOperator, s.applyCRDs, s.verifyCRDs),
		step(StepRemoveV1Release, "Remove the v1 Helm releases, object by object", 8*time.Minute, impactNoOperator, s.removeV1Releases, s.verifyV1ReleasesGone),
		step(StepCreatePlatform, "Hand the accounts, JWT key, settings and RBAC policy over to v2", 2*time.Minute, impactNoOperator, s.createPlatform, s.verifyPlatform),
		step(StepCheckOverlap, "Check that nothing v2 installs exists already", 3*time.Minute, impactNoOperator, s.checkOverlap, nil),
		step(StepInstallCore, "Install OpenEverest v2", o.installTimeout()+5*time.Minute, impactNoOperator, s.installCore, s.verifyCore),
		step(StepInstallProviders, "Install the providers", 4*o.installTimeout()+5*time.Minute, impactNoOperator, s.installProviders, s.verifyProviders),
		step(StepCreateStorages, "Create the v2 backup storages and monitoring destinations", 5*time.Minute, impactAfter, s.createStorages, nil),
		step(StepVerify, "Verify the databases", o.readyTimeout()+5*time.Minute, impactAfter, s.verify, nil),
	}
}

// step returns the step id, titled title, that runs run then verify, if
// any, within timeout.
func step(id, title string, timeout time.Duration, impact string, run, verify func(context.Context, *steps.Context) error) steps.Step {
	return steps.Step{ID: id, Title: title, Timeout: timeout, Impact: impact, Run: run, Verify: verify}
}

// switcher holds what the steps share.
type switcher struct {
	o Options
	// listKinds, when set, replaces the discovery of the kinds the owner
	// audit reads, in tests.
	listKinds func(*steps.Context) ([]schema.GroupVersionKind, error)
	// olmGrace, when set, replaces how long remove-olm leaves OLM to
	// remove the operators, in tests.
	olmGrace time.Duration
}
