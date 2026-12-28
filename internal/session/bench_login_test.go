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

package session

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gopkg.in/yaml.v2"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/openeverest/v2/internal/accounts"
	"github.com/openeverest/openeverest/v2/internal/accounts/password"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// benchmarkPasswordHashWait is how long a login of the API server waits
// for a password hashing slot.
const benchmarkPasswordHashWait = 2 * time.Second

// BenchmarkLogin measures the password path of a login as the API server
// runs it: the verification of the password through the server's hashing
// semaphore, and the signing of the session token. Each operation runs
// that many concurrent logins of one user; ms/login is the mean latency a
// login sees, max-ms/login the slowest, and busy/op the logins refused
// for want of a hashing slot, answered 503. hack/bench-login.sh runs it at
// the chart's CPU limit.
func BenchmarkLogin(b *testing.B) {
	const user, pw = "admin", "a-password-of-32-characters-long"
	hash, err := password.Hash(pw)
	require.NoError(b, err)
	_, err = password.DummyHash()
	require.NoError(b, err)
	users, err := yaml.Marshal(map[string]*accounts.Account{user: {
		Enabled:      true,
		Capabilities: []accounts.AccountCapability{accounts.AccountCapabilityLogin},
		PasswordHash: hash,
	}})
	require.NoError(b, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(b, err)

	for _, tc := range loginBenchmarkCases() {
		b.Run(fmt.Sprintf("slots=%d/concurrent=%d", tc.slots, tc.concurrent), func(b *testing.B) {
			concurrent := tc.concurrent
			c := fakeclient.NewClientBuilder().WithScheme(kubernetes.CreateScheme()).WithObjects(userSecret(string(users))).Build()
			k := kubernetes.NewEmpty(zap.NewNop().Sugar(), "test-ns").WithKubernetesClient(c)
			hasher := password.NewLimiter(password.Local, tc.slots, benchmarkPasswordHashWait)
			mgr := &Manager{accountManager: k.AccountsWithHasher(hasher), signingKey: key, l: zap.NewNop().Sugar()}

			var (
				mu      sync.Mutex
				total   time.Duration
				slowest time.Duration
				logins  int
				busy    int
				ops     int
			)
			login := func() {
				start := time.Now()
				err := mgr.Authenticate(context.Background(), user, pw)
				if err == nil {
					_, err = mgr.Create(user+":login", 900, "")
				}
				d := time.Since(start)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					logins++
					total += d
					slowest = max(slowest, d)
				case errors.Is(err, password.ErrBusy):
					busy++
				default:
					b.Error(err)
				}
			}
			for b.Loop() {
				var wg sync.WaitGroup
				for range concurrent {
					wg.Go(login)
				}
				wg.Wait()
				ops++
			}
			if logins > 0 {
				b.ReportMetric(float64(total)/float64(logins)/float64(time.Millisecond), "ms/login")
				b.ReportMetric(float64(slowest)/float64(time.Millisecond), "max-ms/login")
			}
			b.ReportMetric(float64(busy)/float64(ops), "busy/op")
		})
	}
}

type loginBenchmarkCase struct {
	slots, concurrent int
}

// loginBenchmarkCases returns 1, 2 and 4 concurrent logins with one
// hashing slot, the server's default PASSWORD_HASH_CONCURRENCY, and with
// two, to compare.
func loginBenchmarkCases() []loginBenchmarkCase {
	slotCounts, concurrency := []int{1, 2}, []int{1, 2, 4}
	cases := make([]loginBenchmarkCase, 0, len(slotCounts)*len(concurrency))
	for _, slots := range slotCounts {
		for _, concurrent := range concurrency {
			cases = append(cases, loginBenchmarkCase{slots: slots, concurrent: concurrent})
		}
	}
	return cases
}
