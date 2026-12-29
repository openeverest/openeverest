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
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/log"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/validation"
)

// storageRecord is what the runtime records about a component's storage
// before the provider is handed it: the storage type, and the component's
// type it holds for.
type storageRecord struct {
	componentType string
	storageType   oecorev1.StorageType
}

// checkStorageTypes reports whether the spec keeps the storage type of each
// component that status.components records. A spec that changes one is
// rejected as a whole, like a spec Validate rejects: the provider is not
// called, so the engine keeps the storage it was given last. Admission
// refuses the write too, but it fails open, so this is the check that holds.
// A write that gives a component another type, a component added and a
// storage without a recorded type are not checked, as at admission.
func checkStorageTypes(ctx context.Context, p *pass) bool {
	in := p.in
	previous := validation.RecordedStorageTypes(in, in.Status.Components)
	errs := validation.CheckStorageTypes(field.NewPath("spec", "components"), in, previous)
	if len(errs) == 0 {
		return true
	}
	message := validation.Summary(errs)
	log.FromContext(ctx).Info("Storage type change refused", "errors", message)
	p.reject(oecorev1.ReasonValidationFailed, message)
	meta.RemoveStatusCondition(&in.Status.Conditions, oecorev1.ConditionSpecOutdated)

	return false
}

// storageTypesToRecord returns the record of each component of in whose
// storage the stored status does not record yet, or records for another
// component type or storage type. A check that passed lets only those
// through that may take a new type. A Persistent storage without a size is
// not recorded: only an Instance stored before the size was required has
// one, and it may still take any type.
func storageTypesToRecord(in *oecorev1.Instance, stored []oecorev1.ComponentStatus) map[string]storageRecord {
	recorded := storageRecords(stored)
	var records map[string]storageRecord
	for name, c := range in.Spec.Components {
		if c.Storage == nil {
			continue
		}
		storageType := cmp.Or(c.Storage.Type, oecorev1.StorageTypePersistent)
		if storageType == oecorev1.StorageTypePersistent && c.Storage.Size.IsZero() {
			continue
		}
		want := storageRecord{componentType: c.Type, storageType: storageType}
		if recorded[name] == want {
			continue
		}
		if records == nil {
			records = make(map[string]storageRecord)
		}
		records[name] = want
	}

	return records
}

// storageRecords returns the storage records components hold, by component.
func storageRecords(components []oecorev1.ComponentStatus) map[string]storageRecord {
	records := make(map[string]storageRecord, len(components))
	for _, c := range components {
		if c.Storage != nil && c.Storage.Type != "" {
			records[c.Name] = storageRecord{componentType: c.Type, storageType: c.Storage.Type}
		}
	}

	return records
}

// withStorageRecords returns components with records written into them,
// adding an entry for a component components does not list yet.
func withStorageRecords(components []oecorev1.ComponentStatus, records map[string]storageRecord) []oecorev1.ComponentStatus {
	components = withComponents(components, slices.Collect(maps.Keys(records)))
	for i := range components {
		record, ok := records[components[i].Name]
		if !ok {
			continue
		}
		components[i].Type = record.componentType
		if components[i].Storage == nil {
			components[i].Storage = &oecorev1.ComponentStorageStatus{}
		}
		components[i].Storage.Type = record.storageType
	}

	return components
}

// withComponents returns components with an entry for each of names, in the
// order of their names when one had to be added.
func withComponents(components []oecorev1.ComponentStatus, names []string) []oecorev1.ComponentStatus {
	added := false
	for _, name := range names {
		if !slices.ContainsFunc(components, func(c oecorev1.ComponentStatus) bool { return c.Name == name }) {
			components = append(components, oecorev1.ComponentStatus{Name: name})
			added = true
		}
	}
	if added {
		slices.SortStableFunc(components, func(a, b oecorev1.ComponentStatus) int { return cmp.Compare(a.Name, b.Name) })
	}

	return components
}

// unrecorded returns the names, in order, of the components whose record
// components does not hold.
func unrecorded(components []oecorev1.ComponentStatus, records map[string]storageRecord) []string {
	held := storageRecords(components)
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(records)) {
		if held[name] != records[name] {
			missing = append(missing, name)
		}
	}

	return missing
}

// recordedStorage returns the storage records of the stored status for the
// components of the spec that have storage. A component removed from the
// spec, or whose storage a change of its type removed, loses its record.
func (p *pass) recordedStorage() map[string]storageRecord {
	records := storageRecords(p.stored.Components)
	for name := range records {
		if c, ok := p.in.Spec.Components[name]; !ok || c.Storage == nil {
			delete(records, name)
		}
	}

	return records
}

// dropUnkeptStorageRecords clears the storage records of in's components
// that u, the object the API server wrote, does not have: an Instance CRD
// older than the fields drops them.
func dropUnkeptStorageRecords(in *oecorev1.Instance, u *unstructured.Unstructured) {
	type kept struct{ storageType, componentType bool }
	written := make(map[string]kept)
	list, _, _ := unstructured.NestedFieldNoCopy(u.Object, "status", "components")
	entries, _ := list.([]any)
	for _, entry := range entries {
		c, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, _ := c["name"].(string)
		_, storageType, _ := unstructured.NestedFieldNoCopy(c, "storage", "type")
		_, componentType := c["type"]
		written[name] = kept{storageType: storageType, componentType: componentType}
	}
	for i := range in.Status.Components {
		c := &in.Status.Components[i]
		if c.Storage == nil || c.Storage.Type == "" {
			continue
		}
		if w := written[c.Name]; w.storageType && (c.Type == "" || w.componentType) {
			continue
		}
		c.Type = ""
		c.Storage.Type = ""
		if c.Storage.Size == nil {
			c.Storage = nil
		}
	}
}

// storageNotRecordedMessage says that the storage types of the components
// could not be recorded, and what fixes it.
func storageNotRecordedMessage(components []string) string {
	noun := "component"
	if len(components) > 1 {
		noun = "components"
	}

	return "The storage type of " + noun + " " + strings.Join(components, ", ") +
		" could not be recorded in status.components[].storage.type: the Instance CRD does not have the field, " +
		"as it is older than this provider's provider-runtime. " +
		"The provider is not called until the storage type is recorded; upgrade OpenEverest."
}

// storageLog renders records for a log line, as component=type.
func storageLog(records map[string]storageRecord) []string {
	out := make([]string, 0, len(records))
	for _, name := range slices.Sorted(maps.Keys(records)) {
		out = append(out, name+"="+string(records[name].storageType))
	}

	return out
}
