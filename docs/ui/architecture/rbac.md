# RBAC in the Everest UI

This document describes how the Everest host UI makes authorization decisions.
The backend remains the enforcement point; UI reviews only decide what to show
and which actions to offer.

## Core rules

```mermaid
flowchart LR
  C[UI consumer] -->|operation + params| R[Review client]
  R -->|batched questions| A[POST /self-access-reviews]
  A -->|decision, scope or condition| R
  R --> C
  C -->|user action| API[Resource API]
  API -->|authorizes again| C
```

1. The UI asks about an **operation**, not a raw policy tuple.
2. The backend answers with the same authorization table that enforces requests.
3. Identity, SSO groups, roles and `/whoami` are diagnostics only. They never
   authorize a control.
4. A `denied` control is hidden. A failed review is not permission denial.
5. The real write is always authorized again by the backend.

## Terms

| Term         | Meaning                                                                                                      |
| ------------ | ------------------------------------------------------------------------------------------------------------ |
| Identity     | The authenticated subject and its diagnostic sign-in metadata.                                               |
| Operation    | A generated operation ID such as `createInstance` or `deleteBackup`.                                         |
| Review item  | One operation plus the parameters that identify its scope or object.                                         |
| Decision     | `allowed`, `denied`, `conditional` or `error` for a fully bound item.                                        |
| Scope        | `all`, `some` or `none` when a keyed parameter is intentionally left out.                                    |
| Condition    | A field-scoped grant still required by a partially allowed form operation.                                   |
| Revision     | An opaque value identifying the effective authorization snapshot. It supports equality checks, not ordering. |
| Review batch | The questions asked in one task, sent together.                                                              |
| HTTP chunk   | One API request inside a review batch, bounded to 256 items and answered on its own.                         |

## Review lifecycle

Three pieces, each with one job. Consumers do not call `/self-access-reviews`
directly.

| Piece                   | Owns                                                                           |
| ----------------------- | ------------------------------------------------------------------------------ |
| Review client (batcher) | Collecting the questions of one task into chunks and validating each response. |
| TanStack Query          | Keeping `{answer, revision, askedAt}`, deduplication, retries and collection.  |
| Review revalidation     | Reconciles current state with one `needsReview` predicate.                     |

UI consumers import the operation hooks from
`hooks/api/self-access-reviews`. The folder's public barrel is the boundary;
batching, parsing, retry clocks, revalidation and the review transport are
implementation details. `App` starts the complete runtime once through
`startAuthorizationRuntime`.

`api/session-token` is read-only from the consumer's point of view: it exposes
the current credential, lifecycle snapshots and subscriptions, refresh
operations, and renewal. Session mutation belongs to
`api/session-token-lifecycle` and is used only by the authentication owner and
the SSO callback.

```mermaid
flowchart LR
  Q[Page and row questions] --> RQ[TanStack Query]
  RQ --> B[Batcher: one task]
  B --> H1[HTTP chunk 1]
  B --> H2[HTTP chunk 2]
  H1 -->|answers + revision| RQ
  H2 -->|answers + revision| RQ
  H1 --> S[Revision source]
  H2 --> S
  S --> RV[Review revalidation]
  RV -->|invalidate stale answers| RQ
```

**An answer holds for the revision it carries.** The server answers every item
of a response, and its `revision`, from one policy snapshot, so each answer is
kept as `{answer, revision, askedAt}`. `askedAt` is a monotonic local clock
value from the start of the request. An answer is current while its revision
equals the current revision and its `askedAt` is not older than the latest
forced refresh. Revisions are compared, never ordered.
Chunks are independent: each is answered, possibly by another replica, with its
own revision, and one chunk never waits for or holds back another.

The transport is untrusted at runtime, and read as a tolerant reader. Responses
are parsed through schemas typed against the generated OpenAPI shapes before an
answer reaches the cache or its revision reaches the source. A field a newer
server adds is dropped, so a rolling upgrade never breaks a client built before
it; a known field with a wrong value, or on the wrong kind of answer, fails that
answer alone, never the answers beside it. The review answer and the structured
`403` share the cause schemas in `utils/authorization-schemas`. A request that does not answer within a
bounded time fails, and a `429` waits at least for `Retry-After` and is retried
once.

