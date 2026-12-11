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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/clock"
	clocktesting "k8s.io/utils/clock/testing"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/events"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

func kubeEvent(name, rv, kind, reason string, at time.Time) eventsv1.Event {
	return eventsv1.Event{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: name, ResourceVersion: rv},
		EventTime:  metav1.NewMicroTime(at),
		Reason:     reason,
		Type:       corev1.EventTypeNormal,
		Regarding:  corev1.ObjectReference{APIVersion: "core.openeverest.io/v1alpha1", Kind: kind, Name: "db1", UID: "uid-1"},
	}
}

type fakeTokenBlocklist struct {
	blocked bool
	err     error
}

func (f fakeTokenBlocklist) IsBlocked(context.Context, *jwt.Token) (bool, error) {
	return f.blocked, f.err
}

// withToken stores a token with claims in ctx, as the JWT middleware does.
func withToken(ctx context.Context, claims jwt.MapClaims) context.Context {
	return context.WithValue(ctx, common.UserCtxKey, &jwt.Token{Claims: claims}) //nolint:staticcheck // the JWT middleware stores the token under this string key
}

func expiresAt(t time.Time) jwt.MapClaims {
	return jwt.MapClaims{"sub": "alice", "exp": float64(t.Unix())}
}

//nolint:ireturn // echo.Context is an interface by design; this is a test helper.
func newEventsRequest(ctx context.Context, t *testing.T) (echo.Context, *httptest.ResponseRecorder) {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/clusters/main/events", nil)
	rec := httptest.NewRecorder()
	return echo.New().NewContext(req, rec), rec
}

func TestToLifecycleEvent(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	ev := kubeEvent("db1.uid-1.phasechanged-7", "7", "Instance", "PhaseChanged", at)
	ev.Type = corev1.EventTypeWarning
	ev.Note = "Instance team-a/db1 phase changed"
	ev.Annotations = map[string]string{
		events.AnnotationEventActorType: "system", events.AnnotationEventActorID: "controller",
		events.AnnotationPhaseFrom: "Ready", events.AnnotationPhaseTo: "Failed",
		events.AnnotationInstance: "db1", events.AnnotationProvider: "percona-server-mysql",
	}

	systemActor := api.LifecycleEventActorTypeSystem
	want := api.LifecycleEvent{
		Name:       "db1.uid-1.phasechanged-7",
		Cursor:     "7",
		OccurredAt: at,
		Type:       "instance.phase-changed",
		Reason:     api.LifecycleEventReasonPhaseChanged,
		Severity:   api.LifecycleEventSeverityWarning,
		Cluster:    "main",
		Namespace:  new("team-a"),
		Object: api.LifecycleEventObject{
			ApiVersion: new("core.openeverest.io/v1alpha1"), Kind: "Instance", Name: "db1", Uid: new("uid-1"),
		},
		Actor:    &api.LifecycleEventActor{Type: &systemActor, Id: new("controller")},
		Phase:    &api.LifecycleEventPhase{From: new("Ready"), To: new("Failed")},
		Message:  new("Instance team-a/db1 phase changed"),
		Instance: new("db1"),
		Provider: new("percona-server-mysql"),
	}
	assert.Equal(t, want, toLifecycleEvent("main", &ev))

	assert.Equal(t, "user.login-succeeded", eventType("User", "LoginSucceeded"))
}

