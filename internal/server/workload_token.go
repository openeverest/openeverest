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

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	pluginv1 "github.com/openeverest/openeverest/api/v2/extensions/v1"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
)

// An in-cluster plugin daemon proves its identity with the pod-bound
// ServiceAccount token its chart projects for the installation's workload
// token audience, and exchanges it here for the plugin's own access JWT
// (spec 005 §4.12). Kubernetes verifies the token; the Plugin that names
// its ServiceAccount decides which plugin it is. Nothing the caller says
// selects the plugin, and every error denies the exchange.

const (
	// serviceAccountUserPrefix starts the username Kubernetes authenticates
	// a ServiceAccount token as: system:serviceaccount:<namespace>:<name>.
	serviceAccountUserPrefix = "system:serviceaccount:"
	// podNameExtra and podUIDExtra are the user extras of a token bound to
	// a pod.
	podNameExtra = "authentication.kubernetes.io/pod-name"
	podUIDExtra  = "authentication.kubernetes.io/pod-uid"
)

// errWorkloadTokenRejected is wrapped by every reason a projected token does
// not identify a plugin. Any other error is a failure to verify it.
var errWorkloadTokenRejected = errors.New("workload token rejected")

func rejectWorkloadToken(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errWorkloadTokenRejected, fmt.Sprintf(format, args...))
}

// workloadIdentity is a plugin identity a projected token proved.
type workloadIdentity struct {
	plugin  plugintoken.PluginRef
	binding plugintoken.WorkloadBinding
	// expires is the projected token's expiry, which the access JWT must
	// not outlive.
	expires time.Time
}

// verifyWorkloadToken verifies a projected ServiceAccount token for
// audience and returns the plugin identity it proves. A rejection wraps
// errWorkloadTokenRejected.
func verifyWorkloadToken(ctx context.Context, kc kubernetes.KubernetesConnector, audience, token string) (workloadIdentity, error) {
	status, err := kc.ReviewToken(ctx, token, []string{audience})
	if err != nil {
		return workloadIdentity{}, fmt.Errorf("review the token: %w", err)
	}
	switch {
	case status.Error != "":
		return workloadIdentity{}, rejectWorkloadToken("not authenticated: %s", status.Error)
	case !status.Authenticated:
		return workloadIdentity{}, rejectWorkloadToken("not authenticated")
	case !slices.Contains(status.Audiences, audience):
		return workloadIdentity{}, rejectWorkloadToken("not issued for the workload token audience")
	}

	namespace, name, ok := parseServiceAccountUsername(status.User.Username)
	if !ok {
		return workloadIdentity{}, rejectWorkloadToken("not a ServiceAccount token")
	}
	binding := plugintoken.WorkloadBinding{
		Namespace:         namespace,
		ServiceAccount:    name,
		ServiceAccountUID: status.User.UID,
		Pod:               singleExtra(status.User.Extra[podNameExtra]),
		PodUID:            singleExtra(status.User.Extra[podUIDExtra]),
	}
	if binding.ServiceAccountUID == "" {
		return workloadIdentity{}, rejectWorkloadToken("no ServiceAccount UID")
	}
	if binding.Pod == "" || binding.PodUID == "" {
		return workloadIdentity{}, rejectWorkloadToken("not bound to a pod")
	}

	// The token is verified, so its claims can be read: only its expiry
	// and audiences are used.
	expires, err := sourceTokenExpiry(token, audience)
	if err != nil {
		return workloadIdentity{}, err
	}

	plugin, err := pluginForServiceAccount(ctx, kc, namespace, name)
	if err != nil {
		return workloadIdentity{}, err
	}
	if err := checkWorkloadObjects(ctx, kc, binding); err != nil {
		return workloadIdentity{}, err
	}
	return workloadIdentity{
		plugin:  plugintoken.PluginRef{Cluster: common.LocalClusterName, Name: plugin.Name, UID: string(plugin.UID)},
		binding: binding,
		expires: expires,
	}, nil
}

// parseServiceAccountUsername returns the namespace and name of a
// ServiceAccount from the username Kubernetes authenticated it as.
func parseServiceAccountUsername(username string) (string, string, bool) {
	rest, ok := strings.CutPrefix(username, serviceAccountUserPrefix)
	if !ok {
		return "", "", false
	}
	namespace, name, ok := strings.Cut(rest, ":")
	if !ok || namespace == "" || name == "" || strings.Contains(name, ":") {
		return "", "", false
	}
	return namespace, name, true
}

