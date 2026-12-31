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
	"os"
	"slices"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/version"
)

const (
	// ProgressName is the name of the ConfigMap that holds the progress
	// record, in the system namespace.
	ProgressName = "openeverest-v1-to-v2-progress"
	// ProgressKey is the key of the record in the ConfigMap.
	ProgressKey = "progress.json"
	// ProgressSchemaVersion is the version of the record's format.
	ProgressSchemaVersion = 1
	// historyLimit is the number of events the record keeps.
	historyLimit = 100
)

// ErrNoProgress is the error of Load when no migration has started.
var ErrNoProgress = errors.New("no migration has started on this cluster")

// MigrationState is where the migration is.
type MigrationState string

// The states of a migration.
const (
	StatePrepared    MigrationState = "prepared"
	StateSwitching   MigrationState = "switching"
	StateSwitched    MigrationState = "switched"
	StateAdopting    MigrationState = "adopting"
	StateAdopted     MigrationState = "adopted"
	StateFinalizing  MigrationState = "finalizing"
	StateDone        MigrationState = "done"
	StateRollingBack MigrationState = "rolling-back"
	StateRolledBack  MigrationState = "rolled-back"
)

// StepState is where a phase, or a step of it, is.
type StepState string

// The states of a phase or a step.
const (
	StepPending StepState = "pending"
	StepRunning StepState = "running"
	StepFailed  StepState = "failed"
	StepDone    StepState = "done"
)

// DBState is where the migration of one database is.
type DBState string

// The states of a database.
const (
	// DBv1 is a database v1 still manages, or nobody manages after switch.
	DBv1 DBState = "v1"
	// DBAdopting is a database whose Instance exists: there is no going
	// back to v1 for it.
	DBAdopting DBState = "adopting"
	// DBAdopted is a database adopted and verified.
	DBAdopted DBState = "adopted"
	// DBVerificationFailed is a database adopted whose verification failed.
	DBVerificationFailed DBState = "verification-failed"
	// DBDropped is a database finalize --drop-unadopted left unmanaged.
	DBDropped DBState = "dropped"
)

// Progress is the progress record of a migration, kept in the ConfigMap
// ProgressName of the system namespace. It stays small: bulk data goes to
// blobs, which it references.
type Progress struct {
	SchemaVersion int `json:"schemaVersion"`
	// MigrationID is random, set by the first prepare.
	MigrationID string `json:"migrationId"`
	// Cluster is the cluster and the v1 installation migrated.
	Cluster report.Cluster `json:"cluster"`
	// Tool is the build that started the migration.
	Tool version.Info `json:"tool"`
	// LockSHA256 is the hash of the lockfile prepare ran with.
	LockSHA256 string `json:"lockSha256,omitempty"`
	// Export and Ledger reference the blobs of the export of v1 and of the
	// ledger.
	Export BlobRef        `json:"export,omitzero"`
	Ledger BlobRef        `json:"ledger,omitzero"`
	State  MigrationState `json:"state,omitempty"`
	// Phases are the phases and per-database scopes, e.g. switch or
	// adopt/db-a/orders, that ran.
	Phases          map[string]*PhaseProgress `json:"phases,omitempty"`
	Databases       []DatabaseProgress        `json:"databases,omitempty"`
	IgnoredBlockers []IgnoredBlocker          `json:"ignoredBlockers,omitempty"`
	// AcceptedRestarts are the database pods whose replacement or restarts
	// during switch the user accepted, with switch --accept-restarts.
	AcceptedRestarts []AcceptedRestart `json:"acceptedRestarts,omitempty"`
	// History holds the last events, oldest first.
	History []Event `json:"history,omitempty"`
	// Notes are what a phase did that the user should know of, beyond its
	// steps, as deleting an operator pod that ran on once deleted.
	Notes []string `json:"notes,omitempty"`
}

// AddNote adds note to the notes of p, once.
func (p *Progress) AddNote(note string) {
	if !slices.Contains(p.Notes, note) {
		p.Notes = append(p.Notes, note)
	}
}

// PhaseProgress is the progress of a phase, or of a per-database scope.
type PhaseProgress struct {
	State     StepState      `json:"state"`
	Attempts  int            `json:"attempts"`
	StartedAt *metav1.Time   `json:"startedAt,omitempty"`
	EndedAt   *metav1.Time   `json:"endedAt,omitempty"`
	Steps     []StepProgress `json:"steps,omitempty"`
	// Failure is why the phase failed last.
	Failure *report.Failure `json:"failure,omitempty"`
}

