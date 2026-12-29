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

package assess

import (
	"fmt"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
)

// preExisting is what every finding about the cluster's API says: the
// migration works around it, and it isn't the migration's doing.
const preExisting = "The migration's switch works around it, as it was broken before switch started, but the cluster " +
	"has this problem already, migration or not."

// The remedies of the API health checks.
const (
	remedyAPIGroupDiscoveryFailed = "Nothing blocks the migration. To fix the cluster, find the APIService of the group " +
		"(kubectl get apiservices) and make what serves it answer again, or remove its registration if nothing uses " +
		"that API any more."
	remedyAPIServiceUnavailable = "Nothing blocks the migration. To fix the cluster, make the Service behind it serve " +
		"again (kubectl describe apiservice %s says why it isn't available), or remove the APIService if nothing " +
		"uses that API any more."
	remedyWebhookServiceUnavailable = "Nothing blocks the migration. To fix the cluster, restore the Service and the Pods " +
		"behind it, or remove the webhook configuration if what installed it is gone."
	remedyAPIHealthUnchecked = "Nothing blocks the migration. To have the API checked, run assess again with permission " +
		"to discover the cluster's API and to list APIServices, ValidatingWebhookConfigurations, " +
		"MutatingWebhookConfigurations, and the Services and EndpointSlices they call."
)

// checkAPIHealth warns about what of the cluster's API is broken already:
// API group versions whose discovery fails, APIServices that aren't
// Available, and admission webhooks whose Service is missing or has no
// ready endpoints; or that it couldn't check.
func checkAPIHealth(in *Input) []Finding {
	h := in.APIHealth
	if h != nil && h.Error != "" {
		msg := fmt.Sprintf("The cluster's API couldn't be checked for what is broken already (API group versions whose "+
			"discovery fails, APIServices that aren't Available, admission webhooks whose Service is missing), so none "+
			"is reported: %s.", h.Error,
		)
		return []Finding{warning(APIHealthUnchecked, msg, remedyAPIHealthUnchecked)}
	}
	if h.Empty() {
		return nil
	}
	var out []Finding
	for _, g := range h.Groups {
		msg := fmt.Sprintf("Discovery of the API group version %s fails: %s. Tools that read every API of the cluster, "+
			"such as kubectl api-resources, Helm and the deletion of namespaces, fail or stall on it too. %s",
			g.GroupVersion, g.Error, preExisting,
		)
		out = append(out, warning(APIGroupDiscoveryFailed, msg, remedyAPIGroupDiscoveryFailed))
	}
	for _, a := range h.APIServices {
		served := ""
		if a.Service != "" {
			served = ", served by Service " + a.Service + ","
		}
		why := ""
		switch {
		case a.Reason != "" && a.Message != "":
			why = fmt.Sprintf(" (%s: %s)", a.Reason, a.Message)
		case a.Reason != "":
			why = " (" + a.Reason + ")"
		}
		msg := fmt.Sprintf("APIService %s%s isn't Available%s, so the API it registers doesn't answer. %s",
			a.Name, served, why, preExisting,
		)
		out = append(out, warning(APIServiceUnavailable, msg, fmt.Sprintf(remedyAPIServiceUnavailable, a.Name)))
	}
	for _, w := range h.Webhooks {
		state := "has no ready endpoints"
		if w.ServiceMissing {
			state = "doesn't exist"
		}
		effect := "Its failure policy is Ignore, so the requests it matches go through unchecked."
		if w.FailurePolicy == string(admissionregistrationv1.Fail) {
			effect = "Its failure policy is Fail, so it refuses every request it matches."
		}
		msg := fmt.Sprintf("The webhook %s of %s %s calls Service %s, which %s. %s %s",
			w.Name, w.Kind, w.Configuration, w.Service, state, effect, preExisting,
		)
		out = append(out, warning(WebhookServiceUnavailable, msg, remedyWebhookServiceUnavailable))
	}
	return out
}
