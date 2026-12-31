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

package adopt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/planfile"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// CopiedFromAnnotation names the Secret a copy was made from.
const CopiedFromAnnotation = "openeverest-v1-to-v2.openeverest.io/copied-from"

// errDifferentData is the error of a copy whose target exists with other
// data.
var errDifferentData = errors.New("exists with other data")

// AdmissionStep returns the step that submits the Secret copies and the
// Instance of each of dbs to admission as a dry run, so that a provider
// refuses a conversion before anything changes. It skips the databases
// whose Instance exists. A refusal is an error that wraps
// report.ErrPrecondition, with every refusal. A webhook that doesn't
// answer yet, as a provider's right after switch, is waited for.
func AdmissionStep(dbs []*Database, migrationID string) steps.Step {
	return patient(steps.Step{
		ID:        StepAdmission,
		Title:     "Submit every Instance to admission, as a dry run",
		AlwaysRun: true,
		Impact:    "Nothing changed: the databases run as before.",
		Run: func(ctx context.Context, sc *steps.Context) error {
			var refused []string
			for _, d := range dbs {
				if err := admit(ctx, sc, d, migrationID); err != nil {
					refused = append(refused, fmt.Sprintf("%s: %s", d.Key(), strings.ReplaceAll(err.Error(), "\n", "; ")))
				}
			}
			if len(refused) > 0 {
				return fmt.Errorf("%w: adopting would fail, so nothing was adopted:\n  %s",
					report.ErrPrecondition, strings.Join(refused, "\n  "),
				)
			}
			return nil
		},
	})
}

// admit submits the copies and the Instance of d as a dry run, then the
// handover patch of each object of its handover list. An Instance of that
// name the tool didn't create for d is a refusal: adopt never takes over
// someone's Instance. When the tool's Instance exists, adoption resumes,
// and the handover of the objects it doesn't control yet is checked. The
// copies aren't compared with their sources then: they were checked
// before the Instance was created, and the cluster may read them, and
// change them, since.
func admit(ctx context.Context, sc *steps.Context, d *Database, migrationID string) error {
	if err := d.checkHandoverList(); err != nil {
		return err
	}
	in := d.Instance.DeepCopy()
	existing := in.DeepCopy()
	err := sc.Client.Get(ctx, client.ObjectKeyFromObject(in), existing)
	switch {
	case err == nil:
		if err := d.checkOurs(existing); err != nil {
			return err
		}
		sc.Out.Actionf("%s: its Instance exists; adoption resumes", d.Key())
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("read the Instance: %w", err)
	}
	var errs []error
	if err == nil {
		errs = append(errs, admitHandover(ctx, sc, d, existing)...)
	} else {
		if err := d.copyEach(ctx, sc.Client, migrationID, true, nil); err != nil {
			errs = append(errs, err)
		}
		markCreated(in, migrationID)
		if err := sc.Client.Create(ctx, in, client.DryRunAll); err != nil {
			errs = append(errs, fmt.Errorf("the Instance is refused: %w", err))
		} else {
			errs = append(errs, admitHandover(ctx, sc, d, in)...)
		}
	}
	if len(errs) == 0 {
		sc.Out.Actionf("%s: admitted", d.Key())
	}
	return errors.Join(errs...)
}

