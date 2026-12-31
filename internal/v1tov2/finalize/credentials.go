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

package finalize

import (
	"cmp"
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// psmdbDefaultUsersSecret is the users Secret the MongoDB operator reads
// when its custom resource names none.
const psmdbDefaultUsersSecret = "percona-server-mongodb-users" //nolint:gosec // a Secret's name.

// pgUser is the PostgreSQL user whose Secret v1 names.
const pgUser = "postgres"

// removeV1Credentials deletes v1's credentials Secret of each adopted
// database, everest-secrets-<db>, once its cluster reads v2's: adopt
// copies it to that name for MySQL and MongoDB, and the PostgreSQL
// operator carries the password over itself. It runs after verify, so
// only once every database is checked. A Secret the cluster still reads,
// as under a provider that names v1's, is kept, with a note. Each
// deletion is recorded in the ledger first.
func (f *finalizer) removeV1Credentials(ctx context.Context, sc *steps.Context) error {
	removals, kept, err := f.v1Credentials(ctx, sc)
	if err != nil {
		return err
	}
	for _, k := range kept {
		sc.Out.Actionf("kept %s", k)
		f.res.Notes = append(f.res.Notes, "kept "+k)
	}
	if err := writeAhead(ctx, sc, func(l *state.Ledger) {
		for _, r := range removals {
			l.AddV1Removal(r.record)
		}
	}); err != nil {
		return err
	}
	for _, r := range removals {
		if err := f.remove(ctx, sc, r); err != nil {
			return err
		}
	}
	return nil
}

// verifyV1Credentials checks no credentials Secret removeV1Credentials
// deletes remains.
func (f *finalizer) verifyV1Credentials(ctx context.Context, sc *steps.Context) error {
	removals, _, err := f.v1Credentials(ctx, sc)
	if err != nil {
		return err
	}
	if len(removals) > 0 {
		return fmt.Errorf("%s remains", describe(removals[0].obj))
	}
	return nil
}

// v1Credentials returns the removals of v1's credentials Secrets of the
// adopted databases, and why those it keeps are kept.
func (f *finalizer) v1Credentials(ctx context.Context, sc *steps.Context) ([]v1Removal, []string, error) {
	adopted, err := f.adopted(ctx, sc)
	if err != nil {
		return nil, nil, err
	}
	var (
		out  []v1Removal
		kept []string
	)
	for _, d := range adopted {
		v1 := names.V1CredentialsSecret(d.Name)
		u, err := kube.Get(ctx, sc.Client, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, d.Namespace, v1)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read Secret %s/%s: %w", d.Namespace, v1, err)
		}
		reads, err := readsCredentials(ctx, sc, d)
		if err != nil {
			return nil, nil, err
		}
		if reads == v1 {
			kept = append(kept, fmt.Sprintf("Secret %s/%s: the cluster of %s still reads it, as its provider names it", d.Namespace, v1, d.Key()))
			continue
		}
		err = sc.Client.Get(ctx, types.NamespacedName{Namespace: d.Namespace, Name: reads}, &corev1.Secret{})
		if apierrors.IsNotFound(err) {
			kept = append(kept, fmt.Sprintf("Secret %s/%s: the cluster of %s reads %s, which doesn't exist yet", d.Namespace, v1, d.Key(), reads))
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read Secret %s/%s: %w", d.Namespace, reads, err)
		}
		out = append(out, v1Removal{obj: u, record: state.V1Removal{Object: kube.RefOf(u), Deleted: true}})
	}
	return out, kept, nil
}

// readsCredentials returns the name of the Secret the Percona cluster of
// d reads its users' credentials from: the system users' for MySQL and
// MongoDB, the postgres user's for PostgreSQL.
func readsCredentials(ctx context.Context, sc *steps.Context, d Database) (string, error) {
	gvk, ok := inventory.Engine(d.Engine).PerconaGVK()
	if !ok {
		return "", fmt.Errorf("%s: unknown engine %q", d.Key(), d.Engine)
	}
	cr, err := kube.Get(ctx, sc.Client, gvk, d.Namespace, d.Name)
	if err != nil {
		return "", fmt.Errorf("read the %s %s: %w", gvk.Kind, d.Key(), err)
	}
	str := func(obj map[string]any, path ...string) string {
		s, _, _ := unstructured.NestedString(obj, path...)
		return s
	}
	switch inventory.Engine(d.Engine) {
	case inventory.EnginePXC:
		return cmp.Or(str(cr.Object, "spec", "secretsName"), d.Name+"-secrets"), nil
	case inventory.EnginePSMDB:
		return cmp.Or(str(cr.Object, "spec", "secrets", "users"), psmdbDefaultUsersSecret), nil
	case inventory.EnginePostgreSQL:
		users, _, _ := unstructured.NestedSlice(cr.Object, "spec", "users")
		for _, item := range users {
			if u, ok := item.(map[string]any); ok && str(u, "name") == pgUser {
				return cmp.Or(str(u, "secretName"), d.Name+"-pguser-"+pgUser), nil
			}
		}
		return d.Name + "-pguser-" + pgUser, nil
	}
	return "", fmt.Errorf("%s: unknown engine %q", d.Key(), d.Engine)
}