## Revision and revalidation

The revision source holds one value: the current revision of the signed-in
subject. Ordinary response headers, review responses and the
`/authorization/revision` snapshot publish into it. A missing header, `{}` or
`304` is "no news". Every producer publishes with the source version from when
its request left. The compare-and-set counter is `revisionVersion`, which
changes only when the revision value changes. A `403` or an ordinary
invalidation is an event, not a new revision. A response that started before the
revision changed is ignored as revision input, while its answers still carry
their own revision and can be reconciled when TanStack Query stores them.

The review revalidation is level-triggered: revision signals, `403`, the
periodic refresh and QueryCache updates all call the same reconciliation. It
does not maintain a second state machine for in-flight answers.

- A revision change asks again every answer held for another revision, at most
  once per five seconds per tab. Learning the first revision is not a change.
- A first `403` asks every answer again at once, whatever the five-second limit.
  A repeated 403 with the same `method + URL + revision` is deduplicated.
  Revision does not cover everything a decision depends on: presets can change
  while the effective rules, and therefore the revision, stay the same.
- Every thirty seconds in a visible tab the review revalidation forces every
  answer to refresh: presets and namespaces can change without changing the
  revision, and failed answers get another chance. This deadline is fixed:
  responses carrying the revision do not postpone it.
- Revision sync asks `/authorization/revision` only after thirty seconds without
  a revision-bearing response. Ordinary traffic already reports the revision, so
  an active tab rarely needs the snapshot. The snapshot only publishes the
  revision; it does not force a refresh.
- A hidden tab records that a revalidation is due and runs it once when visible;
  a refresh whose deadline passed while hidden runs once on return.
- A forced refresh cancels an in-flight review and starts a request after the
  force. A normal revision reconciliation does not cancel it; when the result
  lands, its `{revision, askedAt}` makes it eligible or current.
- An answer that comes back stale again waits for the next round, so replicas
  that disagree cost at most one round per five seconds, never a loop.
- `InvalidRequest` is permanent and never retried. `NotImplemented` is asked
  again only after the server's authorization revision changes.

The result of a `fresh`/`ensureFresh` call is never shared with a request that
started before it: that query is cancelled, and the accepted result must have
`askedAt` at or after the call.

Open identity diagnostics (`/whoami`) are refetched by the same rounds.

```mermaid
sequenceDiagram
  participant UI
  participant Query as TanStack Query
  participant Rev as Revalidation
  participant API

  UI->>Query: answer X (revision A), shown
  API-->>Rev: header B
  Rev->>Query: invalidate answers not held for B
  Query->>API: ask X again
  Note over UI,Query: X stays in effect while it is revalidated
  API-->>Query: answer X' (revision B)
  Query-->>UI: X'
```

### A -> B -> A

One revision means one set of effective rules. Answers kept for A are correct
again once the current revision is A again, and an answer for B that lands
after that is stale and asked again in the next round. Nothing records the
sequence.

## Stale answers

A stale answer stays in effect, shown and usable, while it is revalidated, and
after a revalidation fails, with the page-level notice. The server enforces
every request, so a stale answer can only offer a control that then answers
`403`, which triggers a revalidation at once. Entering a multi-step flow asks
the server again instead of using a kept answer (`useFreshSelfAccessReview`).
Only a question with no answer yet is pending; a pending control is never
enabled.

## Ending a session

- Answers are keyed by the authorization session (issuer, subject and groups).
  When it changes, the answers of the previous session are removed, and a
  response to a request of the previous session is discarded together with its
  revision. That check runs once, where a response is published.
- A credential rotation is not a session change when issuer, subject and groups
  are unchanged; kept answers stay.
