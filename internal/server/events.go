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
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/watch"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/events"
	"github.com/openeverest/openeverest/v2/pkg/rbac"
)

// eventStreamKeepAlive is how often an idle event stream sends a comment, so
// proxies don't close it, and checks that its access token was not revoked
// and whether the caller's authorization revision changed.
const eventStreamKeepAlive = 30 * time.Second

// authzEventType is the type of the event a stream sends when the caller's
// authorization revision changes (spec 013 §4.10).
const authzEventType = "authz"

// tokenBlocklist reports whether an access token was revoked: the user logged out,
// or the built-in account was deleted or its password changed.
type tokenBlocklist interface {
	IsBlocked(ctx context.Context, token *jwt.Token) (bool, error)
}

// ListEvents lists the lifecycle events of a cluster, or streams them as Server-Sent
// Events with watch=true.
func (e *EverestServer) ListEvents(c echo.Context, cluster string, params api.ListEventsParams) error {
	filter, err := newEventFilter(params)
	if err != nil {
		return c.JSON(http.StatusBadRequest, api.Error{Message: new(err.Error())})
	}
	namespaces := splitCSV(params.Namespaces)
	since := ""
	if params.Since != nil {
		since = *params.Since
	}

	if params.Watch != nil && *params.Watch {
		if params.Limit != nil || (params.Continue != nil && *params.Continue != "") {
			return c.JSON(http.StatusBadRequest, api.Error{Message: new("limit and continue are only supported when listing events")})
		}
		return e.streamEvents(c, cluster, namespaces, since, filter)
	}
	if since != "" {
		return c.JSON(http.StatusBadRequest, api.Error{Message: new("since is only supported with watch=true")})
	}

	limit := int64(100)
	if params.Limit != nil {
		limit = *params.Limit
	}
	continueToken := ""
	if params.Continue != nil {
		continueToken = *params.Continue
	}
	list, err := e.handler.ListEvents(c.Request().Context(), cluster, namespaces, limit, continueToken)
	if err != nil {
		return err
	}
	items := make([]api.LifecycleEvent, 0, len(list.Items))
	for i := range list.Items {
		if filter.matches(&list.Items[i]) {
			items = append(items, toLifecycleEvent(cluster, &list.Items[i]))
		}
	}
	return c.JSON(http.StatusOK, api.LifecycleEventList{
		Items: items, ResourceVersion: list.ResourceVersion, Continue: nonEmpty(list.Continue),
	})
}

func (e *EverestServer) streamEvents(c echo.Context, cluster string, namespaces []string, since string, filter eventFilter) error {
	ctx := c.Request().Context()
	token, err := common.ExtractToken(ctx)
	if err != nil {
		return c.JSON(http.StatusUnauthorized, api.Error{Message: new("Invalid token")})
	}
	// Access tokens always expire; a token without an expiry can't bound the stream.
	exp, err := token.Claims.GetExpirationTime()
	if err != nil || exp == nil {
		return c.JSON(http.StatusUnauthorized, api.Error{Message: new("Invalid token")})
	}

	w, err := e.handler.WatchEvents(ctx, cluster, namespaces, since)
	if err != nil {
		return err
	}
	defer w.Stop()

	res := c.Response()
	res.Header().Set(echo.HeaderContentType, "text/event-stream")
	res.Header().Set(echo.HeaderCacheControl, "no-cache")
	res.Header().Set(echo.HeaderConnection, "keep-alive")
	res.Header().Set("X-Accel-Buffering", "no") // disable nginx/proxy buffering
	// The stream opens with the revision pinPolicySnapshot set in the header.
	revisions := e.newAuthzRevisionWatch(ctx, rbac.Revision(res.Header().Get(authzRevisionHeader)))
	res.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(res, ": connected\n\n"); err != nil {
		return nil // the client is gone
	}
	res.Flush()

	// The JWT middleware checks the token only when the stream opens: end the
	// stream when the token expires, so the client reconnects with a fresh one,
	// and check on every keepalive that it was not revoked.
	//
	// The events are authorized against the policy current when each arrives,
	// so the revision is checked against it too: before each event, and on
	// every keepalive for a stream that has none.
	expiry := e.clock.NewTimer(exp.Sub(e.clock.Now()))
	defer expiry.Stop()
	keepAlive := e.clock.NewTicker(eventStreamKeepAlive)
	defer keepAlive.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-expiry.C():
			_ = writeSSE(res, "", "error", eventStreamError{
				Code:    http.StatusUnauthorized,
				Message: "the access token expired: stream again with a new token and since set to the last cursor received",
			})
			res.Flush()
			return nil
		case <-keepAlive.C():
			if streamErr, revoked := e.checkEventStreamToken(ctx, token); revoked {
				_ = writeSSE(res, "", "error", streamErr)
				res.Flush()
				return nil
			}
			if err := revisions.sendChange(ctx, res); err != nil {
				return nil // the client is gone
			}
			if _, err := io.WriteString(res, ": keepalive\n\n"); err != nil {
				return nil // the client is gone
			}
		case ev, ok := <-w.ResultChan():
			if !ok {
				return nil
			}
			if err := revisions.sendChange(ctx, res); err != nil {
				return nil // the client is gone
			}
			done, err := writeWatchEvent(res, cluster, ev, filter)
			if err != nil || done {
				return nil // the client is gone or the stream ended
			}
		}
		res.Flush()
	}
}

