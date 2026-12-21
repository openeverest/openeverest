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
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/report"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// verify compares the database with the snapshot taken before its
// Instance existed: the cluster, its volumes and every credential must be
// the same. It also checks the Instance's connection details hold the
// database's credentials, and that the provider dropped the init image
// switch pinned. It records the pods the adoption replaced. A difference
// is an error that wraps report.ErrVerification: a person must look.
func (a *adoption) verify(ctx context.Context, sc *steps.Context) error {
	before, err := state.LoadSnapshot(ctx, sc.Client, a.opts.SystemNamespace, a.db.Plan.Namespace, a.db.Plan.Name)
	if err != nil {
		return err
	}
	after, err := takeSnapshot(ctx, sc.Client, a.db, time.Now())
	if err != nil {
		return err
	}
	droppable, err := a.droppableKeys(ctx, sc)
	if err != nil {
		return err
	}
	c := compareSnapshots(before, after, droppable)
	if len(after.Pods) == 0 && len(before.Pods) > 0 {
		c.problems = append(c.problems, fmt.Sprintf("no pod of %s runs", a.db.Key()))
	}
	a.res.ReplacedPods, a.res.RestartedPods = c.replaced, c.restarted
	a.res.Notes = append(a.res.Notes, c.notes...)
	problems := c.problems
	connProblems, err := a.checkConnection(ctx, sc, before)
	if err != nil {
		return err
	}
	problems = append(problems, connProblems...)
	pinProblem, err := a.checkPin(ctx, sc)
	if err != nil {
		return err
	}
	if pinProblem != "" {
		problems = append(problems, pinProblem)
	}
	c.print(sc.Out)
	if len(problems) > 0 {
		msg := strings.Join(problems, "; ")
		a.res.State, a.res.Error = state.DBVerificationFailed, msg
		if err := updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, _ *state.Progress) {
			dp.State, dp.Error, dp.ReplacedPods = state.DBVerificationFailed, msg, c.replaced
		}); err != nil {
			return err
		}
		return &steps.Failure{
			What:      msg,
			Databases: fmt.Sprintf("The provider manages %s, which differs from the database v1 ran: check it before anything else runs.", a.db.Key()),
			Err:       fmt.Errorf("%w: %s", report.ErrVerification, msg),
			// A person must look before adopt runs again.
			RerunSafe: false,
			Unsafe:    true,
		}
	}
	a.res.State = state.DBAdopted
	sc.Out.Actionf("the cluster, its %d PVCs and its credentials were kept; %d pods replaced", len(after.PVCs), len(c.replaced))
	return updateDatabase(ctx, sc, a.db, func(dp *state.DatabaseProgress, p *state.Progress) {
		dp.State, dp.Error, dp.ReplacedPods = state.DBAdopted, "", c.replaced
		if !slices.ContainsFunc(p.Databases, func(d state.DatabaseProgress) bool {
			return d.State != state.DBAdopted && d.State != state.DBDropped
		}) {
			p.State = state.StateAdopted
		}
	})
}

// checkPin returns a problem when the init image switch pinned is still
// set: the provider's first apply removes it. It reads the pin as switch
// recorded it in the ledger: the image the pods ran, and the value before.
// A value set before switch, which switch left under its owner's field
// manager, the provider doesn't remove: that is a note, not a problem.
func (a *adoption) checkPin(ctx context.Context, sc *steps.Context) (string, error) {
	pin := a.db.Plan.InitImagePin
	if pin == nil {
		return "", nil
	}
	cr, err := a.db.cr(ctx, sc.Client)
	if err != nil {
		return "", err
	}
	rec, err := recordedPin(ctx, sc, cr.GetUID(), pin.Field)
	if err != nil {
		return "", err
	}
	image := pin.Image
	if rec != nil {
		image = rec.Image
	}
	v, ok := pointerValue(cr.Object, pin.Field)
	if !ok || v != image {
		return "", nil
	}
	if rec != nil && rec.Previous == rec.Image {
		a.res.notef("%s was set to %s before switch, and stays: when you raise crVersion, set it to the new init image or remove it",
			pin.Field, image,
		)
		return "", nil
	}
	return fmt.Sprintf("the init image switch pinned is still set (%s: %s): "+
		"raising crVersion later would run the old init image with the new operator", pin.Field, image,
	), nil
}

