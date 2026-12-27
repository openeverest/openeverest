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

package plugintoken

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/openeverest/openeverest/v2/internal/session"
)

// A workload token is the API credential of an in-cluster plugin daemon
// (spec 005 §4.12). The daemon gets it from POST /v1/auth/token by
// exchanging its pod-bound, projected ServiceAccount token; only the API
// server mints it. Its subject is the plugin, bound to the Plugin's UID, and
// it records the ServiceAccount and pod that proved it. The API reads the
// Plugin's current workload declaration on every request.
const (
	// WorkloadTTL bounds a workload token's lifetime. It is never refreshed:
	// the daemon exchanges its current projected token again.
	WorkloadTTL = 15 * time.Minute

	// WorkloadClaim holds the Kubernetes workload that proved the plugin's
	// identity: its ServiceAccount and pod.
	WorkloadClaim = "workload"
)

// subjectClaim is the registered "sub" claim.
const subjectClaim = "sub"

// The fields of WorkloadClaim.
const (
	workloadNamespace         = "namespace"
	workloadServiceAccount    = "service_account"
	workloadServiceAccountUID = "service_account_uid"
	workloadPod               = "pod"
	workloadPodUID            = "pod_uid"
)

// WorkloadBinding is the Kubernetes workload a workload token was issued
// to: a ServiceAccount and the pod its projected token was bound to.
type WorkloadBinding struct {
	Namespace         string
	ServiceAccount    string
	ServiceAccountUID string
	Pod               string
	PodUID            string
}

func (b WorkloadBinding) valid() bool {
	return b.Namespace != "" && b.ServiceAccount != "" && b.ServiceAccountUID != "" && b.Pod != "" && b.PodUID != ""
}

var (
	errInvalidBinding = errors.New("invalid workload binding")
	errExpired        = errors.New("the workload token would already be expired")
)

// MintWorkload mints a workload token for plugin, proved by binding. It
// expires after WorkloadTTL, and never after notAfter, the expiry of the
// token the workload proved itself with. It returns the token and its
// expiry.
func (s *Service) MintWorkload(plugin PluginRef, binding WorkloadBinding, notAfter time.Time) (string, time.Time, error) {
	if !plugin.valid() {
		return "", time.Time{}, errInvalidPlugin
	}
	if !binding.valid() {
		return "", time.Time{}, errInvalidBinding
	}
	now := time.Now().UTC()
	expires := now.Add(WorkloadTTL)
	if notAfter.Before(expires) {
		expires = notAfter.UTC()
	}
	// The expiry is in whole seconds: the token must outlive none of it.
	expires = expires.Truncate(time.Second)
	if !expires.After(now) {
		return "", time.Time{}, errExpired
	}

	// No "nbf", as for delegated tokens: another replica whose clock runs
	// behind must not reject a token just minted.
	claims := jwt.MapClaims{
		"iss":              session.SessionManagerClaimsIssuer,
		"aud":              []string{DelegatedAudience},
		subjectClaim:       plugin.Subject(),
		"jti":              uuid.NewString(),
		"iat":              jwt.NewNumericDate(now),
		"exp":              jwt.NewNumericDate(expires),
		PrincipalTypeClaim: PrincipalTypePlugin,
		PluginUIDClaim:     plugin.UID,
		WorkloadClaim: map[string]any{
			workloadNamespace:         binding.Namespace,
			workloadServiceAccount:    binding.ServiceAccount,
			workloadServiceAccountUID: binding.ServiceAccountUID,
			workloadPod:               binding.Pod,
			workloadPodUID:            binding.PodUID,
		},
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(s.signingKey)
	if err != nil {
		return "", time.Time{}, err
	}
	return raw, expires, nil
}

// WorkloadPrincipal returns the Plugin a workload token identifies and the
// workload it was issued to.
func WorkloadPrincipal(claims jwt.MapClaims) (PluginRef, WorkloadBinding, bool) {
	if claims[PrincipalTypeClaim] != PrincipalTypePlugin {
		return PluginRef{}, WorkloadBinding{}, false
	}
	sub, _ := claims[subjectClaim].(string)
	uid, _ := claims[PluginUIDClaim].(string)
	cluster, name, ok := ParsePluginSubject(sub)
	ref := PluginRef{Cluster: cluster, Name: name, UID: uid}
	if !ok || !ref.valid() {
		return PluginRef{}, WorkloadBinding{}, false
	}
	raw, ok := claims[WorkloadClaim].(map[string]any)
	if !ok {
		return PluginRef{}, WorkloadBinding{}, false
	}
	field := func(name string) string {
		v, _ := raw[name].(string)
		return v
	}
	binding := WorkloadBinding{
		Namespace:         field(workloadNamespace),
		ServiceAccount:    field(workloadServiceAccount),
		ServiceAccountUID: field(workloadServiceAccountUID),
		Pod:               field(workloadPod),
		PodUID:            field(workloadPodUID),
	}
	if !binding.valid() {
		return PluginRef{}, WorkloadBinding{}, false
	}
	return ref, binding, true
}
