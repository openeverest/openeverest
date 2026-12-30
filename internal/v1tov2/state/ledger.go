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

package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
)

const (
	// LedgerBlob is the name of the ledger's blob.
	LedgerBlob = "ledger"
	// ExportBlob is the name of the export's blob.
	ExportBlob = "export"
	// LedgerFile is the copy of the ledger in the work directory.
	LedgerFile = "ledger.json"
)

// Ledger is what prepare recorded about v1, by UID, and what the phases
// since removed from it. Every mutation of a v1 object targets an object of
// the ledger, and every step that removes information records it here
// before it mutates (write-ahead), so that rollback can put it back.
type Ledger struct {
	// SystemNamespaceUID is the UID of the system namespace, which every
	// verification asserts unchanged: v1's password hashes are salted
	// with it.
	SystemNamespaceUID types.UID `json:"systemNamespaceUid"`
	// DBNamespaces are v1's DB namespaces, with their UIDs.
	DBNamespaces []kube.ObjRef `json:"dbNamespaces,omitempty"`
	// V1Releases are the v1 Helm releases: the main one, then one per DB
	// namespace.
	V1Releases []ReleaseRecord `json:"v1Releases,omitempty"`
	// V1Objects are the everest.percona.com objects.
	V1Objects []kube.ObjRef `json:"v1Objects,omitempty"`
	// Workloads are the v1 Deployments everest-operator and everest-server.
	Workloads []WorkloadRecord `json:"workloads,omitempty"`
	// Webhooks are the v1 webhook configurations, whose Service is a v1
	// Service.
	Webhooks []kube.ObjRef `json:"webhooks,omitempty"`
	// OLM are the OLM objects of each DB namespace.
	OLM []OLMRecord `json:"olm,omitempty"`
	// APIServices are those served from namespaces the v1 release renders.
	APIServices []kube.ObjRef `json:"apiServices,omitempty"`
	// PerconaCRs are the Percona custom resources of the databases.
	PerconaCRs []PerconaCRRecord `json:"perconaCRs,omitempty"`

	// Write-ahead records.
	StrippedOwnerRefs  []OwnerRefRecord  `json:"strippedOwnerRefs,omitempty"`
	StrippedFinalizers []FinalizerRecord `json:"strippedFinalizers,omitempty"`
	AddedLabels        []LabelRecord     `json:"addedLabels,omitempty"`
	Pins               []PinRecord       `json:"pins,omitempty"`
	// RemovedMarks are the marks adopt removed from the Percona
	// operators' backups of the databases, before their handover.
	RemovedMarks []MarkRecord `json:"removedMarks,omitempty"`
	// V1Removals are what finalize removed of v1 besides the objects of
	// its kinds: its platform Secrets and ConfigMaps, and its marks on
	// the namespaces.
	V1Removals []V1Removal `json:"v1Removals,omitempty"`
	// SwitchSnapshot is the pods of the DB namespaces when switch started:
	// taken again by each run of switch until freeze-v1 is done, then kept.
	SwitchSnapshot *PodSnapshot `json:"switchSnapshot,omitempty"`
	// V2Releases are the releases switch installed, by record Secret UID.
	V2Releases []ReleaseRecord `json:"v2Releases,omitempty"`
}

// ReleaseRecord is a Helm release.
type ReleaseRecord struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Revision  int    `json:"revision"`
	Chart     string `json:"chart"`
	Version   string `json:"version"`
	// Status is the status of the revision, e.g. deployed.
	Status string `json:"status,omitempty"`
	// Records are the Secrets of the release's revisions.
	Records []kube.ObjRef `json:"records,omitempty"`
	// Objects are the objects of the revision's manifest.
	Objects []kube.ObjRef `json:"objects,omitempty"`
}

// WorkloadRecord is a v1 Deployment and its replicas before switch.
type WorkloadRecord struct {
	kube.ObjRef `json:",inline"`

	Replicas int32 `json:"replicas"`
}

// OLMRecord is what OLM has in a DB namespace.
type OLMRecord struct {
	Namespace     string               `json:"namespace"`
	Subscriptions []SubscriptionRecord `json:"subscriptions,omitempty"`
	CSVs          []kube.ObjRef        `json:"csvs,omitempty"`
	// CSVPhases is the phase each of CSVs had, by name.
	CSVPhases      map[string]string `json:"csvPhases,omitempty"`
	InstallPlans   []kube.ObjRef     `json:"installPlans,omitempty"`
	OperatorGroups []kube.ObjRef     `json:"operatorGroups,omitempty"`
	// Deployments are the Deployments OLM owns (label olm.owner).
	Deployments []kube.ObjRef `json:"deployments,omitempty"`
	// Leftovers are what v1's operators created in the namespace at run
	// time, which nothing deletes with them and v2 doesn't use: their
	// leader-election Leases and the PXC operator's webhook certificate.
	// Finalize deletes them.
	Leftovers []kube.ObjRef `json:"leftovers,omitempty"`
	// Operators are the cluster-scoped OLM Operator objects, named
	// <package>.<namespace>, that OLM made for the Subscriptions of the
	// namespace. Nothing deletes them with the Subscriptions; finalize
	// --remove-olm-crds does, before OLM's CRDs.
	Operators []kube.ObjRef `json:"operators,omitempty"`
}