// admitHandover submits the handover patch of each object of d's handover
// list as a dry run, so that the API server checks the custom resource as
// adopt leaves it for the provider: without the paths the plan strips and
// with PMM off when the database isn't monitored under v2. in is the
// Instance, as it exists or as the dry run created it. The objects in
// controls already are skipped.
func admitHandover(ctx context.Context, sc *steps.Context, d *Database, in *unstructured.Unstructured) []error {
	if in.GetUID() == "" {
		// A dry run that assigns no UID, as the fake client's.
		in.SetUID(dryRunUID)
	}
	crGVK, err := d.crGVK()
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, ref := range d.Plan.Handover {
		isCR := ref.GroupVersionKind().GroupKind() == crGVK.GroupKind() && ref.Name == d.Plan.Name
		if err := admitHandoverOf(ctx, sc, d, in, ref, isCR); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// admitHandoverOf submits the handover patch of ref as a dry run, again
// on a fresh read when the object changed in between, as the operator's
// status writes make it do.
func admitHandoverOf(ctx context.Context, sc *steps.Context, d *Database, in *unstructured.Unstructured, ref kube.ObjRef, isCR bool) error {
	for attempt := 1; ; attempt++ {
		obj, err := kube.Get(ctx, sc.Client, ref.GroupVersionKind(), ref.Namespace, ref.Name)
		if err != nil {
			return fmt.Errorf("read %s: %w", ref, err)
		}
		if owner := metav1.GetControllerOf(obj); owner != nil {
			if owner.UID == in.GetUID() {
				return nil
			}
			return fmt.Errorf("%s %s is controlled by %s %s (uid %s): it can't be handed over to the Instance",
				ref.Kind, ref.Key(), owner.Kind, owner.Name, owner.UID,
			)
		}
		patch, _, err := handoverPatch(obj, in, d, isCR)
		if err != nil {
			return fmt.Errorf("encode the patch of %s: %w", ref, err)
		}
		err = sc.Client.Patch(ctx, obj, patch, client.DryRunAll)
		if err == nil {
			return nil
		}
		if changed(err) && attempt < handoverAttempts {
			if err := retryPause(ctx, attempt); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("the handover of %s %s is refused: %w", ref.Kind, ref.Key(), err)
	}
}

// dryRunUID stands for the Instance's UID in a dry-run handover patch.
const dryRunUID = "00000000-0000-0000-0000-000000000000"

// copySecrets creates the copies of d's Secrets the provider reads. It
// runs on every adopt until the Instance exists, so that a copy deleted
// since an earlier run is made again before the provider reads it. Once
// the tool's Instance exists, it does nothing: the copies were checked
// before, and the cluster may read them, and change them, since.
func (a *adoption) copySecrets(ctx context.Context, sc *steps.Context) error {
	if len(a.db.Copies) == 0 {
		return nil
	}
	exists, err := a.db.instanceExists(ctx, sc.Client)
	if err != nil {
		return err
	}
	if exists {
		sc.Out.Actionf("its Instance exists: the copies were checked before it was created, and its cluster may have changed them since")
		return nil
	}
	return a.db.copyEach(ctx, sc.Client, a.opts.MigrationID, false, sc.Out)
}

// copyEach copies each Secret of d with copySecret, and reports what it
// did to out, when it isn't nil. A dry run reports every copy that can't
// be made; otherwise copyEach stops at the first.
func (d *Database) copyEach(ctx context.Context, c client.Client, migrationID string, dryRun bool, out *steps.Printer) error {
	if len(d.Copies) == 0 {
		return nil
	}
	cr, err := d.cr(ctx, c)
	if err != nil {
		return err
	}
	reads := d.clusterSecrets(cr)
	var errs []error
	for _, cp := range d.Copies {
		created, err := copySecret(ctx, c, cp, migrationID, reads, dryRun)
		switch {
		case err != nil && dryRun:
			errs = append(errs, err)
			continue
		case err != nil:
			return err
		case out == nil:
		case created:
			out.Actionf("copy Secret %s/%s to %s (%s)", cp.Namespace, cp.Source, cp.Target, cp.Holds)
		default:
			out.Actionf("Secret %s/%s holds the data of %s already", cp.Namespace, cp.Target, cp.Source)
		}
	}
	return errors.Join(errs...)
}

// instanceExists reports whether the Instance the tool created for d
// exists. An Instance of that name the tool didn't create is not d's:
// admission and create-instance refuse it.
func (d *Database) instanceExists(ctx context.Context, c client.Reader) (bool, error) {
	in, err := kube.Get(ctx, c, InstanceGVK(), d.Plan.Namespace, d.Plan.Name)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read the Instance %s: %w", d.Key(), err)
	}
	return d.checkOurs(in) == nil, nil
}

// verifyCopies checks each copy holds the data of its source, until the
// Instance exists.
func (a *adoption) verifyCopies(ctx context.Context, sc *steps.Context) error {
	if len(a.db.Copies) == 0 {
		return nil
	}
	if exists, err := a.db.instanceExists(ctx, sc.Client); err != nil || exists {
		return err
	}
	for _, cp := range a.db.Copies {
		src, err := getSecret(ctx, sc.Client, cp.Namespace, cp.Source)
		if err != nil {
			return err
		}
		dst, err := getSecret(ctx, sc.Client, cp.Namespace, cp.Target)
		if err != nil {
			return err
		}
		if hashData(src.Data) != hashData(dst.Data) {
			return fmt.Errorf("the Secret %s/%s %w than %s", cp.Namespace, cp.Target, errDifferentData, cp.Source)
		}
	}
	return nil
}

// copySecret copies cp.Source to cp.Target, unless cp.Target holds the
// same data already, and reports whether it created it. It never replaces
// a Secret with other data: that is an error. reads are the Secrets the
// cluster reads, which the error never has the user delete. With dryRun,
// it creates nothing. It runs only before the Instance exists.
func copySecret(ctx context.Context, c client.Client, cp planfile.SecretCopy, migrationID string, reads []string, dryRun bool) (bool, error) {
	src, err := getSecret(ctx, c, cp.Namespace, cp.Source)
	if err != nil {
		return false, err
	}
	dst := &corev1.Secret{}
	err = c.Get(ctx, types.NamespacedName{Namespace: cp.Namespace, Name: cp.Target}, dst)
	switch {
	case err == nil:
		if hashData(dst.Data) != hashData(src.Data) {
			return false, differentData(cp, dst, migrationID, reads)
		}
		return false, nil
	case !apierrors.IsNotFound(err):
		return false, fmt.Errorf("read Secret %s/%s: %w", cp.Namespace, cp.Target, err)
	}
	dst = &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   cp.Namespace,
			Name:        cp.Target,
			Labels:      map[string]string{state.ManagedByLabel: state.ManagedBy},
			Annotations: map[string]string{state.CreatedByAnnotation: migrationID, CopiedFromAnnotation: cp.Source},
		},
		Type: src.Type,
		Data: src.Data,
	}
	var opts []client.CreateOption
	if dryRun {
		opts = append(opts, client.DryRunAll)
	}
	if err := c.Create(ctx, dst, opts...); err != nil {
		if apierrors.IsAlreadyExists(err) && !dryRun {
			// Created since the Get: compare again.
			return copySecret(ctx, c, cp, migrationID, reads, dryRun)
		}
		return false, fmt.Errorf("copy Secret %s/%s to %s: %w", cp.Namespace, cp.Source, cp.Target, err)
	}
	return true, nil
}

