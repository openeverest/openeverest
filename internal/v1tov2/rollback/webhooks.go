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

package rollback

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/state"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
	"github.com/openeverest/openeverest/v2/pkg/common"
)

// leftWebhook is a webhook configuration a v2 operator left behind.
type leftWebhook struct {
	obj  client.Object
	kind string
	// why says how it is known to be left behind.
	why string
	// owner is the namespace and name of the Deployment that created it,
	// if any.
	owner types.NamespacedName
}

// webhookConfig is what of a webhook configuration the checks read.
type webhookConfig struct {
	obj      client.Object
	kind     string
	services []*admissionregistrationv1.ServiceReference
}

func listWebhookConfigs(ctx context.Context, c client.Reader) ([]webhookConfig, error) {
	var out []webhookConfig
	validating := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
	if err := c.List(ctx, validating); err != nil {
		return nil, fmt.Errorf("list ValidatingWebhookConfigurations: %w", err)
	}
	for i := range validating.Items {
		w := &validating.Items[i]
		wc := webhookConfig{obj: w, kind: "ValidatingWebhookConfiguration"}
		for _, h := range w.Webhooks {
			wc.services = append(wc.services, h.ClientConfig.Service)
		}
		out = append(out, wc)
	}
	mutating := &admissionregistrationv1.MutatingWebhookConfigurationList{}
	if err := c.List(ctx, mutating); err != nil {
		return nil, fmt.Errorf("list MutatingWebhookConfigurations: %w", err)
	}
	for i := range mutating.Items {
		w := &mutating.Items[i]
		wc := webhookConfig{obj: w, kind: "MutatingWebhookConfiguration"}
		for _, h := range w.Webhooks {
			wc.services = append(wc.services, h.ClientConfig.Service)
		}
		out = append(out, wc)
	}
	return out, nil
}

// v2Namespaces returns the namespaces switch installed v2's releases in.
func v2Namespaces(l *state.Ledger) []string {
	var out []string
	for _, rr := range l.V2Releases {
		if !slices.Contains(out, rr.Namespace) {
			out = append(out, rr.Namespace)
		}
	}
	return out
}

// orphanedWebhooks returns the webhook configurations a v2 operator
// created at run time and left behind: every webhook calls a Service in a
// namespace switch installed v2's releases in, and the configuration is
// owned by a Deployment of that namespace that no longer exists, by UID.
// The PXC operator creates percona-xtradbcluster-webhook this way. Helm
// doesn't uninstall it, and the garbage collector doesn't delete a
// cluster-scoped object owned by a namespaced one: left behind, it
// rejects every write to the clusters it validates, v1's included.
func orphanedWebhooks(ctx context.Context, c client.Reader, l *state.Ledger) ([]leftWebhook, error) {
	namespaces := v2Namespaces(l)
	if len(namespaces) == 0 {
		return nil, nil
	}
	configs, err := listWebhookConfigs(ctx, c)
	if err != nil {
		return nil, err
	}
	var out []leftWebhook
	for _, wc := range configs {
		ns, ok := serviceNamespace(wc.services)
		if !ok || !slices.Contains(namespaces, ns) {
			continue
		}
		for _, ref := range wc.obj.GetOwnerReferences() {
			if ref.Kind != "Deployment" || !strings.HasPrefix(ref.APIVersion, "apps/") {
				continue
			}
			d := &appsv1.Deployment{}
			err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: ref.Name}, d)
			if ignoreGone(err) != nil {
				return nil, fmt.Errorf("read the Deployment %s/%s that owns %s %s: %w", ns, ref.Name, wc.kind, wc.obj.GetName(), err)
			}
			if err != nil || d.UID != ref.UID {
				out = append(out, leftWebhook{
					obj: wc.obj, kind: wc.kind, why: fmt.Sprintf("its owner, the Deployment %s/%s of v2, is gone", ns, ref.Name),
					owner: types.NamespacedName{Namespace: ns, Name: ref.Name},
				})
				break
			}
		}
	}
	return out, nil
}

// serviceNamespace returns the one namespace of services, and false when
// they are in several, or one is a URL.
func serviceNamespace(services []*admissionregistrationv1.ServiceReference) (string, bool) {
	ns := ""
	for _, s := range services {
		if s == nil || (ns != "" && s.Namespace != ns) {
			return "", false
		}
		ns = s.Namespace
	}
	return ns, ns != ""
}

