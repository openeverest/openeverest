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

package monitoring

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/blang/semver/v4"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	contractmonitoring "github.com/openeverest/openeverest/api/v2/contract/monitoring"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
)

// verdict says whether one execution mode can fulfil a class and, if not, why.
type verdict struct {
	ok      bool
	reason  string
	message string
}

// fulfilment is how a MonitoringClass can be fulfilled for a Provider, from
// static data only. Binding acceptance and MonitoringClass.status.providers
// are both derived from it, so they cannot disagree.
type fulfilment struct {
	class            *monitoringv1alpha1.MonitoringClass
	providerManaged  verdict
	extensionManaged verdict
	// extensionDisruption is the worst disruption over the eligible
	// component types.
	extensionDisruption monitoringv1alpha1.Disruption
}

// assess evaluates class for provider. authMode is the destination's
// authentication mode, or "" to accept any of the class's modes. Only
// componentTypes are considered for ExtensionManaged.
func assess(provider *corev1alpha1.Provider, class *monitoringv1alpha1.MonitoringClass, authMode string, componentTypes []string) fulfilment {
	f := fulfilment{class: class, providerManaged: providerManaged(provider, class, authMode)}
	f.extensionManaged, f.extensionDisruption = extensionManaged(provider, class, componentTypes)
	return f
}

// preferred picks ProviderManaged over ExtensionManaged. When neither fits,
// the reason is that of the only block the class declares, or Incompatible
// naming both.
func (f fulfilment) preferred() (corev1alpha1.MonitoringExecutionMode, string, string) {
	switch {
	case f.providerManaged.ok:
		return corev1alpha1.MonitoringExecutionModeProviderManaged, "", ""
	case f.extensionManaged.ok:
		return corev1alpha1.MonitoringExecutionModeExtensionManaged, "", ""
	case f.class.Spec.ExtensionManaged == nil:
		return "", f.providerManaged.reason, f.providerManaged.message
	case f.class.Spec.ProviderManaged == nil:
		return "", f.extensionManaged.reason, f.extensionManaged.message
	}
	reason := monitoringv1alpha1.ReasonIncompatible
	if f.providerManaged.reason == monitoringv1alpha1.ReasonIntegrationInUse {
		reason = f.providerManaged.reason
	}
	return "", reason, fmt.Sprintf("providerManaged: %s; extensionManaged: %s", f.providerManaged.message, f.extensionManaged.message)
}

// providerCompatibility is the MonitoringClass.status.providers entry for
// one Provider at the class's current generation: every component type the
// Provider declares is considered. A class that fits the Provider is
// Pending until its controller accepts the current generation, as a
// BackupClass is until its executor does; one that does not fit is
// Incompatible, since only a change of the class or the Provider can make
// it fit.
func providerCompatibility(provider *corev1alpha1.Provider, class *monitoringv1alpha1.MonitoringClass) monitoringv1alpha1.ProviderCompatibility {
	componentTypes := make(map[string]struct{})
	for t := range provider.Spec.ComponentTypes {
		componentTypes[t] = struct{}{}
	}
	if provider.Spec.Monitoring != nil {
		for t := range provider.Spec.Monitoring.ComponentTypes {
			componentTypes[t] = struct{}{}
		}
	}
	f := assess(provider, class, "", slices.Sorted(maps.Keys(componentTypes)))
	mode, reason, message := f.preferred()
	pc := monitoringv1alpha1.ProviderCompatibility{ProviderVerdict: common.ProviderVerdict{
		Name:            provider.Name,
		Compatibility:   common.CompatibilityCompatible,
		Reason:          reason,
		Message:         message,
		ClassGeneration: class.Generation,
	}}
	switch {
	case mode == "":
		pc.Compatibility = common.CompatibilityIncompatible
		return pc
	case !contractmonitoring.ClassIsAccepted(class):
		pc.Compatibility = common.CompatibilityPending
		pc.Reason = monitoringv1alpha1.ReasonClassNotAccepted
		pc.Message = fmt.Sprintf("no controller has accepted generation %d of MonitoringClass %q", class.Generation, class.Name)
		return pc
	}
	pc.Mode = mode
	switch mode {
	case corev1alpha1.MonitoringExecutionModeProviderManaged:
		// A native integration is an agent the operator injects into the pods.
		pc.Disruption = monitoringv1alpha1.DisruptionRollingRestart
	case corev1alpha1.MonitoringExecutionModeExtensionManaged:
		pc.Disruption = f.extensionDisruption
	}
	return pc
}