// StepProgress is the progress of one step.
type StepProgress struct {
	ID        string       `json:"id"`
	State     StepState    `json:"state"`
	Attempts  int          `json:"attempts"`
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	EndedAt   *metav1.Time `json:"endedAt,omitempty"`
	Error     string       `json:"error,omitempty"`
	// Host is the run that last ran the step.
	Host string `json:"host,omitempty"`
}

// DatabaseProgress is the progress of one database.
type DatabaseProgress struct {
	Namespace string  `json:"namespace"`
	Name      string  `json:"name"`
	Engine    string  `json:"engine"`
	State     DBState `json:"state"`
	// Step is the step of adopt the database is at.
	Step        string    `json:"step,omitempty"`
	InstanceUID types.UID `json:"instanceUid,omitempty"`
	// ReplacedPods are the pods adoption replaced.
	ReplacedPods []string `json:"replacedPods,omitempty"`
	// HandoverAt is when adopt handed the cluster over to the Instance,
	// and FirstV2BackupAt when v2's first full backup of it completed: v2
	// recovers to no point in time between the two.
	HandoverAt      *metav1.Time `json:"handoverAt,omitempty"`
	FirstV2BackupAt *metav1.Time `json:"firstV2BackupAt,omitempty"`
	// LeftoversRemoved records that adopt removed v1 fields the
	// provider's apply left on the custom resource: it does so once.
	LeftoversRemoved bool   `json:"leftoversRemoved,omitempty"`
	Error            string `json:"error,omitempty"`
}

// Key returns namespace/name.
func (d DatabaseProgress) Key() string { return d.Namespace + "/" + d.Name }

// IgnoredBlocker is a blocker --ignore-blocker let a phase proceed despite.
type IgnoredBlocker struct {
	Code  string      `json:"code"`
	Phase string      `json:"phase"`
	At    metav1.Time `json:"at"`
	Host  string      `json:"host"`
}

// AcceptedRestart is a database pod, namespace/name, whose replacement or
// restarts during switch the user accepted.
type AcceptedRestart struct {
	Pod  string      `json:"pod"`
	At   metav1.Time `json:"at"`
	Host string      `json:"host"`
}

// Event is an entry of the history.
type Event struct {
	At     metav1.Time `json:"at"`
	Host   string      `json:"host,omitempty"`
	Phase  string      `json:"phase"`
	Step   string      `json:"step,omitempty"`
	Result string      `json:"result"`
}

// Phase returns the progress of phase, or scope, adding it if missing.
func (p *Progress) Phase(name string) *PhaseProgress {
	if p.Phases == nil {
		p.Phases = make(map[string]*PhaseProgress)
	}
	ph, ok := p.Phases[name]
	if !ok {
		ph = &PhaseProgress{State: StepPending}
		p.Phases[name] = ph
	}
	return ph
}

// PhaseDone reports whether phase, or scope, is done.
func (p *Progress) PhaseDone(name string) bool {
	ph, ok := p.Phases[name]
	return ok && ph.State == StepDone
}

// Step returns the progress of the step id, adding it if missing.
func (ph *PhaseProgress) Step(id string) *StepProgress {
	for i := range ph.Steps {
		if ph.Steps[i].ID == id {
			return &ph.Steps[i]
		}
	}
	ph.Steps = append(ph.Steps, StepProgress{ID: id, State: StepPending})
	return &ph.Steps[len(ph.Steps)-1]
}

// Database returns the progress of the database namespace/name, or nil.
func (p *Progress) Database(namespace, name string) *DatabaseProgress {
	for i := range p.Databases {
		if p.Databases[i].Namespace == namespace && p.Databases[i].Name == name {
			return &p.Databases[i]
		}
	}
	return nil
}

// Record appends e to the history, keeping its last events.
func (p *Progress) Record(e Event) {
	p.History = append(p.History, e)
	if n := len(p.History); n > historyLimit {
		p.History = p.History[n-historyLimit:]
	}
}

// MaxTextLen bounds the error and failure texts of the progress record, so
// that a long error, such as a Helm one listing every object, can't push
// it past the size of a ConfigMap.
const MaxTextLen = 2048

// bound cuts the texts of p to MaxTextLen.
func (p *Progress) bound() {
	for _, ph := range p.Phases {
		if ph == nil {
			continue
		}
		for i := range ph.Steps {
			ph.Steps[i].Error = Truncate(ph.Steps[i].Error, MaxTextLen)
		}
		if f := ph.Failure; f != nil {
			f.What = Truncate(f.What, MaxTextLen)
			f.Databases = Truncate(f.Databases, MaxTextLen)
			f.Next = Truncate(f.Next, MaxTextLen)
		}
	}
	for i := range p.Databases {
		p.Databases[i].Error = Truncate(p.Databases[i].Error, MaxTextLen)
	}
	for i := range p.History {
		p.History[i].Result = Truncate(p.History[i].Result, MaxTextLen)
	}
}