// differentData returns the error of the copy cp whose target, dst,
// exists with other data, before the Instance exists: the provider
// doesn't read dst yet, so the error may say to delete it, but never when
// the cluster reads it, as reads tells.
func differentData(cp planfile.SecretCopy, dst *corev1.Secret, migrationID string, reads []string) error {
	var advice string
	switch {
	case slices.Contains(reads, cp.Target):
		advice = fmt.Sprintf("The cluster reads it, as its custom resource names it, while the plan has it read %s: "+
			"don't delete or change either Secret, and report it", cp.Source)
	case dst.Annotations[state.CreatedByAnnotation] == migrationID && dst.Annotations[CopiedFromAnnotation] == cp.Source:
		advice = fmt.Sprintf("adopt copied %s to it in an earlier run, and one of the two changed since. "+
			"Neither the cluster nor the provider reads the copy until the Instance exists: "+
			"delete it, then run adopt again, which copies %s again", cp.Source, cp.Source)
	default:
		advice = "adopt didn't create it, and the cluster doesn't read it: " +
			"if nothing else does either, as when it is a leftover, delete it, then run adopt again"
	}
	return fmt.Errorf("the Secret %s/%s %w than %s, which holds %s, and the provider would read it instead. %s",
		cp.Namespace, cp.Target, errDifferentData, cp.Source, cp.Holds, advice,
	)
}

func getSecret(ctx context.Context, c client.Reader, namespace, name string) (*corev1.Secret, error) {
	s := &corev1.Secret{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, s); err != nil {
		return nil, fmt.Errorf("read Secret %s/%s: %w", namespace, name, err)
	}
	return s, nil
}

// hashData returns the SHA-256 of data, keys and values.
func hashData(data map[string][]byte) string {
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(data)) {
		fmt.Fprintf(h, "%s\x00%d\x00", k, len(data[k]))
		h.Write(data[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// hashKeys returns the SHA-256 of each value of data.
func hashKeys(data map[string][]byte) map[string]string {
	out := make(map[string]string, len(data))
	for k, v := range data {
		sum := sha256.Sum256(v)
		out[k] = hex.EncodeToString(sum[:])
	}
	return out
}
