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
| Review batch | The questions collected by one scheduler run.                                                                |
| HTTP chunk   | One API request inside a review batch, bounded to 256 items and 4 `expand` items.                            |

## Review lifecycle

The review client owns deduplication, batching, cache invalidation and retries.
Consumers do not call `/self-access-reviews` directly.

```mermaid
flowchart LR
  Q[Page and row questions] --> D[Deduplicate and queue]
  D --> L[One logical review batch]
  L --> H1[HTTP chunk 1]
  L --> H2[HTTP chunk 2]
  H1 --> V[Validate the whole logical result]
  H2 --> V
  V --> P{Still current?}
  P -- yes --> C[Publish and cache]
  P -- no --> R[One trailing recheck]
```

A cache entry is reusable while its revision remains current. An answer with no
revision can be used by the current subscriber, but is not persisted: without
a freshness marker the client cannot prove that it is still valid.

The transport is untrusted at runtime. Responses are parsed through schemas
typed against the generated OpenAPI shapes before a value is cached or
published. This includes nested permission requirements, conditions, review
errors and create-name patterns.

## Triggering a recheck

The host owns one authorization revision source. Its transport is currently a
temporary `/clusters/{cluster}/events?watch=true` SSE adapter; a dedicated
authorization snapshot/watch API can replace that adapter without changing the
review client. Native `EventSource` cannot attach the in-memory bearer token,
so the adapter uses `fetch`. The stream's initial revision and later `authz`
events are converted to opaque source snapshots.

The source has one internal consumer and publishes three semantic states:
`known` with an opaque revision, `unknown` when freshness cannot be proved, and
`invalidation` for a signal such as `403`. Moving from known to unknown clears
persistent freshness but is not treated as a new revision. Subscriber errors
are reported separately and cannot turn the producer's successful API response
into a failure.

The review client also supports revision headers on ordinary responses, `403`,
browser focus and reconnect. While a logical batch is active, these signals set
one `dirty` flag. They do not start parallel review requests.

```mermaid
flowchart LR
  S[Cluster SSE transport] --> H[Temporary host adapter]
  A[Ordinary API response] --> H
  H -->|typed snapshot| B[Authorization revision source]
  B --> R[Review scheduler]
```

When the stream is unavailable, the host polls `/whoami` only for
`Everest-Authz-Revision`. It does not rerun self-access reviews unless the
revision changed. Polling uses capped reconnect backoff, one in-flight stream
and at most one snapshot check per 30 seconds. Opening or reconnecting the
transport waits until the browser is visible and online; an already-open
stream continues receiving revision snapshots while hidden, but review
revalidation is deferred.

Revision notifications received while the tab is hidden are coalesced. The
review client receives the latest source version when the tab becomes visible
and performs one logical recheck. The UI hook exposes that revalidation through
a semantic state: an authoritative `answer`, or a `previousAnswer` in
`revalidating`, never an authoritative `answer` containing stale data.

```mermaid
sequenceDiagram
  participant UI
  participant Scheduler
  participant API

  UI->>Scheduler: start review R1
  Scheduler->>API: execute logical batch R1
  UI->>Scheduler: revision change / 403 / focus / reconnect
  Scheduler->>Scheduler: dirty = true
  UI->>Scheduler: more signals
  Scheduler->>Scheduler: dirty remains true
  API-->>Scheduler: R1 completes
  Scheduler->>Scheduler: discard any stale R1 result
  Scheduler->>API: one coalesced trailing review R2
```

### Why the scheduler discards an in-flight result

Suppose R1 is computed from revision A, then another response reports revision B.
When R1 returns A, the UI already knows about B, so R1 is not published or
cached. R2 checks the authorization state again.

Revisions are opaque: the client can test equality, but it cannot decide from
the strings that B is newer than A.

### A -> B -> A

If the observed revision changes from A to B and then back to A, R1's A result
technically matches the latest observed revision. The scheduler still runs one
trailing R2 because the `dirty` flag records the intervening change. Treating
the opaque sequence as ordering would be incorrect and would reintroduce races
across converging replicas.

Repeated signals are coalesced into one R2. If convergence remains unstable,
trailing checks use bounded backoff from 1 to 30 seconds. A `429` always waits
at least for `Retry-After`.

## Leaving a page or ending a session

- Navigating away does not cancel a shared HTTP request immediately. A returned
  revision-aware result may still serve another subscriber.
- If a logical batch is already active, it completes its coalesced lifecycle
  check. The page does not create a second page-owned request when it unmounts.
- A credential rotation is not a session change when issuer, subject and groups
  are unchanged. The current stream and review work remain valid until the
  server's token expiry or an actual authorization revision change.
- Logout, login, or an issuer/subject/group change is different: active work is
  aborted, old promises are rejected, and all session cache is cleared. Answers
  from the previous session are never reused. The stream adapter also
  reconnects without replacing its session subscription, while
  credential-only rotation does not restart it.

## UI behavior

- Scope questions are asked before per-object questions when `scope: some`.
- Pending controls are never enabled.
- Denied controls are hidden.
- A failed review does not trigger the no-access page.
- Review errors stay advisory; structured `403` responses explain failed
  operations after the backend enforcement point.
- Form conditions are applied as field overrides, outside UI Generator render
  internals.

## Metadata

- Owner: UI
- Last updated: 2026-12-15