// SubscriptionRecord is an OLM Subscription.
type SubscriptionRecord struct {
	kube.ObjRef `json:",inline"`

	Channel      string `json:"channel,omitempty"`
	Source       string `json:"source,omitempty"`
	InstalledCSV string `json:"installedCsv,omitempty"`
}

// PerconaCRRecord is the Percona custom resource of a database, and its
// volumes.
type PerconaCRRecord struct {
	kube.ObjRef `json:",inline"`

	Engine string      `json:"engine"`
	PVCs   []types.UID `json:"pvcs,omitempty"`
}

// OwnerRefRecord is the owner references a step removed from an object.
type OwnerRefRecord struct {
	Object    kube.ObjRef             `json:"object"`
	OwnerRefs []metav1.OwnerReference `json:"ownerRefs"`
}

// FinalizerRecord is the finalizers a step removed from an object.
type FinalizerRecord struct {
	Object     kube.ObjRef `json:"object"`
	Finalizers []string    `json:"finalizers"`
}

// LabelRecord is the labels a step added to an object.
type LabelRecord struct {
	Object kube.ObjRef       `json:"object"`
	Labels map[string]string `json:"labels"`
}

// V1Removal is what finalize removed of v1 from an object that isn't of
// v1's kinds: the object itself, when Deleted, or the labels and
// annotations it removed, with their values.
type V1Removal struct {
	Object      kube.ObjRef       `json:"object"`
	Deleted     bool              `json:"deleted,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// MarkRecord is what adopt removed from a Percona operator's backup so
// that v2's provider doesn't mirror it to a Backup, and the operator's
// schedule doesn't count it in the backups it keeps: the labels, with
// their values, and generateName and schedulerName, "" when not removed.
type MarkRecord struct {
	Object        kube.ObjRef       `json:"object"`
	Labels        map[string]string `json:"labels,omitempty"`
	GenerateName  string            `json:"generateName,omitempty"`
	SchedulerName string            `json:"schedulerName,omitempty"`
}

// PinRecord is an init image switch pinned on a Percona custom resource.
type PinRecord struct {
	Object kube.ObjRef `json:"object"`
	// Field is the JSON pointer of the field, e.g. /spec/initImage.
	Field string `json:"field"`
	Image string `json:"image"`
	// Previous is the field's value before, "" when it was unset.
	Previous  string `json:"previous,omitempty"`
	CRVersion string `json:"crVersion,omitempty"`
}

// PodSnapshot is the pods of the DB namespaces at a point in time, with
// what switch verifies against: the StatefulSets of the databases, and
// what of the cluster's API was broken already.
type PodSnapshot struct {
	At   metav1.Time `json:"at"`
	Pods []PodRecord `json:"pods"`
	// StatefulSets are the StatefulSets of the Percona clusters: one whose
	// spec changes rolls its pods, later.
	StatefulSets []StatefulSetRecord `json:"statefulSets,omitempty"`
	// Broken is what of the cluster's API was broken before switch, and
	// that switch leaves as it is, nil when nothing was.
	Broken *BrokenAPI `json:"broken,omitempty"`
}

// StatefulSetRecord is a StatefulSet, its generation and its update
// revision.
type StatefulSetRecord struct {
	kube.ObjRef

	Generation     int64  `json:"generation"`
	UpdateRevision string `json:"updateRevision,omitempty"`
}

// BrokenAPI is what of the cluster's API is broken: API groups discovery
// fails for, unavailable APIServices, and Services that admission webhooks
// call and that don't exist.
type BrokenAPI struct {
	// Groups are group/version, e.g. metrics.k8s.io/v1beta1.
	Groups []string `json:"groups,omitempty"`
	// APIServices are names, e.g. v1beta1.metrics.k8s.io.
	APIServices []string `json:"apiServices,omitempty"`
	// WebhookServices are namespace/name.
	WebhookServices []string `json:"webhookServices,omitempty"`
}

// Empty reports whether nothing is broken.
func (b *BrokenAPI) Empty() bool {
	return b == nil || len(b.Groups)+len(b.APIServices)+len(b.WebhookServices) == 0
}

// String lists what is broken, by kind.
func (b *BrokenAPI) String() string {
	if b.Empty() {
		return "nothing"
	}
	var parts []string
	for _, p := range []struct {
		what  string
		items []string
	}{
		{"API groups discovery fails for", b.Groups},
		{"unavailable APIServices", b.APIServices},
		{"Services that admission webhooks call and that don't exist", b.WebhookServices},
	} {
		if len(p.items) > 0 {
			parts = append(parts, p.what+": "+strings.Join(p.items, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// PodRecord is a pod and the restart count of each of its containers.
type PodRecord struct {
	Namespace string           `json:"namespace"`
	Name      string           `json:"name"`
	UID       types.UID        `json:"uid"`
	Restarts  map[string]int32 `json:"restarts,omitempty"`
}

// AddStrippedOwnerRefs records that refs are removed from obj, merging with
// what is recorded by (object UID, owner UID): recording twice is harmless.
func (l *Ledger) AddStrippedOwnerRefs(obj kube.ObjRef, refs ...metav1.OwnerReference) {
	i := slices.IndexFunc(l.StrippedOwnerRefs, func(r OwnerRefRecord) bool { return r.Object.UID == obj.UID })
	if i < 0 {
		l.StrippedOwnerRefs = append(l.StrippedOwnerRefs, OwnerRefRecord{Object: obj})
		i = len(l.StrippedOwnerRefs) - 1
	}
	rec := &l.StrippedOwnerRefs[i]
	for _, ref := range refs {
		if !slices.ContainsFunc(rec.OwnerRefs, func(r metav1.OwnerReference) bool { return r.UID == ref.UID }) {
			rec.OwnerRefs = append(rec.OwnerRefs, ref)
		}
	}
}

// AddStrippedFinalizers records that finalizers are removed from obj,
// merging by (object UID, finalizer).
func (l *Ledger) AddStrippedFinalizers(obj kube.ObjRef, finalizers ...string) {
	i := slices.IndexFunc(l.StrippedFinalizers, func(r FinalizerRecord) bool { return r.Object.UID == obj.UID })
	if i < 0 {
		l.StrippedFinalizers = append(l.StrippedFinalizers, FinalizerRecord{Object: obj})
		i = len(l.StrippedFinalizers) - 1
	}
	rec := &l.StrippedFinalizers[i]
	for _, f := range finalizers {
		if !slices.Contains(rec.Finalizers, f) {
			rec.Finalizers = append(rec.Finalizers, f)
		}
	}
}

// AddV1Removal records r, merging it with the record of the same object,
// by UID.
func (l *Ledger) AddV1Removal(r V1Removal) {
	i := slices.IndexFunc(l.V1Removals, func(have V1Removal) bool { return have.Object.UID == r.Object.UID })
	if i < 0 {
		l.V1Removals = append(l.V1Removals, V1Removal{Object: r.Object})
		i = len(l.V1Removals) - 1
	}
	rec := &l.V1Removals[i]
	rec.Deleted = rec.Deleted || r.Deleted
	for k, v := range r.Labels {
		if rec.Labels == nil {
			rec.Labels = make(map[string]string)
		}
		rec.Labels[k] = v
	}
	for k, v := range r.Annotations {
		if rec.Annotations == nil {
			rec.Annotations = make(map[string]string)
		}
		rec.Annotations[k] = v
	}
}

// AddLabels records that labels are added to obj, merging by (object UID,
// label key).
func (l *Ledger) AddLabels(obj kube.ObjRef, labels map[string]string) {
	i := slices.IndexFunc(l.AddedLabels, func(r LabelRecord) bool { return r.Object.UID == obj.UID })
	if i < 0 {
		l.AddedLabels = append(l.AddedLabels, LabelRecord{Object: obj, Labels: make(map[string]string)})
		i = len(l.AddedLabels) - 1
	}
	maps.Copy(l.AddedLabels[i].Labels, labels)
}

// AddRemovedMarks records that the marks of rec are removed from its
// object, merging by object UID: the first value recorded of a mark is
// kept, the one the object had before adopt.
func (l *Ledger) AddRemovedMarks(rec MarkRecord) {
	i := slices.IndexFunc(l.RemovedMarks, func(r MarkRecord) bool { return r.Object.UID == rec.Object.UID })
	if i < 0 {
		l.RemovedMarks = append(l.RemovedMarks, MarkRecord{Object: rec.Object})
		i = len(l.RemovedMarks) - 1
	}
	have := &l.RemovedMarks[i]
	for k, v := range rec.Labels {
		if _, ok := have.Labels[k]; ok {
			continue
		}
		if have.Labels == nil {
			have.Labels = make(map[string]string)
		}
		have.Labels[k] = v
	}
	if have.GenerateName == "" {
		have.GenerateName = rec.GenerateName
	}
	if have.SchedulerName == "" {
		have.SchedulerName = rec.SchedulerName
	}
}

// AddPin records a pin, merging by (object UID, field): the first record of
// a pin keeps the previous value.
func (l *Ledger) AddPin(p PinRecord) {
	if slices.ContainsFunc(l.Pins, func(r PinRecord) bool { return r.Object.UID == p.Object.UID && r.Field == p.Field }) {
		return
	}
	l.Pins = append(l.Pins, p)
}

// AddV2Release records a release switch installed, merging by name and
// namespace: the latest record wins.
func (l *Ledger) AddV2Release(r ReleaseRecord) {
	i := slices.IndexFunc(l.V2Releases, func(have ReleaseRecord) bool {
		return have.Name == r.Name && have.Namespace == r.Namespace
	})
	if i < 0 {
		l.V2Releases = append(l.V2Releases, r)
		return
	}
	l.V2Releases[i] = r
}

// LedgerStore keeps the ledger as the blob LedgerBlob, referenced by the
// progress record, and mirrors it to the work directory.
type LedgerStore struct {
	blobs    *BlobStore
	progress *Store
	// workdir is the work directory, "" for none.
	workdir string

	mu     sync.Mutex
	ledger *Ledger
}

// NewLedgerStore returns the store of the ledger.
func NewLedgerStore(blobs *BlobStore, progress *Store, workdir string) *LedgerStore {
	return &LedgerStore{blobs: blobs, progress: progress, workdir: workdir}
}

// ErrNoLedger is the error of Load when prepare hasn't recorded a ledger.
var ErrNoLedger = errors.New("no ledger recorded: run prepare first")

// Load returns the ledger, read from the cluster once and then kept. The
// caller must not modify it: Update does.
func (s *LedgerStore) Load(ctx context.Context) (*Ledger, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(ctx)
}

// Save writes l as the ledger, replacing any.
func (s *LedgerStore) Save(ctx context.Context, l *Ledger) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(ctx, l)
}

// Update applies mutate to a copy of the ledger and writes it before
// returning: the write-ahead of a step. The ledger isn't changed when
// mutate or the write fails.
func (s *LedgerStore) Update(ctx context.Context, mutate func(*Ledger) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.load(ctx)
	if err != nil {
		return err
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return fmt.Errorf("encode the ledger: %w", err)
	}
	next := &Ledger{}
	if err := json.Unmarshal(b, next); err != nil {
		return fmt.Errorf("copy the ledger: %w", err)
	}
	if err := mutate(next); err != nil {
		return err
	}
	return s.save(ctx, next)
}

func (s *LedgerStore) load(ctx context.Context) (*Ledger, error) {
	if s.ledger != nil {
		return s.ledger, nil
	}
	p, err := s.progress.Load(ctx)
	if err != nil {
		return nil, err
	}
	if p.Ledger.IsZero() {
		return nil, ErrNoLedger
	}
	data, err := s.blobs.Get(ctx, p.Ledger)
	if err != nil {
		return nil, fmt.Errorf("read the ledger: %w", err)
	}
	l := &Ledger{}
	if err := json.Unmarshal(data, l); err != nil {
		return nil, fmt.Errorf("decode the ledger: %w", err)
	}
	s.ledger = l
	return l, nil
}

func (s *LedgerStore) save(ctx context.Context, l *Ledger) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the ledger: %w", err)
	}
	if _, err := SaveBlob(ctx, s.blobs, s.progress, LedgerBlob, data, func(p *Progress) *BlobRef { return &p.Ledger }); err != nil {
		// Whether the swap was written is unknown: read it again next.
		s.ledger = nil
		return fmt.Errorf("write the ledger: %w", err)
	}
	s.ledger = l
	if s.workdir != "" {
		if err := WriteFile(filepath.Join(s.workdir, LedgerFile), data); err != nil {
			return fmt.Errorf("copy the ledger to the work directory: %w", err)
		}
	}
	return nil
}

// SaveBlob writes data as the blob name, swaps the reference field returns
// in the progress record to it, and then deletes the earlier generations.
// Once the swap is written the blob is saved: deleting the earlier
// generations is best effort, since the next save deletes them too.
func SaveBlob(ctx context.Context, blobs *BlobStore, progress *Store, name string, data []byte, field func(*Progress) *BlobRef) (BlobRef, error) {
	ref, err := blobs.Put(ctx, name, data)
	if err != nil {
		return BlobRef{}, err
	}
	if _, err := progress.Update(ctx, func(p *Progress) error {
		*field(p) = ref
		return nil
	}); err != nil {
		return BlobRef{}, err
	}
	_ = blobs.Prune(ctx, ref)
	return ref, nil
}

// The work directory holds credentials, so only its owner may read it.
const (
	DirMode  = 0o700
	FileMode = 0o600
)

// WriteFile writes data to path in one step, creating its directory with
// DirMode and the file with FileMode.
func WriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), DirMode); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, FileMode)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