// brokenWebhooks returns the webhook configurations created since switch
// started that call only Services that don't exist, whoever made them.
func brokenWebhooks(ctx context.Context, c client.Reader, since time.Time) ([]leftWebhook, error) {
	if since.IsZero() {
		return nil, nil
	}
	configs, err := listWebhookConfigs(ctx, c)
	if err != nil {
		return nil, err
	}
	var out []leftWebhook
	for _, wc := range configs {
		if wc.obj.GetCreationTimestamp().Time.Before(since.Truncate(time.Second)) || len(wc.services) == 0 {
			continue
		}
		missing, err := missingServices(ctx, c, wc)
		if err != nil {
			return nil, err
		}
		if len(missing) == len(wc.services) {
			out = append(out, leftWebhook{obj: wc.obj, kind: wc.kind, why: "it calls " + strings.Join(missing, ", ") + ", which doesn't exist"})
		}
	}
	return out, nil
}

// missingServices returns the Services wc calls that don't exist.
func missingServices(ctx context.Context, c client.Reader, wc webhookConfig) ([]string, error) {
	var missing []string
	for _, s := range wc.services {
		if s == nil {
			return nil, nil // a URL: not ours to judge.
		}
		err := c.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Name}, &corev1.Service{})
		if ignoreGone(err) != nil {
			return nil, fmt.Errorf("read the Service %s/%s %s %s calls: %w", s.Namespace, s.Name, wc.kind, wc.obj.GetName(), err)
		}
		if err != nil {
			missing = append(missing, s.Namespace+"/"+s.Name)
		}
	}
	return missing, nil
}

// deleteV2Leftovers deletes, by UID, the webhook configurations v2's
// operators left behind. It runs on every run of rollback, before the
// steps that write to the databases' custom resources.
func (r *rollback) deleteV2Leftovers(ctx context.Context, sc *steps.Context) error {
	l, err := ledger(ctx, sc)
	if err != nil {
		return err
	}
	if err := r.deleteRunTimeSecrets(ctx, sc, l); err != nil {
		return err
	}
	if err := r.deleteV2CRDs(ctx, sc); err != nil {
		return err
	}
	left, err := orphanedWebhooks(ctx, sc.Client, l)
	if err != nil {
		return err
	}
	for _, w := range left {
		// A pod of the gone Deployment still terminating may create it
		// again: wait for them to go first.
		if err := waitOperatorPodsGone(ctx, sc, w.owner); err != nil {
			return err
		}
		uid := w.obj.GetUID()
		if err := sc.Client.Delete(ctx, w.obj, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
			return fmt.Errorf("delete %s %s: %w", w.kind, w.obj.GetName(), err)
		}
		sc.Out.Actionf("delete %s %s (uid %s): %s", w.kind, w.obj.GetName(), uid, w.why)
	}
	return nil
}

// runTimeSecrets are the Secrets v2 creates at run time in its
// namespaces, which no release uninstalls: the PXC operator's certificate
// for its webhook, and the server's registry of auth tokens, which v1
// doesn't have.
var runTimeSecrets = []string{"pxc-webhook-ssl", common.EverestAuthTokensSecretName} //nolint:gochecknoglobals // a constant list.

// deleteRunTimeSecrets deletes the runTimeSecrets created since switch
// started in the namespaces switch installed v2 in.
func (r *rollback) deleteRunTimeSecrets(ctx context.Context, sc *steps.Context, l *state.Ledger) error {
	if r.o.SwitchStarted.IsZero() {
		return nil
	}
	for _, ns := range v2Namespaces(l) {
		for _, name := range runTimeSecrets {
			s := &corev1.Secret{}
			err := sc.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, s)
			if ignoreGone(err) != nil {
				return fmt.Errorf("read the Secret %s/%s: %w", ns, name, err)
			}
			if err != nil || s.CreationTimestamp.Time.Before(r.o.SwitchStarted.Truncate(time.Second)) {
				continue
			}
			uid := s.UID
			if err := sc.Client.Delete(ctx, s, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
				return fmt.Errorf("delete the Secret %s/%s: %w", ns, name, err)
			}
			sc.Out.Actionf("delete the Secret %s/%s: v2 created it", ns, name)
		}
	}
	return nil
}

