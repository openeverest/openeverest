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

package handlers

import "strings"

// The reasons of the causes of a 403. A cause names what a request lacks,
// so a client can tell the user what to ask for or which input to change.
const (
	// ReasonMissingPermission is a grant the caller lacks on the object the
	// request acts on, or on that object because of part of the body, such
	// as backups:create on an instance for the schedules it declares.
	ReasonMissingPermission = "MissingPermission"
	// ReasonReferenceNotPermitted is a reference in the body to an object
	// the caller may not use.
	ReasonReferenceNotPermitted = "ReferenceNotPermitted"
	// ReasonPresetMismatch is a field at which an instance created with
	// instances:create-from-preset differs from its preset.
	ReasonPresetMismatch = "PresetMismatch"
	// ReasonNotFoundOrDenied is an object that does not exist or that the
	// caller may not see. It never names a grant: which one is needed
	// depends on the object, and naming it would tell that the object exists.
	ReasonNotFoundOrDenied = "NotFoundOrDenied"
	// ReasonPluginTokenDenied is a grant the plugin calling with a delegated
	// user token did not declare. The user may hold it; the plugin may not
	// use it for them. For a plugin workload token, it is a grant its Plugin
	// did not declare for the workload, or one the workload ceiling never
	// allows (spec 003 §10.4).
	ReasonPluginTokenDenied = "PluginTokenDenied"
)

// Cause is one reason a request failed. Its JSON has the fields of a
// Kubernetes StatusCause, so a 422 carries the same shape, and adds the
// grants a 403 needs.
type Cause struct {
	// Reason is the machine-readable kind of failure.
	Reason string `json:"reason,omitempty"`
	// Message says what is wrong, for a person.
	Message string `json:"message,omitempty"`
	// Field is the path of the body field the cause is about, if any.
	Field string `json:"field,omitempty"`
	// Required are the grants that would lift the cause, all of them. It
	// names only objects the request names.
	Required []Requirement `json:"required,omitempty"`
}

// Requirement is a grant: action on resource for an object. The object is
// given by its parts, so a client does not parse RBAC object strings.
type Requirement struct {
	Resource  string `json:"resource"`
	Action    string `json:"action"`
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

// NewRequirement returns the grant of action on resource for object, an RBAC
// object such as cluster, cluster/name or cluster/namespace/name.
func NewRequirement(resource, action, object string) Requirement {
	r := Requirement{Resource: resource, Action: action}
	parts := strings.Split(object, "/")
	switch len(parts) {
	case 1:
		r.Cluster = parts[0]
	case 2:
		r.Cluster, r.Name = parts[0], parts[1]
	default:
		r.Cluster, r.Namespace, r.Name = parts[0], parts[1], strings.Join(parts[2:], "/")
	}
	return r
}

// String renders the grant as policy writes it: resource:action:object.
func (r Requirement) String() string {
	parts := []string{r.Cluster}
	for _, part := range []string{r.Namespace, r.Name} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return r.Resource + ":" + r.Action + ":" + strings.Join(parts, "/")
}