// recordedPin returns the pin the ledger records for field of the custom
// resource uid, nil when it records none or there is no ledger.
func recordedPin(ctx context.Context, sc *steps.Context, uid types.UID, field string) (*state.PinRecord, error) {
	l, err := sc.Ledger.Load(ctx)
	if errors.Is(err, state.ErrNoLedger) {
		return nil, nil //nolint:nilnil // nothing recorded.
	}
	if err != nil {
		return nil, err
	}
	for i := range l.Pins {
		if l.Pins[i].Object.UID == uid && l.Pins[i].Field == field {
			return &l.Pins[i], nil
		}
	}
	return nil, nil //nolint:nilnil // nothing recorded.
}

// print prints the pods c records and its notes.
func (c *comparison) print(out *steps.Printer) {
	for _, p := range c.replaced {
		out.Actionf("pod %s was replaced", p)
	}
	for _, p := range c.restarted {
		out.Actionf("pod %s restarted", p)
	}
	for _, n := range c.notes {
		out.Actionf("note: %s", n)
	}
}

// comparison is the difference between two snapshots of a database.
type comparison struct {
	// problems are what adoption must not change and did.
	problems []string
	// notes are changes that are expected, such as keys an operator adds.
	notes     []string
	replaced  []string
	restarted []string
}

// droppableKeys returns the keys a credentials Secret of the database may
// lose, by Secret: the PMM token of the users Secret, which the provider
// removes when the database is unmonitored under v2.
func (a *adoption) droppableKeys(ctx context.Context, sc *steps.Context) (map[string][]string, error) {
	keys := pmmTokenKeys(a.db.Engine())
	if len(keys) == 0 || !a.db.pmmOff() {
		return make(map[string][]string), nil
	}
	cr, err := a.db.cr(ctx, sc.Client)
	if err != nil {
		return nil, err
	}
	return map[string][]string{a.db.usersSecret(cr): keys}, nil
}

// pmmTokenKeys are the keys of the users Secret of engine that hold the
// PMM server's token, which the provider removes from an unmonitored
// database's Secret, so that no stale credential of PMM lingers there.
// PostgreSQL keeps it in a Secret of its own, not among the credentials,
// which the provider deletes.
func pmmTokenKeys(engine inventory.Engine) []string {
	switch engine {
	case inventory.EnginePXC:
		return []string{"pmmservertoken"}
	case inventory.EnginePSMDB:
		return []string{"PMM_SERVER_TOKEN"}
	case inventory.EnginePostgreSQL:
		return nil
	}
	return nil
}