// singleExtra returns the value of an extra that has exactly one.
func singleExtra(values []string) string {
	if len(values) != 1 {
		return ""
	}
	return values[0]
}

// sourceTokenExpiry returns the expiry of a projected token TokenReview
// already verified. It must carry one, and its only audience must be the
// workload token audience: a token that is also for the Kubernetes API, or
// for anything else, is never exchanged.
func sourceTokenExpiry(token, audience string) (time.Time, error) {
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
		return time.Time{}, rejectWorkloadToken("malformed token")
	}
	aud, err := claims.GetAudience()
	if err != nil || len(aud) != 1 || aud[0] != audience {
		return time.Time{}, rejectWorkloadToken("its audiences are not exactly the workload token audience")
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return time.Time{}, rejectWorkloadToken("no expiry")
	}
	return exp.Time, nil
}

// pluginForServiceAccount returns the one enabled Plugin, not being
// deleted, whose workload names the ServiceAccount namespace/name.
func pluginForServiceAccount(ctx context.Context, kc kubernetes.KubernetesConnector, namespace, name string) (*pluginv1.Plugin, error) {
	plugins, err := kc.ListPlugins(ctx)
	if err != nil {
		return nil, fmt.Errorf("list plugins: %w", err)
	}
	var bound []*pluginv1.Plugin
	for i := range plugins.Items {
		p := &plugins.Items[i]
		if p.Spec.IsEnabled() && p.DeletionTimestamp.IsZero() && namesServiceAccount(p, namespace, name) {
			bound = append(bound, p)
		}
	}
	switch len(bound) {
	case 0:
		return nil, rejectWorkloadToken("no enabled plugin names ServiceAccount %s/%s", namespace, name)
	case 1:
		return bound[0], nil
	default:
		return nil, rejectWorkloadToken("%d enabled plugins name ServiceAccount %s/%s", len(bound), namespace, name)
	}
}

// namesServiceAccount reports whether the Plugin's workload runs as the
// ServiceAccount namespace/name.
func namesServiceAccount(p *pluginv1.Plugin, namespace, name string) bool {
	if p.Spec.Access == nil || p.Spec.Access.Workload == nil {
		return false
	}
	ref := p.Spec.Access.Workload.ServiceAccountRef
	return ref.Namespace == namespace && ref.Name == name
}

// checkWorkloadObjects checks that the ServiceAccount and the pod the token
// was bound to still exist with the UIDs it was issued for, and that the pod
// runs as that ServiceAccount.
func checkWorkloadObjects(ctx context.Context, kc kubernetes.KubernetesConnector, b plugintoken.WorkloadBinding) error {
	sa, err := kc.GetServiceAccount(ctx, types.NamespacedName{Namespace: b.Namespace, Name: b.ServiceAccount})
	switch {
	case k8serrors.IsNotFound(err):
		return rejectWorkloadToken("ServiceAccount %s/%s no longer exists", b.Namespace, b.ServiceAccount)
	case err != nil:
		return fmt.Errorf("get ServiceAccount %s/%s: %w", b.Namespace, b.ServiceAccount, err)
	case string(sa.UID) != b.ServiceAccountUID:
		return rejectWorkloadToken("ServiceAccount %s/%s was replaced", b.Namespace, b.ServiceAccount)
	}
	pod, err := kc.GetPod(ctx, types.NamespacedName{Namespace: b.Namespace, Name: b.Pod})
	switch {
	case k8serrors.IsNotFound(err):
		return rejectWorkloadToken("pod %s/%s no longer exists", b.Namespace, b.Pod)
	case err != nil:
		return fmt.Errorf("get pod %s/%s: %w", b.Namespace, b.Pod, err)
	case string(pod.UID) != b.PodUID:
		return rejectWorkloadToken("pod %s/%s was replaced", b.Namespace, b.Pod)
	case !pod.DeletionTimestamp.IsZero():
		return rejectWorkloadToken("pod %s/%s is being deleted", b.Namespace, b.Pod)
	case pod.Spec.ServiceAccountName != b.ServiceAccount:
		return rejectWorkloadToken("pod %s/%s does not run as ServiceAccount %s", b.Namespace, b.Pod, b.ServiceAccount)
	}
	return nil
}

