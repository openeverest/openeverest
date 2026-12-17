# Legacy RBAC cleanup audit

## Snapshot

- Base: `openeverest/openeverest` `ui/rbac-remaining-consumers` at
  `f3fcd33e29088a701d8906888f8cead918feda5b`
- Audited on: 2026-12-17
- Scope: production UI consumers of `hooks/rbac`; the surrounding legacy
  API, route and component boundaries that keep those consumers alive

This is an audit, not a behavior change. Its purpose is to make the removal
PR after the RBAC consumer stack deterministic and prevent a split-brain
UI where active screens mix self-access reviews with browser-side Casbin.

## Result

The projected head after #3959 has 15 production consumers of `hooks/rbac`
outside tests and the hook itself. This cleanup removes all 15:

- 13 are in disabled, unreferenced or orphaned legacy surfaces.
- 2 form the direct but unnavigable namespace/operator-upgrade route. The
  route has no v2 operation contract and is removed rather than mapped to an
  unrelated API operation.
- None of the 15 have a direct v2 `operationId` equivalent.

The absence of an operation ID is intentional. RBAC reviews must not guess a
different resource or operation that happens to look similar.

## Removed in this change

This cleanup deletes:

- disabled component inventory and log streaming pages plus their API hooks;
- the unrendered legacy overview details/resources cards;
- disabled load-balancer, pod-scheduling and split-horizon settings pages;
- the unused namespace operator column and the associated lazy-route exports;
- the namespace/operator-upgrade route and its v1 database-engine /
  database-cluster client subtree;
- the browser-side Casbin authorizer, `/permissions` polling and auth
  lifecycle wiring;
- all remaining browser-side references to the legacy policy model.

The active affinity form primitives are moved into the database-form
pod-scheduling area before the old settings subtree is deleted.

The namespace list remains as a live v2 screen backed by `listNamespaces`.
There is no namespace detail/operator-upgrade route until a v2 product and
operation contract is designed.

The `GET /permissions` server operation remains until external consumers,
including `openeverest/mcp-server`, migrate to self-access reviews. Removing
the browser poller and authorizer is sufficient to eliminate UI split-brain
without breaking those clients.

## Verification query

Before this change, this reproduced the 15-consumer inventory:

```sh
git grep -lE "from ['\"]hooks/rbac|from ['\"].*hooks/rbac" \
  -- 'ui/apps/everest/src/**/*.ts' \
     'ui/apps/everest/src/**/*.tsx' \
     ':!ui/apps/everest/src/hooks/rbac/**' \
     ':!ui/apps/everest/src/**/*.test.ts' \
     ':!ui/apps/everest/src/**/*.test.tsx' \
     ':!ui/apps/everest/src/**/*.spec.tsx'
```

After this change, it returns no production UI consumers. The browser-side
`/permissions` fetch, Casbin runtime, policy model and auth-provider polling
loop are removed as well.

## Regression guard

A later guard should reject production UI imports from `hooks/rbac`,
`utils/rbac`, `api/policies`, and UI references to `/permissions`. Server and
external-client references remain outside that UI guard until their migration
is complete.