// compareSnapshots compares the snapshot of a database before adoption, b,
// with the one after, a. A credentials Secret may lose only the keys
// droppable lists for it: the PMM token of the users Secret, when the
// database is unmonitored under v2.
func compareSnapshots(b, a *state.Snapshot, droppable map[string][]string) comparison {
	var c comparison
	if b.CR.UID != a.CR.UID {
		c.problems = append(c.problems, fmt.Sprintf("the %s was re-created (uid %s, was %s)", b.CR.Kind, a.CR.UID, b.CR.UID))
	}
	for _, name := range slices.Sorted(maps.Keys(b.PVCs)) {
		switch uid, ok := a.PVCs[name]; {
		case !ok:
			c.problems = append(c.problems, fmt.Sprintf("PVC %s is gone", name))
		case uid != b.PVCs[name]:
			c.problems = append(c.problems, fmt.Sprintf("PVC %s was re-created (uid %s, was %s)", name, uid, b.PVCs[name]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.Credentials)) {
		c.compareSecret(name, b.Credentials[name], a.Credentials, droppable[name])
	}
	c.comparePods(b.Pods, a.Pods)
	return c
}

// compareSecret compares the key hashes of the credentials Secret name,
// before, with those of the Secrets after.
func (c *comparison) compareSecret(name string, before map[string]string, after map[string]map[string]string, droppable []string) {
	keys, ok := after[name]
	if !ok {
		c.problems = append(c.problems, fmt.Sprintf("Secret %s is gone", name))
		return
	}
	tls := ""
	if isTLS(before) {
		tls = tlsNote
	}
	for _, k := range slices.Sorted(maps.Keys(before)) {
		switch h, ok := keys[k]; {
		case !ok && slices.Contains(droppable, k):
			c.notes = append(c.notes, fmt.Sprintf("the provider removed key %s from Secret %s: the database is unmonitored under v2", k, name))
		case !ok:
			c.problems = append(c.problems, fmt.Sprintf("Secret %s lost key %s%s", name, k, tls))
		case h != before[k]:
			c.problems = append(c.problems, fmt.Sprintf("Secret %s has another %s%s", name, k, tls))
		}
	}
	var added []string
	for k := range keys {
		if _, ok := before[k]; !ok {
			added = append(added, k)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		c.notes = append(c.notes, fmt.Sprintf("the operator added keys to Secret %s: %s", name, strings.Join(added, ", ")))
	}
}

// tlsNote explains a change of a TLS Secret.
const tlsNote = " (a TLS certificate: a renewed one, as cert-manager makes, loses no data, " +
	"but the clients that trust the old CA can't connect until they get the new one)"

// isTLS reports whether the Secret whose key hashes are keys holds a TLS
// certificate.
func isTLS(keys map[string]string) bool {
	_, crt := keys[corev1.TLSCertKey]
	_, ca := keys["ca.crt"]
	return crt || ca
}

// comparePods records the pods replaced or restarted since before.
func (c *comparison) comparePods(before, after []state.PodRecord) {
	now := make(map[string]state.PodRecord, len(after))
	for _, p := range after {
		now[p.Name] = p
	}
	for _, p := range before {
		q, ok := now[p.Name]
		if !ok || q.UID != p.UID {
			c.replaced = append(c.replaced, p.Name)
			continue
		}
		for ctr, n := range q.Restarts {
			if n > p.Restarts[ctr] {
				c.restarted = append(c.restarted, p.Name)
				break
			}
		}
	}
}

// checkConnection checks that the connection details the Instance
// publishes hold a credential of the database. An Instance that publishes
// none in time is a problem: a client of the adopted database couldn't
// connect through them.
func (a *adoption) checkConnection(ctx context.Context, sc *steps.Context, before *state.Snapshot) ([]string, error) {
	var name string
	err := steps.WaitFor(ctx, sc, "the connection details of "+a.db.Key(), a.opts.ConnectionTimeout, a.opts.Poll,
		func(ctx context.Context) (bool, string, error) {
			in, err := kube.Get(ctx, sc.Client, InstanceGVK(), a.db.Plan.Namespace, a.db.Plan.Name)
			if err != nil {
				return false, err.Error(), nil //nolint:nilerr // read again at the next poll.
			}
			name, _, _ = unstructured.NestedString(in.Object, "status", "connectionSecretRef", "name")
			return name != "", "none published yet", nil
		},
	)
	if name == "" {
		return []string{fmt.Sprintf("the Instance published no connection details within %s (%v)", a.opts.ConnectionTimeout, err)}, nil
	}
	conn := &corev1.Secret{}
	err = sc.Client.Get(ctx, types.NamespacedName{Namespace: a.db.Plan.Namespace, Name: name}, conn)
	if apierrors.IsNotFound(err) {
		return []string{fmt.Sprintf("the connection details %s the Instance names don't exist", name)}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the connection details %s/%s: %w", a.db.Plan.Namespace, name, err)
	}
	user, password := string(conn.Data["username"]), conn.Data["password"]
	if len(password) == 0 {
		return []string{fmt.Sprintf("the connection details %s hold no password", name)}, nil
	}
	values, err := credentialValues(ctx, sc.Client, a.db.Plan.Namespace, slices.Sorted(maps.Keys(before.Credentials)))
	if err != nil {
		return nil, err
	}
	if !slices.Contains(values, string(password)) {
		return []string{fmt.Sprintf("the password of user %q in the connection details %s is none of the database's credentials", user, name)}, nil
	}
	sc.Out.Actionf("the connection details %s hold the password of user %s", name, user)
	return nil, nil
}

// credentialValues returns the values of the Secrets names.
func credentialValues(ctx context.Context, c client.Reader, namespace string, names []string) ([]string, error) {
	var values []string
	for _, n := range names {
		s := &corev1.Secret{}
		err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: n}, s)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read Secret %s/%s: %w", namespace, n, err)
		}
		for _, v := range s.Data {
			values = append(values, string(v))
		}
	}
	return values, nil
}

// pointerValue returns the string at the JSON pointer p of obj.
func pointerValue(obj map[string]any, p string) (string, bool) {
	tokens := pointerTokens(p)
	if len(tokens) == 0 {
		return "", false
	}
	s, ok, _ := unstructured.NestedString(obj, tokens...)
	return s, ok
}