// Truncate cuts s to at most n bytes, at a rune boundary, marking the cut.
func Truncate(s string, n int) string {
	const mark = " [...]"
	if len(s) <= n {
		return s
	}
	cut := n - len(mark)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

// Store reads and writes the progress record.
type Store struct {
	c         client.Client
	namespace string
}

// NewStore returns the store of the progress record in namespace, the
// system namespace.
func NewStore(c client.Client, namespace string) *Store {
	return &Store{c: c, namespace: namespace}
}

// Namespace returns the system namespace.
func (s *Store) Namespace() string { return s.namespace }

// Load returns the progress record. It returns an error that wraps
// ErrNoProgress when there is none.
func (s *Store) Load(ctx context.Context) (*Progress, error) {
	p, _, err := s.load(ctx)
	return p, err
}

// Update applies mutate to the progress record and writes it, creating the
// record when there is none: mutate then gets a record with only
// SchemaVersion set. On a conflict with another write it reads the record
// again and applies mutate again, so mutate must only depend on its
// argument. It returns the record written.
func (s *Store) Update(ctx context.Context, mutate func(*Progress) error) (*Progress, error) {
	var written *Progress
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		p, cm, err := s.load(ctx)
		if errors.Is(err, ErrNoProgress) {
			p, cm, err = &Progress{SchemaVersion: ProgressSchemaVersion}, nil, nil
		}
		if err != nil {
			return err
		}
		if err := mutate(p); err != nil {
			return err
		}
		p.bound()
		b, err := json.Marshal(p)
		if err != nil {
			return fmt.Errorf("encode the progress record: %w", err)
		}
		if err := s.write(ctx, cm, b); err != nil {
			return err
		}
		written = p
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("write the progress record: %w", err)
	}
	return written, nil
}

func (s *Store) load(ctx context.Context) (*Progress, *corev1.ConfigMap, error) {
	cm := &corev1.ConfigMap{}
	if err := s.c.Get(ctx, types.NamespacedName{Namespace: s.namespace, Name: ProgressName}, cm); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, fmt.Errorf("%w: ConfigMap %s/%s not found", ErrNoProgress, s.namespace, ProgressName)
		}
		return nil, nil, fmt.Errorf("read the progress record: %w", err)
	}
	data, ok := cm.Data[ProgressKey]
	if !ok {
		return nil, nil, fmt.Errorf("the progress record %s/%s has no %s", s.namespace, ProgressName, ProgressKey)
	}
	p := &Progress{}
	if err := json.Unmarshal([]byte(data), p); err != nil {
		return nil, nil, fmt.Errorf("decode the progress record %s/%s: %w", s.namespace, ProgressName, err)
	}
	if p.SchemaVersion != ProgressSchemaVersion {
		return nil, nil, fmt.Errorf("%w: the progress record is of schema version %d, this build reads %d",
			report.ErrPrecondition, p.SchemaVersion, ProgressSchemaVersion,
		)
	}
	return p, cm, nil
}

// write writes the record b to cm, creating cm when nil.
func (s *Store) write(ctx context.Context, cm *corev1.ConfigMap, b []byte) error {
	if cm != nil {
		cm.Data[ProgressKey] = string(b)
		return s.c.Update(ctx, cm) //nolint:wrapcheck // RetryOnConflict tells conflicts by their type.
	}
	cm = &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: s.namespace,
			Name:      ProgressName,
			Labels:    map[string]string{ManagedByLabel: ManagedBy},
		},
		Data: map[string]string{ProgressKey: string(b)},
	}
	if err := s.c.Create(ctx, cm); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Another run created it first: read it and retry.
			return apierrors.NewConflict(corev1.Resource("configmaps"), ProgressName, err)
		}
		return fmt.Errorf("create the progress record: %w", err)
	}
	return nil
}

// Host names this run in the progress record and the Lease:
// <hostname>/<pid>.
func Host() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		h = "unknown"
	}
	return fmt.Sprintf("%s/%d", h, os.Getpid())
}

// Now returns the time as the record keeps it, to the second.
func Now(t time.Time) *metav1.Time {
	mt := metav1.NewTime(t.UTC().Truncate(time.Second))
	return &mt
}
