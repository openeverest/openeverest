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

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var errNotServiceAccount = errors.New("authenticated identity is not a ServiceAccount")

func authenticatedServiceAccount(ctx context.Context, c client.Client, namespace string) (string, error) {
	review := &authenticationv1.SelfSubjectReview{}
	if err := c.Create(ctx, review); err != nil {
		return "", fmt.Errorf("identify the controller ServiceAccount: %w", err)
	}
	return serviceAccountFromUsername(review.Status.UserInfo.Username, namespace)
}

func serviceAccountFromUsername(username, namespace string) (string, error) {
	prefix := "system:serviceaccount:" + namespace + ":"
	name, found := strings.CutPrefix(username, prefix)
	if !found || name == "" {
		return "", fmt.Errorf("%w: %q is outside namespace %q", errNotServiceAccount, username, namespace)
	}
	return name, nil
}
