# RBAC in the Everest UI

How the host UI decides what to show. The backend enforces every request; the
UI only asks the backend what the caller may do and renders the answer.
Contract: spec 013 §4.10 in `openeverest/specs`.

## Principles

| #   | Rule                                                                                      |
| --- | ----------------------------------------------------------------------------------------- |
| 1   | The UI asks about an **operation** (`deleteBackup`), never parses policy tuples.          |
| 2   | The backend answers from the same table it enforces with.                                 |
| 3   | `/whoami`, groups and roles are diagnostics. They never gate a control.                   |
| 4   | `denied` hides a control. A failed review is **unknown**, never denial.                   |
| 5   | A stale answer stays usable while it is revalidated: the backend still enforces the call. |
| 6   | Revisions are compared for equality only, never ordered.                                  |

## Architecture

```mermaid
flowchart LR
  P[Pages, menus, forms] --> H

  subgraph A["hooks/api/self-access-reviews (public barrel)"]
    H[Operation hooks] --> Q[("Query cache<br/>answer · revision · askedAt")]
    RV[Revalidation]
  end

  Q --> B["Batcher<br/>utils/self-access-reviews"]
  B -->|"≤ 256 items per chunk"| SR["POST /self-access-reviews"]
  SR -->|"answers + revision"| Q

  SR -->|revision| RS[Revision source]
  HDR["Everest-Authz-Revision<br/>on every response"] --> RS
  SN["GET /authorization/revision"] --> RS
  RS --> RV
  ST[Session token] -->|session change| RV
  RV -->|"ask stale answers again"| Q
```

| Module                                          | Owns                                                 | Who may import              |
| ----------------------------------------------- | ---------------------------------------------------- | --------------------------- |
| `hooks/api/self-access-reviews` (`index.ts`)    | Operation hooks, `startAuthorizationRuntime`         | Any UI code                 |
| `hooks/api/self-access-reviews/*` (internals)   | Query keys, revalidation, session cache reset        | The barrel only             |
| `utils/self-access-reviews`                     | Batching, response parsing, retry, timeout           | The hooks only              |
| `api/authorization-revision-source`, `-sync`    | The current revision, the snapshot fetch             | `api.ts`, revalidation      |
| `api/session-token`: reads                      | Credential, lifecycle, subscriptions, refresh, renew | Any UI code                 |
| `api/session-token`: `begin`, `commit`, `clear` | Starting and ending a session                        | Auth provider, SSO in `App` |

ESLint (`no-restricted-imports` in `apps/everest/.eslintrc.cjs`) enforces the
last column: deep imports of the review internals and session mutators outside
their owners fail lint. Tests are exempt. Review request types
(`OperationReviewRequest`) live in `api/self-access-reviews`.

## Asking: which hook

| Need                               | Hook                                         | Gate on                                      |
| ---------------------------------- | -------------------------------------------- | -------------------------------------------- |
| Action on one rendered object      | `useOperationReview` / `useOperationReviews` | `isAllowed`                                  |
| Open a form for one object         | same                                         | `canOpenForm` (`allowed` or `conditional`)   |
| List, or create without a name     | same                                         | `isOperationReviewAvailable` (`all`, `some`) |
| Instance create flow               | same                                         | `isOperationCreateAvailable` (`create.mode`) |
| One review per namespace           | `useNamespaceOperationReviews`               | `authorizedNamespaces`                       |
| Fetch a resource behind its review | `useReviewedQuery`                           | `data` stays `undefined` until available     |
| Check right before a save          | `useFreshSelfAccessReview`                   | the fresh answer                             |

**Decision or scope.** The server answers with a **decision** only when every
param of the operation's object is bound. An item that leaves one out (a list,
a create with no name) gets a **scope**: `all`, `some` or `none`. `isAllowed`
on a scope answer is always `false`.

## Freshness

Each answer is kept as `{answer, revision, askedAt}` and is current while its
revision equals the current revision.

```mermaid
sequenceDiagram
  participant UI
  participant Q as Query cache
  participant R as Revalidation
  participant API
  UI->>Q: answer X, held for revision A
  API-->>R: a response header says B
  R->>Q: answers not held for B are stale
  Note over UI,Q: X stays usable meanwhile
  Q->>API: ask X again
  API-->>Q: X', held for B
  Q-->>UI: X'
```

