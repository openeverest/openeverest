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

// Package stamp publishes where core runs. At startup, before its
// controllers run, core's controller writes its namespace on every core
// CRD, so extensions and clients find core wherever it is installed: the
// chart's ConfigMap contract.InfoConfigMap in that namespace then gives the
// API server's URL. The stamp on InterlockCRD is also an interlock:
// a controller refuses to start while it names another namespace whose
// controller still holds its leader-election Lease.
package stamp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"time"

	"github.com/go-logr/logr"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/openeverest/openeverest/api/v2/contract"
	"github.com/openeverest/openeverest/api/v2/crds"
)

const (
	// LeaderElectionID is the name of the controller's leader-election
	// Lease. The Lease of another core shows whether it still runs.
	LeaderElectionID = "d5bfff76.openeverest.io"

	// InterlockCRD is the core CRD whose stamp decides which core runs.
	InterlockCRD = "instances.core.openeverest.io"

	// maxConflicts bounds how often Run re-reads InterlockCRD after another
	// controller wrote it in between.
	maxConflicts = 5
)

// AnotherCoreError is returned by Run when another core runs in the
// cluster.
type AnotherCoreError struct {
	// Namespace is the namespace the other core runs in.
	Namespace string
	// Holder is the identity holding its leader-election Lease.
	Holder string
	// RenewedAt is when the Holder last renewed the Lease.
	RenewedAt time.Time
}

func (e *AnotherCoreError) Error() string {
	return fmt.Sprintf(
		"OpenEverest already runs in namespace %s: %s holds its leader-election Lease %s, renewed at %s. "+
			"Only one OpenEverest can run in a cluster. Uninstall the one in %s, or delete that namespace, "+
			"and this one starts by itself.",
		e.Namespace, e.Holder, LeaderElectionID, e.RenewedAt.UTC().Format(time.RFC3339), e.Namespace,
	)
}

// Stamper writes the stamp.
type Stamper struct {
	// Client reads and patches the core CRDs, and reads the Lease of
	// another core. Reads must not go through a cache that isn't started.
	Client client.Client
	// Namespace is the namespace this core runs in.
	Namespace string
	// CRDs are the names of the core CRDs, InterlockCRD among them.
	CRDs []string
	// Now returns the current time; time.Now when nil.
	Now func() time.Time
	// Log receives what Run decides.
	Log logr.Logger
}

// Run claims InterlockCRD for this core, then stamps the other core CRDs.
// It returns an *AnotherCoreError when another core runs in the cluster.
// A core CRD other than InterlockCRD that is not installed is skipped: the
// chart installs new CRDs only on a fresh install.
func (s *Stamper) Run(ctx context.Context) error {
	if !slices.Contains(s.CRDs, InterlockCRD) {
		return fmt.Errorf("the core CRDs do not include %s", InterlockCRD)
	}
	var err error
	for range maxConflicts {
		if err = s.claim(ctx); !apierrors.IsConflict(err) {
			break
		}
		s.Log.Info("Another controller stamped the CRD at the same time; reading it again", "crd", InterlockCRD)
	}
	if err != nil {
		return fmt.Errorf("stamp %s: %w", InterlockCRD, err)
	}
	for _, name := range s.CRDs {
		if name == InterlockCRD {
			continue
		}
		crd, err := s.get(ctx, name)
		if apierrors.IsNotFound(err) {
			s.Log.Info("Skipping a core CRD that is not installed", "crd", name)
			continue
		}
		if err != nil {
			return fmt.Errorf("stamp %s: %w", name, err)
		}
		if err := s.stamp(ctx, crd, false); err != nil {
			return fmt.Errorf("stamp %s: %w", name, err)
		}
	}
	s.Log.Info("Stamped the core CRDs", "namespace", s.Namespace)
	return nil
}

