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
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// heldHasher holds every call until release is closed.
type heldHasher struct {
	started chan struct{}
	release chan struct{}
}

func (h *heldHasher) Hash(context.Context, string) (string, error) {
	h.started <- struct{}{}
	<-h.release
	return "", nil
}

func (h *heldHasher) Verify(context.Context, string, string) (bool, bool, error) {
	h.started <- struct{}{}
	<-h.release
	return false, false, nil
}

type nopBlocklist struct{}

func (nopBlocklist) Block(context.Context, *jwt.Token) error { return nil }

func (nopBlocklist) IsBlocked(context.Context, *jwt.Token) (bool, error) { return false, nil }

func TestPasswordGrantBusy(t *testing.T) {
	t.Parallel()
	const namespace = "openeverest-system"
	c := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: common.EverestAccountsSecretName, Namespace: namespace},
		Data: map[string][]byte{common.EverestAccountsFileName: []byte(
			"alice:\n  enabled: true\n  capabilities: [login]\n  passwordHash: $pbkdf2-sha256$i=1$c2FsdA$MDEyMzQ1Njc4OWFiY2RlZg\n",
		)},
	}).Build()
	k := kubernetes.NewEmpty(zap.NewNop().Sugar(), namespace).WithKubernetesClient(c)

	// The one slot is taken by a hash that doesn't finish before the test.
	held := &heldHasher{started: make(chan struct{}, 1), release: make(chan struct{})}
	t.Cleanup(func() { close(held.release) })
	limiter := password.NewLimiter(held, 1, 0)
	go func() { _, _ = limiter.Hash(context.Background(), "") }()
	<-held.started

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	mgr, err := session.New(context.Background(), zap.NewNop().Sugar(), namespace,
		session.WithAccountManager(k.AccountsWithHasher(limiter)),
		session.WithSigningKey(key),
		session.WithBlocklist(nopBlocklist{}),
	)
	require.NoError(t, err)
	e := &EverestServer{
		l:             zap.NewNop().Sugar(),
		sessionMgr:    mgr,
		attemptsStore: newGrantRateLimiter(100),
		metrics:       newAPIMetrics(),
	}

	for i, user := range []string{"alice", "unknown"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/auth/token",
			strings.NewReader(`{"grant_type":"password","username":"`+user+`","password":"pw"}`))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", i+1)
		rec := httptest.NewRecorder()
		require.NoError(t, e.CreateAuthToken(echo.New().NewContext(req, rec)))

		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, user)
		assert.Equal(t, "2", rec.Header().Get("Retry-After"), user)
	}
	assert.InDelta(t, 2, testutil.ToFloat64(e.metrics.loginsThrottled), 0)
	var verifications dto.Metric
	require.NoError(t, e.metrics.passwordVerification.Write(&verifications))
	assert.Zero(t, verifications.GetHistogram().GetSampleCount(), "nothing was verified")

	// The refused attempts don't count against the clients.
	for i := range 2 {
		visitor := e.attemptsStore.visitors[fmt.Sprintf("192.0.2.%d", i+1)]
		require.NotNil(t, visitor, "the rate limiting saw the attempt")
		assert.Equal(t, initialTimeout, visitor.timeout)
	}
}
