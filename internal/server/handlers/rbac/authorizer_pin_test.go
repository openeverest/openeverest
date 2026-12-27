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

package rbac

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/openeverest/openeverest/v2/internal/rbac"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// pinCounter is an Authorizer that counts the snapshots pinned.
type pinCounter struct {
	rbac.Authorizer

	pins atomic.Int64
}

func (p *pinCounter) Pin(ctx context.Context) context.Context {
	p.pins.Add(1)
	return p.Authorizer.Pin(ctx)
}

// TestRBAC_WatchEventsPinsEachEvent checks that a stream checks each event
// against the policy current when it arrives, not the one pinned when the
// stream opened.
func TestRBAC_WatchEventsPinsEachEvent(t *testing.T) {
	t.Parallel()

	ctx := testUserContext(rbac.User{Subject: "bob"})
	policy := newPolicy("p, role:test, *, read-events, */*/*", "p, role:test, *, read-events, */*", "g, bob, role:test")
	authorizer, err := rbac.NewAuthorizer(ctx, newConfigMapMock(policy), zap.NewNop().Sugar())
	require.NoError(t, err)
	counter := &pinCounter{Authorizer: authorizer}
	source := watch.NewFake()
	next := &handlers.MockHandler{}
	next.On("WatchEvents", mock.Anything, "prod", mock.Anything, "42").Return(source, nil)
	h := replay(t, &rbacHandler{next: next, log: zap.NewNop().Sugar(), authorizer: counter, userGetter: testUserGetter})

	w, err := h.WatchEvents(ctx, "prod", nil, "42")
	require.NoError(t, err)
	defer w.Stop()

	events := allLifecycleEvents()
	go func() {
		for _, ev := range events {
			source.Add(&ev)
		}
		source.Action(watch.Bookmark, &eventsv1.Event{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "100"}})
	}()
	for done := false; !done; {
		select {
		case ev := <-w.ResultChan():
			done = ev.Type == watch.Bookmark
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for the bookmark")
		}
	}

	assert.Equal(t, int64(len(events)), counter.pins.Load(), "each event, and only an event, pins a snapshot")
}