// checkEventStreamToken reports whether a stream must end because its token was
// revoked, or could not be checked, and the error event that ends it.
func (e *EverestServer) checkEventStreamToken(ctx context.Context, token *jwt.Token) (eventStreamError, bool) {
	blocked, err := e.tokenBlocklist.IsBlocked(ctx, token)
	if err != nil {
		e.l.Errorf("failed to check the access token of an event stream: %v", err)
		return eventStreamError{Code: http.StatusInternalServerError, Message: "the access token could not be checked"}, true
	}
	if blocked {
		return eventStreamError{Code: http.StatusUnauthorized, Message: "the access token was revoked"}, true
	}
	return eventStreamError{}, false
}

// authzRevisionWatch sends an event stream's client an authz event when its
// authorization revision changes.
type authzRevisionWatch struct {
	authorizer rbac.Authorizer
	l          *zap.SugaredLogger
	user       rbac.User
	// authenticated is false when the stream's caller could not be resolved;
	// it then sends nothing.
	authenticated bool
	// sent is the revision the client has: the stream's header, or the last
	// authz event.
	sent rbac.Revision
}

// authzEvent is the data of an authz event.
type authzEvent struct {
	Revision string `json:"revision"`
}

// newAuthzRevisionWatch returns the authzRevisionWatch of a stream whose
// client has the revision opened.
func (e *EverestServer) newAuthzRevisionWatch(ctx context.Context, opened rbac.Revision) *authzRevisionWatch {
	user, err := rbac.GetUser(ctx)
	return &authzRevisionWatch{authorizer: e.authorizer, l: e.l, user: user, authenticated: err == nil, sent: opened}
}

// sendChange writes an authz event to w if the caller's revision in the
// current policy differs from the one the client has. It returns the error
// of the write.
func (r *authzRevisionWatch) sendChange(ctx context.Context, w io.Writer) error {
	if !r.authenticated {
		return nil
	}
	current := userAuthzRevision(r.authorizer.Pin(ctx), r.authorizer, r.l, r.user)
	if current == "" || current == r.sent {
		return nil
	}
	if err := writeSSE(w, "", authzEventType, authzEvent{Revision: string(current)}); err != nil {
		return err
	}
	r.sent = current
	return nil
}

// writeWatchEvent writes ev as a Server-Sent Event. It returns done when the stream
// must end.
func writeWatchEvent(w io.Writer, cluster string, ev watch.Event, filter eventFilter) (bool, error) {
	switch ev.Type {
	case watch.Added:
		kubeEvent, ok := ev.Object.(*eventsv1.Event)
		if !ok || !filter.matches(kubeEvent) {
			return false, nil
		}
		event := toLifecycleEvent(cluster, kubeEvent)
		return false, writeSSE(w, event.Cursor, event.Type, event)
	case watch.Bookmark:
		obj, err := meta.Accessor(ev.Object)
		if err != nil {
			return false, nil //nolint:nilerr // a malformed bookmark is skipped
		}
		return false, writeSSE(w, obj.GetResourceVersion(), "bookmark", struct{}{})
	case watch.Error:
		code, message := http.StatusInternalServerError, "the event stream failed"
		if statusErr, ok := errors.AsType[*apierrors.StatusError](apierrors.FromObject(ev.Object)); ok {
			code, message = int(statusErr.Status().Code), statusErr.Error()
		}
		if code == http.StatusGone {
			message = "the cursor is too old: list the events again and stream from the new resourceVersion"
		}
		return true, writeSSE(w, "", "error", eventStreamError{Code: code, Message: message})
	case watch.Modified, watch.Deleted:
		// Lifecycle events are only created; updates and their expiry are not new events.
		return false, nil
	}
	return false, nil
}