// v2GroupSuffix ends the API groups of v2's CRDs; v1's are
// everest.percona.com and the Percona operators'.
const v2GroupSuffix = ".openeverest.io"

// deleteV2CRDs deletes v2's CRDs, created since switch started, once
// they hold no object. Left behind, they would break v1's next upgrade:
// v1's chart refuses to upgrade while a CRD labelled as Everest's has no
// version label, as v2's have none. One that still holds objects is an
// error naming them.
func (r *rollback) deleteV2CRDs(ctx context.Context, sc *steps.Context) error {
	if r.o.SwitchStarted.IsZero() {
		return nil
	}
	crds, err := kube.List(ctx, sc.Client, crdGVK, "")
	if err != nil {
		return err
	}
	var held []string
	for i := range crds {
		crd := &crds[i]
		group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
		if !strings.HasSuffix(group, v2GroupSuffix) || crd.GetCreationTimestamp().Time.Before(r.o.SwitchStarted.Truncate(time.Second)) ||
			crd.GetDeletionTimestamp() != nil {
			continue
		}
		n, err := crdObjects(ctx, sc.Client, crd)
		if err != nil {
			return err
		}
		if n > 0 {
			held = append(held, fmt.Sprintf("%s (%d)", crd.GetName(), n))
			continue
		}
		uid := crd.GetUID()
		if err := sc.Client.Delete(ctx, crd, client.Preconditions{UID: &uid}); ignoreGone(err) != nil {
			return fmt.Errorf("delete the CRD %s: %w", crd.GetName(), err)
		}
		sc.Out.Actionf("delete the CRD %s: v2's, and empty", crd.GetName())
	}
	if len(held) > 0 {
		return fmt.Errorf("v2's CRDs still hold objects: %s. v1's next upgrade fails while they exist: "+
			"delete those objects, then run rollback again", strings.Join(held, ", "),
		)
	}
	return nil
}

// crdGVK is the kind of a CustomResourceDefinition.
var crdGVK = schema.GroupVersionKind{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition"} //nolint:gochecknoglobals // a constant.

// crdObjects returns how many objects of the stored version of crd exist.
func crdObjects(ctx context.Context, c client.Reader, crd *unstructured.Unstructured) (int, error) {
	group, _, _ := unstructured.NestedString(crd.Object, "spec", "group")
	kind, _, _ := unstructured.NestedString(crd.Object, "spec", "names", "kind")
	versions, _, _ := unstructured.NestedSlice(crd.Object, "spec", "versions")
	for _, v := range versions {
		m, _ := v.(map[string]any)
		if stored, _ := m["storage"].(bool); !stored {
			continue
		}
		name, _ := m["name"].(string)
		items, err := kube.List(ctx, c, schema.GroupVersionKind{Group: group, Version: name, Kind: kind}, "")
		return len(items), err
	}
	return 0, nil
}

// leftWebhooksError returns the error of verify for webhook
// configurations left behind, nil for none.
func leftWebhooksError(left []leftWebhook) error {
	if len(left) == 0 {
		return nil
	}
	names := make([]string, 0, len(left))
	for _, w := range left {
		names = append(names, fmt.Sprintf("%s %s (%s)", w.kind, w.obj.GetName(), w.why))
	}
	return fmt.Errorf("webhook configurations reject the writes they validate: %s; delete them (kubectl delete %s), then run rollback again",
		strings.Join(names, "; "), strings.ToLower(left[0].kind)+" "+left[0].obj.GetName(),
	)
}

// waitOperatorPodsGone waits for the pods of the gone Deployment owner,
// named after it, to be deleted.
func waitOperatorPodsGone(ctx context.Context, sc *steps.Context, owner types.NamespacedName) error {
	return steps.WaitFor(ctx, sc, fmt.Sprintf("the pods of the Deployment %s to be deleted", owner), operatorPodsTimeout, poll,
		func(ctx context.Context) (bool, string, error) {
			pods := &corev1.PodList{}
			if err := sc.Client.List(ctx, pods, client.InNamespace(owner.Namespace)); err != nil {
				return false, "", err
			}
			var left []string
			for i := range pods.Items {
				if strings.HasPrefix(pods.Items[i].Name, owner.Name+"-") {
					left = append(left, pods.Items[i].Name)
				}
			}
			return len(left) == 0, strings.Join(left, ", "), nil
		},
	)
}