- Every other cached query is removed when the session changes too: it was read
  with the previous identity's access. Queries are removed, not reset, so a
  logout never refetches without a token.
- Async credential work uses the session-lifecycle fence of the session token
  module. A token refresh or SSO exchange commits only into the lifecycle that
  started it. Logout aborts and drains an internal refresh before revoking the
  rotated cookie; a late SSO exchange is allowed to finish, but cannot restore a
  cleared session. API responses and revision snapshots publish only for the
  lifecycle in which their request started.
- This client-side fence prevents stale writes in one tab. Revoking a refresh
  that is rotated concurrently by another tab still depends on the server's
  refresh-token revocation semantics.

## UI behavior

- Scope questions are asked before per-object questions when `scope: some`.
  Review answers expose `decision` and `scope` as separate kinds; a scope is
  never converted into a single-object permission verdict.
- List surfaces use one review per namespace. `all` and `some` enable the list;
  the backend still filters its items for `some`, so the UI never reimplements
  object matching. Create and route questions bind every available param.
- `createInstance` namespace scopes also expose `create.mode`. `full` and
  `presetOnly` enable their respective flows even when the ordinary scope is
  `none`; `none` disables every create flow. Consumers must preserve this
  operation-specific metadata.
- Reads go through `useReviewedQuery`: the resource is fetched and rendered only
  once its review makes it available, or failed. A pending or denied review
  renders no data, cached or not.
- Pending controls are never enabled. A stale answer is not pending: while it
  is revalidated, `useOperationReview` keeps acting on it (`isAllowed`,
  `canOpenForm`) and reports `isRevalidating`. The facade exposes `ensureFresh`;
  adopting it before each multi-step flow is a rollout requirement, not an
  already-completed behavior.
- Denied controls are hidden.
- A failed review does not trigger the no-access page. A read still proceeds,
  since its endpoint remains the enforcement and filtering point: a namespace
  whose list review failed is still fetched. A write control fails closed.
- A page whose reviews deny the whole list shows one no-access message instead
  of an empty state; a page with failed reviews warns and shows what it read.
- `conditional` is form availability, not permission to execute an immediate
  mutation. A fully bound action uses a strict `allowed` decision; a form may
  open for `conditional`. Mapping review conditions to field constraints is a
  rollout follow-up.
- Restore and clone launch gates review one server operation instead of
  composing policy tuples in the UI. A restore binds its target and source;
  a clone with no target name uses `scope`, then the server enforces the exact
  submitted body.
- Backup import reviews the complete namespace flow in one logical batch, then
  binds `storage` before enabling a scan. UI namespace discovery never derives
  grants from raw policy tuples.
- A review that leaves a param of the operation's object unbound, such as a
  list or a create with no name, is answered with a scope, never a decision.
  Gates on such a review read `isOperationReviewAvailable`; `isAllowed` is
  only for an immediate action on a fully bound object.
- Item errors stay advisory. `InvalidRequest` is permanent; `NotImplemented`
  waits for a revision change; transient review errors are attempted a bounded
  number of times while the observer is active. They never become permission
  denial.
- Structured `403` responses explain failed operations after the backend
  enforcement point.
- Backup actions bind the rendered operation: delete reviews name the exact
  backup, instance and storage; create opens a form from a `createBackup`
  review; schedule/PITR flows use `updateInstance`, with strict permission for
  immediate mutations and form availability for edit dialogs.
- Structured `403` causes with a matching form path become field errors. The
  remaining causes are rendered once at form or dialog level. Dialogs and the
  instance wizard share `useServerFieldErrors`: a field error survives full-form
  revalidation (the wizard revalidates on every step change) until the field is
  edited, the form is submitted again or another `403` replaces it.
- A partially malformed structured response keeps valid causes and adds a
  generic warning instead of silently presenting incomplete access details.
- A form that owns a structured `403` suppresses the global duplicate toast;
  unrelated mutations keep the standard error notification.
- Field errors focus and scroll to the first affected control.

## Metadata

- Owner: UI
- Last updated: 2026-12-17