// handleWorkloadTokenExchange exchanges a plugin daemon's projected
// ServiceAccount token for the plugin's access JWT. It needs no OIDC
// configuration and has its own rate limit. No refresh token is issued, and
// nothing is stored: the daemon exchanges its current projected token again
// before the JWT expires. Neither token is ever logged.
func (e *EverestServer) handleWorkloadTokenExchange(ctx echo.Context, params api.AuthTokenRequest) error {
	if ok, _ := e.workloadAttemptsStore.Allow(ctx.RealIP()); !ok {
		return ctx.JSON(http.StatusTooManyRequests, api.Error{
			Message: new("Too many token exchange attempts"),
		})
	}
	if params.SubjectToken == nil || *params.SubjectToken == "" {
		return ctx.JSON(http.StatusBadRequest, api.Error{
			Message: new("subject_token is required for the token-exchange grant"),
		})
	}

	identity, err := verifyWorkloadToken(ctx.Request().Context(), e.kubeConnector, e.config.WorkloadTokenAudience, *params.SubjectToken)
	switch {
	case errors.Is(err, errWorkloadTokenRejected):
		e.l.Infow("plugin workload token exchange rejected", "reason", err, "remote_ip", ctx.RealIP())
		e.workloadAttemptsStore.IncreaseTimeout(ctx.RealIP())
		// The audience is no secret, and naming it tells a plugin whose
		// chart projects the token with another audience, such as one for
		// OpenEverest in another namespace, what to fix.
		return ctx.JSON(http.StatusUnauthorized, api.Error{
			Message: new(fmt.Sprintf("Invalid workload token: OpenEverest accepts projected ServiceAccount tokens of a plugin's pod whose only audience is %q", e.config.WorkloadTokenAudience)),
		})
	case err != nil:
		e.l.Errorw("cannot verify a plugin workload token", "error", err)
		return errInternalTokenIssue(ctx)
	}

	accessToken, expires, err := e.pluginTokens.MintWorkload(identity.plugin, identity.binding, identity.expires)
	if err != nil {
		e.l.Errorw("failed to create a plugin workload token", "principal", identity.plugin.Subject(), "pluginUID", identity.plugin.UID, "error", err)
		return errInternalTokenIssue(ctx)
	}

	e.workloadAttemptsStore.CleanupVisitor(ctx.RealIP())
	e.l.Infow("plugin workload token issued",
		"principal", identity.plugin.Subject(),
		"pluginUID", identity.plugin.UID,
		"serviceAccount", identity.binding.Namespace+"/"+identity.binding.ServiceAccount,
		"pod", identity.binding.Namespace+"/"+identity.binding.Pod,
		"expires", expires,
	)
	return ctx.JSON(http.StatusOK, api.AuthTokenResponse{
		AccessToken: accessToken,
		TokenType:   api.AuthTokenResponseTokenTypeBearer,
		ExpiresIn:   int(time.Until(expires).Seconds()),
	})
}

// serviceAccountTokenFile is the API server's own ServiceAccount token.
//
//nolint:gochecknoglobals,gosec // a path, not a credential; tests replace it
var serviceAccountTokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// checkWorkloadTokenAudience refuses a workload token audience that the
// Kubernetes API accepts: the audiences of the server's own ServiceAccount
// token, which Kubernetes issues for its API. A projected token for such an
// audience would also be a Kubernetes credential, and any ServiceAccount
// token could be exchanged for a plugin's. Without a token file, as outside
// a cluster, there is nothing to compare with.
func checkWorkloadTokenAudience(l *zap.SugaredLogger, audience string) error {
	raw, err := os.ReadFile(serviceAccountTokenFile)
	if errors.Is(err, os.ErrNotExist) {
		l.Infow("no ServiceAccount token to check the workload token audience against", "file", serviceAccountTokenFile)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the server's ServiceAccount token: %w", err)
	}
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(strings.TrimSpace(string(raw)), claims); err != nil {
		return fmt.Errorf("parse the server's ServiceAccount token: %w", err)
	}
	apiAudiences, err := claims.GetAudience()
	if err != nil {
		return fmt.Errorf("read the audiences of the server's ServiceAccount token: %w", err)
	}
	if slices.Contains(apiAudiences, audience) {
		return fmt.Errorf("WORKLOAD_TOKEN_AUDIENCE %q is an audience of the Kubernetes API; use one specific to OpenEverest", audience)
	}
	return nil
}