// instanceComponentTypes returns the distinct component types of the
// Instance's components, sorted.
func instanceComponentTypes(in *corev1alpha1.Instance, provider *corev1alpha1.Provider) []string {
	componentTypes := make(map[string]struct{})
	for name, comp := range in.Spec.Components {
		t := comp.Type
		if t == "" {
			t = provider.Spec.Components[name].Type
		}
		if t != "" {
			componentTypes[t] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(componentTypes))
}

// providerManaged: the Provider declares the class's integration, renders
// authMode (or, when it is "", one of the class's modes) and the class's
// agentVersion is within the range the Provider renders.
func providerManaged(provider *corev1alpha1.Provider, class *monitoringv1alpha1.MonitoringClass, authMode string) verdict {
	pm := class.Spec.ProviderManaged
	if pm == nil {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("MonitoringClass %q declares no providerManaged block", class.Name)}
	}
	if provider.Spec.Monitoring == nil {
		return verdict{reason: monitoringv1alpha1.ReasonIntegrationUnsupported, message: fmt.Sprintf("Provider %q declares no monitoring contract", provider.Name)}
	}
	integration, ok := provider.Spec.Monitoring.Integrations[pm.Integration]
	if !ok {
		return verdict{reason: monitoringv1alpha1.ReasonIntegrationUnsupported, message: fmt.Sprintf("Provider %q does not declare integration %q", provider.Name, pm.Integration)}
	}
	if authMode != "" && !slices.Contains(integration.AuthModes, authMode) {
		return verdict{reason: monitoringv1alpha1.ReasonAuthModeUnsupported, message: fmt.Sprintf("Provider %q does not render authentication mode %q for integration %q", provider.Name, authMode, pm.Integration)}
	}
	if authMode == "" && !slices.ContainsFunc(class.Spec.AuthModeNames(), func(m string) bool { return slices.Contains(integration.AuthModes, m) }) {
		return verdict{reason: monitoringv1alpha1.ReasonAuthModeUnsupported, message: fmt.Sprintf("Provider %q renders none of the authentication modes of MonitoringClass %q for integration %q", provider.Name, class.Name, pm.Integration)}
	}
	if integration.AgentVersions == "" {
		return verdict{ok: true}
	}
	inRange, err := semver.ParseRange(integration.AgentVersions)
	if err != nil {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("Provider %q agentVersions %q: %v", provider.Name, integration.AgentVersions, err)}
	}
	v, err := semver.ParseTolerant(pm.AgentVersion)
	if err != nil {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("MonitoringClass %q agentVersion %q: %v", class.Name, pm.AgentVersion, err)}
	}
	if !inRange(v) {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("MonitoringClass %q agentVersion %s is outside the range %q Provider %q supports", class.Name, pm.AgentVersion, integration.AgentVersions, provider.Name)}
	}
	return verdict{ok: true}
}

// extensionManaged: at least one of componentTypes is eligible for the
// class's extensionManaged block. The disruption is the worst over the
// eligible types. When none is, the reason is that of the component type
// that got furthest through the checks of eligibility.
func extensionManaged(provider *corev1alpha1.Provider, class *monitoringv1alpha1.MonitoringClass, componentTypes []string) (verdict, monitoringv1alpha1.Disruption) {
	em := class.Spec.ExtensionManaged
	if em == nil {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("MonitoringClass %q declares no extensionManaged block", class.Name)}, ""
	}
	if provider.Spec.Monitoring == nil {
		return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("Provider %q declares no monitoring contract", provider.Name)}, ""
	}
	furthest := requirementsUnmet
	if len(em.Requires.Kinds) > 0 {
		furthest = kindUnlisted
	}
	var withoutPodMetadata []string
	worst := monitoringv1alpha1.DisruptionNone
	for _, t := range componentTypes {
		e := componentEligibility(provider, t, em)
		furthest = max(furthest, e)
		if e == podMetadataUnsupported {
			withoutPodMetadata = append(withoutPodMetadata, t)
		}
		if e == eligible && disruption(provider.Spec.Monitoring.ComponentTypes[t], em) == monitoringv1alpha1.DisruptionRollingRestart {
			worst = monitoringv1alpha1.DisruptionRollingRestart
		}
	}
	switch furthest {
	case eligible:
		return verdict{ok: true}, worst
	case podMetadataUnsupported:
		return verdict{
			reason: monitoringv1alpha1.ReasonPodMetadataUnsupported,
			message: fmt.Sprintf("MonitoringClass %q requests pod annotations, which Provider %q does not render into the pods of %s (podMetadata is not Supported)",
				class.Name, provider.Name, strings.Join(withoutPodMetadata, ", "),
			),
		}, ""
	case kindUnlisted:
		return verdict{reason: monitoringv1alpha1.ReasonKindUnsupported, message: kindUnsupportedMessage(provider, class, componentTypes)}, ""
	case requirementsUnmet:
	}
	return verdict{reason: monitoringv1alpha1.ReasonIncompatible, message: fmt.Sprintf("no component satisfies the requirements of MonitoringClass %q", class.Name)}, ""
}

