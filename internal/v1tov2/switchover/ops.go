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

package switchover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/kube"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/steps"
)

// objectOf returns an empty object of ref's kind, name and namespace.
func objectOf(ref kube.ObjRef) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(ref.GroupVersionKind())
	u.SetNamespace(ref.Namespace)
	u.SetName(ref.Name)
	return u
}

// getRecorded reads the object ref records, and returns nil when it is gone
// or another object now has its name: switch leaves those alone.
func getRecorded(ctx context.Context, c client.Reader, ref kube.ObjRef) (*unstructured.Unstructured, error) {
	u := objectOf(ref)
	if err := c.Get(ctx, client.ObjectKeyFromObject(u), u); err != nil {
		if apierrors.IsNotFound(err) || kube.IsNoKind(err) {
			return nil, nil //nolint:nilnil // gone: nothing to act on
		}
		return nil, fmt.Errorf("read %s: %w", ref, err)
	}
	if ref.UID == "" || u.GetUID() != ref.UID {
		return nil, nil //nolint:nilnil // another object has its name: nothing to act on
	}
	return u, nil
}

// deleteRecorded deletes the object ref records, with a UID precondition:
// an object that is gone, or that another object replaced under its name,
// is skipped.
func deleteRecorded(ctx context.Context, sc *steps.Context, ref kube.ObjRef, why string) error {
	if ref.UID == "" {
		sc.Out.Actionf("skip %s: no UID recorded", ref)
		return nil
	}
	uid := ref.UID
	err := sc.Client.Delete(ctx, objectOf(ref),
		client.Preconditions{UID: &uid},
		client.PropagationPolicy(metav1.DeletePropagationBackground),
	)
	switch {
	case err == nil:
		if why != "" {
			sc.Out.Actionf("delete %s: %s", ref, why)
		} else {
			sc.Out.Actionf("delete %s", ref)
		}
		return nil
	case apierrors.IsNotFound(err) || kube.IsNoKind(err):
		sc.Out.Log().Printf("skip %s: gone", ref)
		return nil
	case apierrors.IsConflict(err):
		sc.Out.Actionf("skip %s: another object has its name now", ref)
		return nil
	default:
		return fmt.Errorf("delete %s: %w", ref, err)
	}
}

// JSON patch operations and the paths switch patches.
const (
	opAdd               = "add"
	opRemove            = "remove"
	opReplace           = "replace"
	opTest              = "test"
	pathFinalizers      = "/metadata/finalizers"
	pathOwnerReferences = "/metadata/ownerReferences"
	kindSecret          = "Secret"
	kindConfigMap       = "ConfigMap"
	kindCRD             = "CustomResourceDefinition"
)

// op is a JSON patch operation. Value is always written, null included:
// a remove ignores it, and a test or a replace may need a zero value.
type op struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value"`
}

// testOp is a JSON patch test.
type testOp = op

// errTestFailed is the error of a JSON patch whose test failed: the
// object changed since it was read.
var errTestFailed = errors.New("the object changed since it was read")

// patchRecorded applies ops to the object ref records, as one JSON patch
// that tests its UID first, and then each of tests. It returns
// errTestFailed when a test fails, and false when the object is gone or
// another one has its name.
func patchRecorded(ctx context.Context, c client.Client, ref kube.ObjRef, tests []testOp, ops []op) (bool, error) {
	if ref.UID == "" {
		return false, nil
	}
	patch := make([]any, 0, len(tests)+len(ops)+1)
	patch = append(patch, testOp{Op: opTest, Path: "/metadata/uid", Value: string(ref.UID)})
	for _, t := range tests {
		patch = append(patch, t)
	}
	for _, o := range ops {
		patch = append(patch, o)
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return false, fmt.Errorf("encode the patch of %s: %w", ref, err)
	}
	err = c.Patch(ctx, objectOf(ref), client.RawPatch(types.JSONPatchType, data))
	switch {
	case err == nil:
		return true, nil
	case apierrors.IsNotFound(err) || kube.IsNoKind(err):
		return false, nil
	case isTestFailure(err):
		return false, fmt.Errorf("patch %s: %w", ref, errTestFailed)
	default:
		return false, fmt.Errorf("patch %s: %w", ref, err)
	}
}

// isTestFailure reports whether err is the API server's answer to a JSON
// patch whose test failed.
func isTestFailure(err error) bool {
	if apierrors.IsInvalid(err) || apierrors.IsConflict(err) {
		return true
	}
	var status apierrors.APIStatus
	if errors.As(err, &status) && status.Status().Code == http.StatusUnprocessableEntity {
		return true
	}
	return false
}

// pointerEscape escapes a key for a JSON pointer.
func pointerEscape(key string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
}

// wait waits for cond with the switch's poll interval.
func (s *switcher) wait(ctx context.Context, sc *steps.Context, what string, timeout time.Duration,
	cond func(context.Context) (bool, string, error),
) error {
	return steps.WaitFor(ctx, sc, what, timeout, s.o.poll(), cond)
}