| Trigger                                | Action                                          | Limit                                   |
| -------------------------------------- | ----------------------------------------------- | --------------------------------------- |
| Revision changes (header or review)    | Ask answers held for another revision           | Once per 5 s per tab                    |
| First `403` from the core API          | Ask every answer at once, cancel in-flight ones | Same method + URL + revision is skipped |
| 30 s in a visible tab                  | Ask every answer (presets, namespaces)          | Fixed deadline; traffic doesn't move it |
| 30 s with no revision-bearing response | `GET /authorization/revision`                   | `ETag`, answered `304` when unchanged   |
| Tab becomes visible                    | Run the round that came due while hidden        | Once                                    |
| Save that names a Secret               | `useFreshSelfAccessReview`: a new request       | Never shares an older in-flight request |

## Problem situations

| Situation                                        | What happens                                                                                                            | Why it is safe                               |
| ------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------- | -------------------------------------------- |
| Replicas disagree, revision flips A ↔ B         | Each answer keeps its own revision; at most one round per 5 s                                                           | No convergence loop                          |
| `A → B → A`                                      | Answers held for A are current again                                                                                    | One revision is one set of rules             |
| Response left before a change, lands after it    | Its answers are stale; it does not set the current revision                                                             | `revisionVersion` compare-and-set            |
| Preset or namespace changes, revision does not   | Caught by the 30 s refresh or the next `403`                                                                            | The backend enforces meanwhile               |
| Plugin backend answers `403` without a revision  | No round: it says nothing about OpenEverest policy                                                                      | The proxy's own `plugins:use` denial has one |
| `NotImplemented` (older server, rolling upgrade) | Asked again only when the revision changes; one answered without a revision is held for the revision it was asked under | An upgrade changes the revision              |
| `InvalidRequest`                                 | Never asked again unchanged                                                                                             | No server version answers it                 |
| Item error, 5xx, timeout (15 s)                  | Two retries, then unknown with a page notice                                                                            | Unknown is not denied                        |
| `429`                                            | Wait `Retry-After` (about 1 s if missing), retry once                                                                   | Server limit: 16 per user per replica        |
| More than 256 questions                          | Several independent chunks                                                                                              | A chunk never waits for another              |

## Session

```mermaid
stateDiagram-v2
  [*] --> SignedIn: begin + commit
  SignedIn --> SignedIn: token rotation, same identity
  SignedIn --> NewIdentity: subject or groups change
  NewIdentity --> SignedIn: drop answers and cached queries
  SignedIn --> SignedOut: logout
  SignedOut --> [*]
```

| Case                                          | Result                                                         |
| --------------------------------------------- | -------------------------------------------------------------- |
| Issuer, subject or groups change              | Answers and every cached query removed; in-flight ones aborted |
| Response of the previous session lands        | Discarded together with its revision                           |
| Token rotated, same identity                  | Answers kept                                                   |
| Refresh or SSO exchange finishes after logout | Not committed: it belongs to an ended lifecycle                |
| Logout during a refresh                       | Refresh aborted and drained before the cookie is revoked       |

## Forms and `403`

| Rule                                                                                     |
| ---------------------------------------------------------------------------------------- |
| `conditional` opens a form; an immediate action needs `allowed`.                         |
| Structured `403` causes with a form path become field errors; the rest show once on top. |
| Field errors survive wizard step changes (`useServerFieldErrors`).                       |
| A form that shows its `403` suppresses the global toast.                                 |
| A partly malformed `403` keeps the valid causes and adds a generic warning.              |

## Plugin contributions

Descriptors returned by `plugins:read` are reviewed with an exact `usePlugin`
operation before their bundles are imported. Only a strict `allowed` answer
registers extension points. A previous registration may remain during
revalidation; a new session, denied or conditional answer, and a review error
remove it. The plugin proxy remains the final enforcement point.

## Not yet implemented

| Spec rule                                                     | Status                                |
| ------------------------------------------------------------- | ------------------------------------- |
| `ensureFresh` before every multi-step flow                    | Only the Secret check asks fresh      |
| `conditional` conditions applied as field overrides           | Not started                           |
| Empty action menus hidden, section-level no-access message    | Partly                                |
| Review params built from the object (`AuthzGen.reviewParams`) | Hand-built; they match the server now |

## Metadata

- Owner: UI
- Last updated: 2026-12-21