// eligibility is how far a component type gets through the eligibility
// checks of an extensionManaged block, which run in the order of the values.
type eligibility int

const (
	// kindUnlisted: the class lists requires.kinds and the type's kind is
	// not among them. A type without a kind matches no list.
	kindUnlisted eligibility = iota
	// requirementsUnmet: the Provider's monitoring contract does not declare
	// the type, the declaration fails a requires flag, or the type offers
	// none of the signals the class consumes.
	requirementsUnmet
	// podMetadataUnsupported: the class requests pod metadata and the type
	// does not declare podMetadata: Supported.
	podMetadataUnsupported
	eligible
)

func componentEligibility(provider *corev1alpha1.Provider, componentType string, em *monitoringv1alpha1.ExtensionManagedFulfilment) eligibility {
	if len(em.Requires.Kinds) > 0 && !slices.Contains(em.Requires.Kinds, provider.Spec.ComponentTypes[componentType].Kind) {
		return kindUnlisted
	}
	ct, ok := provider.Spec.Monitoring.ComponentTypes[componentType]
	if !ok || !meetsRequirements(ct, em.Requires) || !offersSignal(ct, em.EffectiveSignals()) {
		return requirementsUnmet
	}
	if em.PodMetadata != nil && ct.PodMetadata != corev1alpha1.PodMetadataSupported {
		return podMetadataUnsupported
	}
	return eligible
}

// meetsRequirements: the component exposes metrics, publishes logs and
// accepts connections if the class requires them.
func meetsRequirements(ct corev1alpha1.MonitoringComponentType, req monitoringv1alpha1.SourceRequirements) bool {
	if req.Metrics != nil && !servesMetrics(ct) {
		return false
	}
	if req.Logs != nil && !publishesLogs(ct) {
		return false
	}
	return req.Connection == nil || ct.Connection == corev1alpha1.ConnectionSupported
}

// offersSignal: the component publishes at least one of the signals the
// class consumes, so binding it collects something. A class that consumes
// no signal (e.g. connection-only) is judged on its requirements alone.
func offersSignal(ct corev1alpha1.MonitoringComponentType, signals monitoringv1alpha1.SourceSignals) bool {
	if signals.Metrics == nil && signals.Logs == nil {
		return true
	}
	return (signals.Metrics != nil && servesMetrics(ct)) || (signals.Logs != nil && publishesLogs(ct))
}

func servesMetrics(ct corev1alpha1.MonitoringComponentType) bool {
	return ct.Metrics != "" && ct.Metrics != corev1alpha1.MetricsSourceNone
}

func publishesLogs(ct corev1alpha1.MonitoringComponentType) bool {
	return ct.Logs != nil
}

// kindUnsupportedMessage names the kinds the class accepts and those the
// component types have.
func kindUnsupportedMessage(provider *corev1alpha1.Provider, class *monitoringv1alpha1.MonitoringClass, componentTypes []string) string {
	kinds := make(map[string]struct{})
	for _, t := range componentTypes {
		if k := provider.Spec.ComponentTypes[t].Kind; k != "" {
			kinds[k] = struct{}{}
		}
	}
	found := "no component type declares a kind"
	if len(kinds) > 0 {
		found = "found " + strings.Join(slices.Sorted(maps.Keys(kinds)), ", ")
	}
	return fmt.Sprintf("no component is of a kind MonitoringClass %q supports (%s); %s",
		class.Name, strings.Join(class.Spec.ExtensionManaged.Requires.Kinds, ", "), found,
	)
}

// disruption is what binding the class does to a component's pods: an
// exporter or a log tailer is started as a sidecar and requested pod
// metadata is rendered into the pod template, all of which roll them.
func disruption(ct corev1alpha1.MonitoringComponentType, em *monitoringv1alpha1.ExtensionManagedFulfilment) monitoringv1alpha1.Disruption {
	signals := em.EffectiveSignals()
	if signals.Metrics != nil && ct.Metrics == corev1alpha1.MetricsSourceExporter {
		return monitoringv1alpha1.DisruptionRollingRestart
	}
	if signals.Logs != nil && ct.Logs != nil && ct.Logs.Source == corev1alpha1.LogsSourceSidecar {
		return monitoringv1alpha1.DisruptionRollingRestart
	}
	if em.PodMetadata != nil {
		return monitoringv1alpha1.DisruptionRollingRestart
	}
	return monitoringv1alpha1.DisruptionNone
}