type eventStreamError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func writeSSE(w io.Writer, id, eventType string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return nil //nolint:nilerr // an event that can't be encoded is skipped
	}
	var frame strings.Builder
	if id != "" {
		fmt.Fprintf(&frame, "id: %s\n", id)
	}
	fmt.Fprintf(&frame, "event: %s\ndata: %s\n\n", eventType, payload)
	_, err = io.WriteString(w, frame.String())
	return err
}

// eventFilter keeps the events with one of the requested kinds and reasons.
type eventFilter struct {
	kinds   []string
	reasons []string
}

func newEventFilter(params api.ListEventsParams) (eventFilter, error) {
	filter := eventFilter{reasons: splitCSV(params.Reasons)}
	for _, kind := range splitCSV(params.Kinds) {
		filter.kinds = append(filter.kinds, strings.ToLower(kind))
	}
	for _, reason := range filter.reasons {
		if !slices.Contains(events.AllReasons, events.Reason(reason)) {
			return eventFilter{}, fmt.Errorf("unknown reason %q", reason)
		}
	}
	return filter, nil
}

func (f eventFilter) matches(ev *eventsv1.Event) bool {
	if len(f.kinds) > 0 && !slices.Contains(f.kinds, strings.ToLower(ev.Regarding.Kind)) {
		return false
	}
	return len(f.reasons) == 0 || slices.Contains(f.reasons, ev.Reason)
}

func splitCSV(raw *string) []string {
	if raw == nil {
		return nil
	}
	var values []string
	for v := range strings.SplitSeq(*raw, ",") {
		if v = strings.TrimSpace(v); v != "" {
			values = append(values, v)
		}
	}
	return values
}

func toLifecycleEvent(cluster string, ev *eventsv1.Event) api.LifecycleEvent {
	occurredAt := ev.EventTime.Time
	if occurredAt.IsZero() {
		occurredAt = ev.CreationTimestamp.Time
	}
	out := api.LifecycleEvent{
		Name:       ev.Name,
		Cursor:     ev.ResourceVersion,
		OccurredAt: occurredAt.UTC(),
		Type:       eventType(ev.Regarding.Kind, ev.Reason),
		Reason:     api.LifecycleEventReason(ev.Reason),
		Severity:   api.LifecycleEventSeverity(ev.Type),
		Cluster:    cluster,
		Object: api.LifecycleEventObject{
			ApiVersion: nonEmpty(ev.Regarding.APIVersion),
			Kind:       ev.Regarding.Kind,
			Name:       ev.Regarding.Name,
			Uid:        nonEmpty(string(ev.Regarding.UID)),
		},
		Namespace: nonEmpty(ev.Namespace),
		Message:   nonEmpty(ev.Note),
		SourceIP:  nonEmpty(ev.Annotations[events.AnnotationSourceIP]),
		Instance:  nonEmpty(ev.Annotations[events.AnnotationInstance]),
		Provider:  nonEmpty(ev.Annotations[events.AnnotationProvider]),
	}
	if actorType, actorID := ev.Annotations[events.AnnotationEventActorType], ev.Annotations[events.AnnotationEventActorID]; actorType != "" || actorID != "" {
		out.Actor = &api.LifecycleEventActor{Id: nonEmpty(actorID)}
		if actorType != "" {
			typ := api.LifecycleEventActorType(actorType)
			out.Actor.Type = &typ
		}
	}
	if from, to := ev.Annotations[events.AnnotationPhaseFrom], ev.Annotations[events.AnnotationPhaseTo]; from != "" || to != "" {
		out.Phase = &api.LifecycleEventPhase{From: nonEmpty(from), To: nonEmpty(to)}
	}
	if generation, err := strconv.ParseInt(ev.Annotations[events.AnnotationGeneration], 10, 64); err == nil {
		out.Generation = &generation
	}
	return out
}

// eventType returns the kind and reason of an event in the form "instance.phase-changed".
func eventType(kind, reason string) string {
	var kebab strings.Builder
	for i, r := range reason {
		if i > 0 && r >= 'A' && r <= 'Z' {
			kebab.WriteByte('-')
		}
		kebab.WriteRune(r)
	}
	return strings.ToLower(kind) + "." + strings.ToLower(kebab.String())
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
