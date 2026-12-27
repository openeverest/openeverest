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
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/util/validation/field"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	"github.com/openeverest/openeverest/api/v2/core/v1alpha1"
)

// checkStorage refuses a Persistent storage whose size is not greater than
// 0, and a storage type other than Persistent that the component's
// supportedFields do not declare.
//
// The CRD's rule on size misses spellings of zero such as 0m, 0.0 or 0Pi,
// which a quantity CEL rule would catch but exceeds the cost budget, so the
// size is checked here too. An Instance stored without a size before it was
// required fails this check: the admission ratchet and SpecOutdated keep it
// running while its storage is unchanged.
func checkStorage(in *v1alpha1.Instance, spec *v1alpha1.ProviderSpec) field.ErrorList {
	// The topology the provider runs: an Instance without a topology type
	// runs the default one.
	topologyName := in.GetTopologyType()
	if topologyName == "" {
		topologyName = spec.DefaultTopology
	}
	topology := spec.Topologies[topologyName]

	var errs field.ErrorList
	componentsPath := field.NewPath("spec", "components")
	for _, name := range slices.Sorted(maps.Keys(in.Spec.Components)) {
		storage := in.Spec.Components[name].Storage
		if storage == nil {
			continue
		}
		path := componentsPath.Key(name).Child("storage")
		storageType := effectiveStorageType(storage)
		if storageType == v1alpha1.StorageTypePersistent {
			if storage.Size.Sign() <= 0 {
				errs = append(errs, field.Invalid(path.Child("size"), storage.Size.String(), "must be greater than 0"))
			}
			continue
		}
		if _, ok := spec.Components[name]; !ok {
			// The catalog reports a component the provider does not declare.
			continue
		}
		if !DeclaresStorageType(topology.Components[name].SupportedFields, storageType) {
			errs = append(errs, unsupportedStorageType(path.Child("type"), in.Spec.ProviderRef.Name, name, topologyName, storageType))
		}
	}
	return errs
}

// unsupportedStorageType is the error for a storage type the provider does
// not declare for the component in the topology.
func unsupportedStorageType(
	path *field.Path,
	provider, component, topology string,
	storageType v1alpha1.StorageType,
) *field.Error {
	detail := fmt.Sprintf("provider %s does not support %s storage for component %s", provider, storageType, component)
	if topology != "" {
		detail += fmt.Sprintf(" in the %s topology", topology)
	}
	return &field.Error{Type: field.ErrorTypeNotSupported, Field: path.String(), BadValue: string(storageType), Detail: detail}
}

// DeclaresStorageType reports whether supportedFields, a component's
// declaration for a topology, accept storageType. Persistent, the default,
// is always accepted. Any other type must be listed in the enum of
// storage.properties.type: unlike the other fields, a missing declaration,
// or a declaration of storage as a whole, does not accept it, so a type
// added to the API later is refused until a provider lists it. Run applies
// it to every component.
func DeclaresStorageType(supported *common.ParametersSchema, storageType v1alpha1.StorageType) bool {
	if storageType == v1alpha1.StorageTypePersistent {
		return true
	}
	if supported == nil || supported.OpenAPIV3Schema == nil {
		return false
	}
	property, ok := supported.OpenAPIV3Schema.Properties["storage"].Properties["type"]
	if !ok {
		return false
	}
	for _, value := range property.Enum {
		var listed string
		if json.Unmarshal(value.Raw, &listed) == nil && listed == string(storageType) {
			return true
		}
	}
	return false
}

// CheckStorageTypes refuses a component whose storage type differs from
// the one previous holds for it: no provider supports changing it yet.
// path is the path of spec.components. A component previous does not name,
// or that has no storage now, is not checked, so the caller leaves out
// every component that may take any type. A type "" is Persistent, in
// previous as in the Instance.
//
// At admission, Run builds previous from the stored Instance: the types its
// status records, then its spec. The reconciler builds it with
// RecordedStorageTypes from the types the Instance's status records.
func CheckStorageTypes(path *field.Path, in *v1alpha1.Instance, previous map[string]v1alpha1.StorageType) field.ErrorList {
	var errs field.ErrorList
	for _, name := range slices.Sorted(maps.Keys(in.Spec.Components)) {
		was, ok := previous[name]
		storage := in.Spec.Components[name].Storage
		if !ok || storage == nil {
			continue
		}
		if was == "" {
			was = v1alpha1.StorageTypePersistent
		}
		if now := effectiveStorageType(storage); now != was {
			errs = append(errs, field.Forbidden(path.Key(name).Child("storage", "type"), fmt.Sprintf(
				"storage.type cannot change from %s to %s: set it back to %s", was, now, was,
			)))
		}
	}
	return errs
}

// RecordedStorageTypes returns the storage type each component of in must
// keep by recorded, status.components of the stored Instance: the storage
// type the reconciler recorded for the component before the provider was
// handed its storage. A component that has no storage in in, or no type
// recorded, is left out, and so is a component that in gives another type
// than the one recorded with its storage type: a write that changes a
// component's type may change or drop its storage.
//
// The reconciler passes the result to CheckStorageTypes. Admission uses it
// too, before it falls back to the stored spec.
func RecordedStorageTypes(in *v1alpha1.Instance, recorded []v1alpha1.ComponentStatus) map[string]v1alpha1.StorageType {
	previous := make(map[string]v1alpha1.StorageType, len(recorded))
	for _, record := range recorded {
		now, ok := in.Spec.Components[record.Name]
		switch {
		case !ok || now.Storage == nil:
		case record.Storage == nil || record.Storage.Type == "":
		case componentTypeChanged(record.Type, now.Type):
		default:
			previous[record.Name] = record.Storage.Type
		}
	}
	return previous
}

// storageTypesBefore returns the storage type of every component whose type
// in may not change, by old, the stored Instance. A type its status records
// comes first: comparing with the stored spec alone would refuse setting
// back a type that got in while the webhook was down. A component without a
// recorded type falls back to old's spec, where it takes any type when it
// had no storage, when the write also changes its type, which may change or
// drop its storage, and when its storage was Persistent without a size.
// Only an Instance stored before the size was required has one, and alpha.2
// had no storage.type, so its storage: {} may be what Ephemeral now says.
func storageTypesBefore(in, old *v1alpha1.Instance) map[string]v1alpha1.StorageType {
	previous := RecordedStorageTypes(in, old.Status.Components)
	recorded := make(map[string]bool, len(old.Status.Components))
	for _, c := range old.Status.Components {
		recorded[c.Name] = c.Storage != nil && c.Storage.Type != ""
	}
	for name, was := range old.Spec.Components {
		now, ok := in.Spec.Components[name]
		switch {
		case recorded[name]:
		case !ok || was.Storage == nil:
		case componentTypeChanged(was.Type, now.Type):
		case !was.Storage.IsEphemeral() && was.Storage.Size.IsZero():
		default:
			previous[name] = effectiveStorageType(was.Storage)
		}
	}
	return previous
}

// componentTypeChanged reports whether a component's type changed from was
// to now. Setting a type where none was set is not a change.
func componentTypeChanged(was, now string) bool {
	return was != "" && now != "" && was != now
}

// effectiveStorageType is the type of storage, Persistent when it is unset.
func effectiveStorageType(storage *v1alpha1.Storage) v1alpha1.StorageType {
	if storage.Type == "" {
		return v1alpha1.StorageTypePersistent
	}
	return storage.Type
}
