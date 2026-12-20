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

package reconciler

import (
	"context"
	"encoding/json"
	"net/http"

	jsonpatch "github.com/evanphx/json-patch/v5"
	admissionv1 "k8s.io/api/admission/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/openeverest/openeverest/v2/api/core/v1alpha1"
)

// DefaultingPath is where the Instance defaulting webhook is served. The API
// server calls mutating webhooks before validating ones, so the validation at
// AdmissionPath checks the filled-in Instance.
const DefaultingPath = "/admission/instances/default"

// instanceDefaulting fills a new Instance of this provider with the topology
// and component defaults its Provider declares.
type instanceDefaulting struct {
	provider providerAdapter
	client   client.Client
	decoder  admission.Decoder
}

// Handle defaults on create only, so a provider release that changes its
// defaults never resizes a running instance.
func (d *instanceDefaulting) Handle(ctx context.Context, req admission.Request) admission.Response {
	if req.Operation != admissionv1.Create {
		return admission.Allowed("")
	}
	in := &v1alpha1.Instance{}
	if err := d.decoder.DecodeRaw(req.Object, in); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if in.Spec.ProviderRef.Name != d.provider.Name() {
		return admission.Allowed("")
	}
	provider := &v1alpha1.Provider{}
	if err := d.client.Get(ctx, client.ObjectKey{Name: in.Spec.ProviderRef.Name}, provider); err != nil {
		// Validation reports a missing Provider; defaulting has nothing to add.
		log.FromContext(ctx).Info("Admitting an Instance without defaults", "reason", err.Error())
		return admission.Allowed("")
	}

	base, err := json.Marshal(map[string]any{"spec": instanceDefaults(in, &provider.Spec)})
	if err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	// The request is merged over the defaults, so whatever it sets wins, and
	// fields this build does not know, from a newer core, are kept.
	filled, err := jsonpatch.MergePatch(base, req.Object.Raw)
	if err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	return admission.PatchResponseFromRaw(req.Object.Raw, filled)
}

// instanceDefaults is the Instance spec that provider declares for in: its
// topology, and the defaults of each component that is required or that in
// lists.
func instanceDefaults(in *v1alpha1.Instance, provider *v1alpha1.ProviderSpec) map[string]any {
	spec := make(map[string]any)
	topology := in.GetTopologyType()
	if topology == "" && provider.DefaultTopology != "" {
		topology = provider.DefaultTopology
		spec["topology"] = map[string]any{"type": topology}
	}
	components := make(map[string]any)
	for name, c := range provider.Topologies[topology].Components {
		if _, listed := in.Spec.Components[name]; c.Defaults != nil && (listed || !c.Optional) {
			components[name] = c.Defaults
		}
	}
	if len(components) > 0 {
		spec["components"] = components
	}
	return spec
}