// claim writes the stamp on InterlockCRD unless another live core holds it.
// The write is conditional on the resourceVersion read, so of two
// controllers claiming at once, one gets a conflict and reads again.
func (s *Stamper) claim(ctx context.Context) error {
	crd, err := s.get(ctx, InterlockCRD)
	if err != nil {
		return err
	}
	if owner := crd.GetAnnotations()[contract.SystemNamespaceAnnotation]; owner != "" && owner != s.Namespace {
		lease, err := s.liveLease(ctx, owner)
		if err != nil {
			return fmt.Errorf("read the leader-election Lease of the OpenEverest in %s: %w", owner, err)
		}
		if lease != nil {
			return &AnotherCoreError{
				Namespace: owner,
				Holder:    *lease.Spec.HolderIdentity,
				RenewedAt: lease.Spec.RenewTime.Time,
			}
		}
		s.Log.Info("WARNING: the core CRDs name an OpenEverest that no longer runs; taking them over",
			"previousNamespace", owner, "namespace", s.Namespace)
	}
	return s.stamp(ctx, crd, true)
}

// liveLease returns the leader-election Lease in namespace while its holder
// keeps renewing it, and nil once the namespace, the Lease or its holder is
// gone, or the Lease expired.
func (s *Stamper) liveLease(ctx context.Context, namespace string) (*coordinationv1.Lease, error) {
	lease := &coordinationv1.Lease{}
	err := s.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: LeaderElectionID}, lease)
	if apierrors.IsNotFound(err) {
		return nil, nil //nolint:nilnil // no Lease: no live core
	}
	if err != nil {
		return nil, err
	}
	spec := lease.Spec
	// A leader that steps down clears the holder.
	if spec.HolderIdentity == nil || *spec.HolderIdentity == "" || spec.RenewTime == nil || spec.LeaseDurationSeconds == nil {
		return nil, nil //nolint:nilnil // no holder: no live core
	}
	expires := spec.RenewTime.Add(time.Duration(*spec.LeaseDurationSeconds) * time.Second)
	if !s.now().Before(expires) {
		return nil, nil //nolint:nilnil // expired: no live core
	}
	return lease, nil
}

// stamp writes the annotation on crd unless it carries it already, and
// nothing else: the chart's admission policy refuses any other change the
// controller makes to a core CRD. With lock, the write fails with a
// conflict if crd changed since it was read.
func (s *Stamper) stamp(ctx context.Context, crd *metav1.PartialObjectMetadata, lock bool) error {
	annotations := maps.Clone(crd.GetAnnotations())
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[contract.SystemNamespaceAnnotation] = s.Namespace
	if maps.Equal(annotations, crd.GetAnnotations()) {
		return nil
	}
	var opts []client.MergeFromOption
	if lock {
		opts = append(opts, client.MergeFromWithOptimisticLock{})
	}
	patch := client.MergeFromWithOptions(crd.DeepCopy(), opts...)
	crd.SetAnnotations(annotations)
	return s.Client.Patch(ctx, crd, patch)
}

func (s *Stamper) get(ctx context.Context, name string) (*metav1.PartialObjectMetadata, error) {
	crd := &metav1.PartialObjectMetadata{}
	crd.SetGroupVersionKind(schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"})
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, crd); err != nil {
		return nil, err
	}
	return crd, nil
}

func (s *Stamper) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// CoreCRDs returns the names of the CRDs core serves, sorted: those of
// api/crds, which make generate-chart also writes into the chart.
func CoreCRDs() ([]string, error) {
	files, err := fs.Glob(crds.CRDs, "*.yaml")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		data, err := fs.ReadFile(crds.CRDs, file)
		if err != nil {
			return nil, err
		}
		var crd metav1.PartialObjectMetadata
		if err := yaml.Unmarshal(data, &crd); err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		if crd.Name == "" {
			return nil, fmt.Errorf("%s names no CRD", file)
		}
		names = append(names, crd.Name)
	}
	if len(names) == 0 {
		return nil, errors.New("api/crds holds no CRD")
	}
	slices.Sort(names)
	return names, nil
}
