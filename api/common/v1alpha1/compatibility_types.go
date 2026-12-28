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

package v1alpha1

// Compatibility is whether a class can be used with what it is judged
// against. Pending may still become Compatible without a change of either
// object, such as when a late object appears or a controller catches up;
// Incompatible needs one.
//
// +kubebuilder:validation:Enum=Compatible;Pending;Incompatible
type Compatibility string

// Compatibility levels.
const (
	CompatibilityCompatible   = Compatibility("Compatible")
	CompatibilityPending      = Compatibility("Pending")
	CompatibilityIncompatible = Compatibility("Incompatible")
)

// ProviderVerdict is a class's verdict on one Provider: whether Instances of
// the Provider can use the class. Every class kind publishes its verdicts in
// status.providers with this shape, embedding it when it adds fields of its
// own, so a client decides whether it can use a class with a Provider from
// Compatibility alone, whatever the kind of the class.
type ProviderVerdict struct {
	// Name is the Provider name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// Compatibility is whether Instances of the Provider can use the class.
	// +kubebuilder:validation:Required
	Compatibility Compatibility `json:"compatibility"`
	// Reason is why the class is not Compatible.
	// +kubebuilder:validation:MaxLength=1024
	// +optional
	Reason string `json:"reason,omitempty"`
	// Message is the human-readable detail of Reason.
	// +kubebuilder:validation:MaxLength=32768
	// +optional
	Message string `json:"message,omitempty"`
	// ClassGeneration is the generation of the class the entry was computed
	// for. An entry for another generation counts as Pending.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ClassGeneration int64 `json:"classGeneration,omitempty"`
}