func TestListEvents(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	next := &handlers.MockHandler{}
	list := &eventsv1.EventList{
		ListMeta: metav1.ListMeta{ResourceVersion: "50", Continue: "page-2"},
		Items: []eventsv1.Event{
			kubeEvent("later", "12", "Instance", "PhaseChanged", at.Add(time.Minute)),
			kubeEvent("earlier", "11", "Instance", "Created", at),
			kubeEvent("other-kind", "13", "Backup", "Created", at),
		},
	}
	next.On("ListEvents", mock.Anything, "main", []string{"team-a"}, int64(2), "page-1").Return(list, nil)
	srv := &EverestServer{handler: next}

	t.Run("lists the matching events with list and stream cursors", func(t *testing.T) {
		t.Parallel()
		c, rec := newEventsRequest(context.Background(), t)
		require.NoError(t, srv.ListEvents(c, "main", api.ListEventsParams{
			Namespaces: new("team-a"), Kinds: new("instance"), Limit: new(int64(2)), Continue: new("page-1"),
		}))
		require.Equal(t, http.StatusOK, rec.Code)
		var list api.LifecycleEventList
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
		assert.Equal(t, "50", list.ResourceVersion)
		assert.Equal(t, "page-2", *list.Continue)
		require.Len(t, list.Items, 2)
		assert.Equal(t, "later", list.Items[0].Name)
		assert.Equal(t, "earlier", list.Items[1].Name)
	})

	for name, params := range map[string]api.ListEventsParams{
		"unknown reason":      {Reasons: new("Exploded")},
		"since without watch": {Since: new("42")},
		"continue with watch": {Watch: new(true), Continue: new("next")},
		"limit with watch":    {Watch: new(true), Limit: new(int64(10))},
	} {
		t.Run(name+" is a bad request", func(t *testing.T) {
			t.Parallel()
			c, rec := newEventsRequest(context.Background(), t)
			require.NoError(t, srv.ListEvents(c, "main", params))
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

func TestStreamEvents(t *testing.T) {
	t.Parallel()

	source := watch.NewFake()
	next := &handlers.MockHandler{}
	next.On("WatchEvents", mock.Anything, "main", []string(nil), "40").Return(source, nil)
	srv := &EverestServer{handler: next, clock: clock.RealClock{}, tokenBlocklist: fakeTokenBlocklist{}, authorizer: noRevisions()}

	go func() {
		created := kubeEvent("db1.created", "41", "Instance", "Created", time.Now())
		source.Add(&created)
		filtered := kubeEvent("db1.deleted", "42", "Instance", "Deleted", time.Now())
		source.Add(&filtered)
		// Updates and expiry of the Events are not lifecycle events.
		source.Modify(&created)
		source.Delete(&created)
		source.Action(watch.Bookmark, &eventsv1.Event{ObjectMeta: metav1.ObjectMeta{ResourceVersion: "45"}})
		source.Error(&metav1.Status{Code: http.StatusGone, Reason: metav1.StatusReasonExpired})
	}()

	c, rec := newEventsRequest(withToken(context.Background(), expiresAt(time.Now().Add(time.Hour))), t)
	require.NoError(t, srv.ListEvents(c, "main", api.ListEventsParams{
		Watch: new(true), Since: new("40"), Reasons: new("Created"),
	}))

	assert.Equal(t, "text/event-stream", rec.Header().Get(echo.HeaderContentType))
	frames := strings.Split(strings.TrimSpace(rec.Body.String()), "\n\n")
	require.Len(t, frames, 4, rec.Body.String())
	assert.Equal(t, ": connected", frames[0])
	assert.True(t, strings.HasPrefix(frames[1], "id: 41\nevent: instance.created\ndata: {"), frames[1])
	assert.Equal(t, "id: 45\nevent: bookmark\ndata: {}", frames[2])
	assert.True(t, strings.HasPrefix(frames[3], "event: error\ndata: {\"code\":410,"), frames[3])
}

// startStream serves c, a request to stream the events after since, in the
// background. It returns once the stream has received an event with cursor, so
// its timers are running.
func startStream(t *testing.T, srv *EverestServer, c echo.Context, source *watch.FakeWatcher, since string, cursor int) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- srv.ListEvents(c, "main", api.ListEventsParams{Watch: new(true), Since: new(since)})
	}()
	ev := kubeEvent("db1.created", strconv.Itoa(cursor), "Instance", "Created", time.Now())
	source.Add(&ev) // returns once the stream has received it
	return done
}

func waitForStreamEnd(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the stream did not end")
	}
}

// lastStreamError returns the error event that ended a stream.
func lastStreamError(t *testing.T, body string) eventStreamError {
	t.Helper()
	frames := strings.Split(strings.TrimSpace(body), "\n\n")
	data, ok := strings.CutPrefix(frames[len(frames)-1], "event: error\ndata: ")
	require.True(t, ok, body)
	var streamErr eventStreamError
	require.NoError(t, json.Unmarshal([]byte(data), &streamErr))
	return streamErr
}

func TestStreamEventsEnd(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		claims    jwt.MapClaims
		blocklist fakeTokenBlocklist
		endsAfter time.Duration
		code      int
		message   string
	}{
		"at the token expiry": {
			claims: expiresAt(start.Add(5 * time.Minute)), endsAfter: 5 * time.Minute,
			code: http.StatusUnauthorized, message: "the access token expired",
		},
		"when the token is revoked": {
			claims: expiresAt(start.Add(time.Hour)), blocklist: fakeTokenBlocklist{blocked: true},
			endsAfter: eventStreamKeepAlive, code: http.StatusUnauthorized, message: "the access token was revoked",
		},
		"when the token can't be checked": {
			claims: expiresAt(start.Add(time.Hour)), blocklist: fakeTokenBlocklist{err: errors.New("boom")},
			endsAfter: eventStreamKeepAlive, code: http.StatusInternalServerError, message: "could not be checked",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fakeClock := clocktesting.NewFakeClock(start)
			source := watch.NewFake()
			next := &handlers.MockHandler{}
			next.On("WatchEvents", mock.Anything, "main", []string(nil), "40").Return(source, nil)
			srv := &EverestServer{handler: next, clock: fakeClock, tokenBlocklist: tc.blocklist, l: zap.NewNop().Sugar(), authorizer: noRevisions()}

			c, rec := newEventsRequest(withToken(t.Context(), tc.claims), t)
			done := startStream(t, srv, c, source, "40", 41)
			fakeClock.Step(tc.endsAfter - time.Second)
			select {
			case <-done:
				require.FailNow(t, "the stream ended early", rec.Body.String())
			case <-time.After(50 * time.Millisecond):
			}
			fakeClock.Step(time.Second)
			waitForStreamEnd(t, done)

			assert.Contains(t, rec.Body.String(), "id: 41\nevent: instance.created\n")
			streamErr := lastStreamError(t, rec.Body.String())
			assert.Equal(t, tc.code, streamErr.Code)
			assert.Contains(t, streamErr.Message, tc.message)
		})
	}

	for name, claims := range map[string]jwt.MapClaims{
		"needs a token":              nil,
		"needs a token that expires": {"sub": "alice"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			if claims != nil {
				ctx = withToken(ctx, claims)
			}
			next := &handlers.MockHandler{}
			srv := &EverestServer{handler: next, clock: clock.RealClock{}, tokenBlocklist: fakeTokenBlocklist{}, authorizer: noRevisions()}
			c, rec := newEventsRequest(ctx, t)
			require.NoError(t, srv.ListEvents(c, "main", api.ListEventsParams{Watch: new(true)}))
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			next.AssertNotCalled(t, "WatchEvents", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

// A client whose stream ended at the token expiry reconnects with a new token and
// since set to the last cursor it received, and gets the events after it.
func TestStreamEventsResumeAfterExpiry(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	fakeClock := clocktesting.NewFakeClock(start)
	first, second := watch.NewFake(), watch.NewFake()
	next := &handlers.MockHandler{}
	next.On("WatchEvents", mock.Anything, "main", []string(nil), "40").Return(first, nil).Once()
	next.On("WatchEvents", mock.Anything, "main", []string(nil), "41").Return(second, nil).Once()
	srv := &EverestServer{handler: next, clock: fakeClock, tokenBlocklist: fakeTokenBlocklist{}, authorizer: noRevisions()}

	c, rec := newEventsRequest(withToken(t.Context(), expiresAt(start.Add(time.Minute))), t)
	done := startStream(t, srv, c, first, "40", 41)
	fakeClock.Step(time.Minute)
	waitForStreamEnd(t, done)
	assert.Equal(t, http.StatusUnauthorized, lastStreamError(t, rec.Body.String()).Code)

	ctx, cancel := context.WithCancel(withToken(t.Context(), expiresAt(start.Add(16*time.Minute))))
	c, rec = newEventsRequest(ctx, t)
	done = startStream(t, srv, c, second, "41", 42)
	cancel()
	waitForStreamEnd(t, done)
	assert.Contains(t, rec.Body.String(), "id: 42\nevent: instance.created\n")
	next.AssertExpectations(t)
}

func TestListEventsRequestValidation(t *testing.T) {
	t.Parallel()

	swagger, err := api.GetSpec()
	require.NoError(t, err)
	e := echo.New()
	g := e.Group("/v1")
	g.Use(requestValidator(swagger))
	g.GET("/clusters/:cluster/events", func(c echo.Context) error {
		return c.String(http.StatusOK, c.QueryParam("limit"))
	})

	for name, tc := range map[string]struct {
		query, limit string
		code         int
	}{
		// The handler rejects limit with watch, so the validator must not default it.
		"watch":              {query: "watch=true&since=42", code: http.StatusOK},
		"list":               {query: "", code: http.StatusOK},
		"list with a limit":  {query: "limit=5", limit: "5", code: http.StatusOK},
		"limit out of range": {query: "limit=1001", code: http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/clusters/main/events?"+tc.query, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			require.Equal(t, tc.code, rec.Code, rec.Body.String())
			if tc.code == http.StatusOK {
				assert.Equal(t, tc.limit, rec.Body.String())
			}
		})
	}
}

// noRevisions returns an Authorizer that does not compute revisions.
func noRevisions() *revisionAuthorizer {
	return &revisionAuthorizer{err: rbac.ErrRevisionUnavailable}
}

// checkSignalingBlocklist is a tokenBlocklist that never blocks a token and
// signals every check, which an event stream makes on every keepalive.
type checkSignalingBlocklist chan struct{}

func (b checkSignalingBlocklist) IsBlocked(context.Context, *jwt.Token) (bool, error) {
	select {
	case b <- struct{}{}:
	default:
	}
	return false, nil
}

// startPinnedStream is startStream behind the middleware that pins the
// policy and sets the revision header, as the API serves a stream.
func startPinnedStream(t *testing.T, srv *EverestServer, c echo.Context, source *watch.FakeWatcher, since string, cursor int) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	handler := pinPolicySnapshot(srv.authorizer, srv.l)(func(c echo.Context) error {
		return srv.ListEvents(c, "main", api.ListEventsParams{Watch: new(true), Since: new(since)})
	})
	go func() {
		done <- handler(c)
	}()
	ev := kubeEvent("db1.created", strconv.Itoa(cursor), "Instance", "Created", time.Now())
	source.Add(&ev) // returns once the stream has received it
	return done
}

func addEvent(source *watch.FakeWatcher, cursor int) {
	ev := kubeEvent("db1.created", strconv.Itoa(cursor), "Instance", "Created", time.Now())
	source.Add(&ev)
}

func TestStreamEventsAuthzRevision(t *testing.T) {
	t.Parallel()

	const authzAlice1 = `event: authz` + "\n" + `data: {"revision":"alice@1"}`

	for name, tc := range map[string]struct {
		authorizer *revisionAuthorizer
		header     string
		frames     []string
	}{
		"sent at open and before the first event after it changes": {
			authorizer: &revisionAuthorizer{asked: make(chan struct{}, 8)},
			header:     "alice@0",
			frames:     []string{": connected", "id: 41", authzAlice1, "id: 42", "id: 43"},
		},
		"never sent while revisions are unavailable": {
			authorizer: noRevisions(),
			frames:     []string{": connected", "id: 41", "id: 42", "id: 43"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			source := watch.NewFake()
			next := &handlers.MockHandler{}
			next.On("WatchEvents", mock.Anything, "main", []string(nil), "40").Return(source, nil)
			srv := &EverestServer{
				handler: next, clock: clock.RealClock{}, tokenBlocklist: fakeTokenBlocklist{},
				authorizer: tc.authorizer, l: zap.NewNop().Sugar(),
			}

			ctx, cancel := context.WithCancel(withToken(t.Context(), expiresAt(time.Now().Add(time.Hour))))
			c, rec := newEventsRequest(ctx, t)
			done := startPinnedStream(t, srv, c, source, "40", 41)
			// The stream has received event 41 but may not have checked the
			// revision for it yet: reload only once it has, at open and
			// before event 41, so the change shows before event 42.
			if tc.authorizer.asked != nil {
				for range 2 {
					<-tc.authorizer.asked
				}
			}
			tc.authorizer.reload()
			addEvent(source, 42)
			addEvent(source, 43)
			cancel()
			waitForStreamEnd(t, done)

			assert.Equal(t, tc.header, rec.Header().Get(authzRevisionHeader))
			assert.Equal(t, tc.frames, frameHeads(rec.Body.String()))
		})
	}

	t.Run("sent on a keepalive after it changes", func(t *testing.T) {
		t.Parallel()
		start := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		fakeClock := clocktesting.NewFakeClock(start)
		source := watch.NewFake()
		next := &handlers.MockHandler{}
		next.On("WatchEvents", mock.Anything, "main", []string(nil), "40").Return(source, nil)
		checked := make(checkSignalingBlocklist, 1)
		authorizer := &revisionAuthorizer{asked: make(chan struct{}, 8)}
		srv := &EverestServer{
			handler: next, clock: fakeClock, tokenBlocklist: checked,
			authorizer: authorizer, l: zap.NewNop().Sugar(),
		}

		c, rec := newEventsRequest(withToken(t.Context(), expiresAt(start.Add(eventStreamKeepAlive+time.Second))), t)
		done := startPinnedStream(t, srv, c, source, "40", 41)
		// Reload only once the stream has checked the revision for event 41,
		// so the change shows on the keepalive.
		for range 2 {
			<-authorizer.asked
		}
		authorizer.reload()
		fakeClock.Step(eventStreamKeepAlive)
		select {
		case <-checked: // the stream is handling the keepalive
		case <-time.After(5 * time.Second):
			require.FailNow(t, "the stream did not keep alive")
		}
		fakeClock.Step(time.Second) // the token expires
		waitForStreamEnd(t, done)

		assert.Equal(t, "alice@0", rec.Header().Get(authzRevisionHeader))
		assert.Equal(t,
			[]string{": connected", "id: 41", authzAlice1, ": keepalive", "event: error"},
			frameHeads(rec.Body.String()),
		)
	})
}

// frameHeads returns the frames of a stream, each cut at its first line
// unless it is an authz event, which is kept whole.
func frameHeads(body string) []string {
	var heads []string
	for frame := range strings.SplitSeq(strings.TrimSpace(body), "\n\n") {
		if !strings.HasPrefix(frame, "event: "+authzEventType+"\n") {
			frame, _, _ = strings.Cut(frame, "\n")
		}
		heads = append(heads, frame)
	}
	return heads
}
