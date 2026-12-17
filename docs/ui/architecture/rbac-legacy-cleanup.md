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
outside tests and the hook itself. This cleanup removes 13 of them:

- 13 in disabled, unreferenced or orphaned legacy surfaces are removed.
- 2 form one orphaned but directly routable namespace/operator-upgrade flow.
  That flow has no v2 API operation contract, so it needs a product/API
  decision rather than an approximate operation-review migration.
- None of the 15 have a direct v2 `operationId` equivalent.

The absence of an operation ID is intentional. RBAC reviews must not guess a
different resource or operation that happens to look similar.

## Removed in this change

This cleanup deletes:

- disabled component inventory and log streaming pages plus their API hooks;
- the unrendered legacy overview details/resources cards;
- disabled load-balancer, pod-scheduling and split-horizon settings pages;
- the unused namespace operator column and the associated lazy-route exports.

The active affinity form primitives are moved into the database-form
pod-scheduling area before the old settings subtree is deleted.

## Remaining inventory

### Namespace and operator upgrade

| Consumer                                                                                | Reachability                                                                      | Legacy RBAC/resource      | v2 equivalent                                      | Disposition                                                                                                               |
| --------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- | ------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `ui/apps/everest/src/pages/settings/namespaces/namespace-details/namespace-details.tsx` | Direct route `/settings/namespaces/:namespace`; no current navigation entry       | `database-engines` update | None                                               | Product decision: remove the orphaned route and legacy operator-upgrade flow, or define a v2 operator lifecycle API first |
| `ui/apps/everest/src/hooks/api/db-cluster/useDbCluster.ts`                              | Used only by the old namespace upgrade dialogs through the v1 conflict-retry hook | `database-clusters` read  | None; `getInstance` is not an equivalent operation | Delete with the legacy namespace operator UI, unless the v2 operator API is added                                         |

The namespace list remains a live v2 screen and must stay. The audit only
targets the direct detail route and its old `DatabaseCluster` mutation path.

## Removal boundary

After the final disposition decision, remove the following production
boundaries:

- `ui/apps/everest/src/hooks/rbac/`
- `ui/apps/everest/src/utils/rbac.ts`
- `ui/apps/everest/src/api/policies.ts`
- `ui/apps/everest/src/api/__mocks__/policies.ts`
- `ui/apps/everest/src/hooks/api/policies/`
- `ui/apps/everest/src/static/model.conf`
- `ui/apps/everest/src/authorizer/`
- the `initializeAuthorizerFetchLoop` and `stopAuthorizerFetchLoop` lifecycle
  in the auth provider
- the `casbin.js` dependency and obsolete package-manager overrides
- the namespace operator-upgrade route and legacy `database-engines` /
  `database-clusters` subtree if no v2 contract is approved

Keep the current namespace list and its v2 `listNamespaces` review path.

## Follow-up PRs

1. **Resolve namespace operator upgrades.**
   Product decision:

   - remove the orphaned direct route and legacy v1 upgrade UI, or
   - define v2 operator/engine lifecycle operations and migrate the flow.

2. **Remove the browser authorizer.**
   After the previous consumers are gone, remove Casbin.js, `permissions`
   polling, the model, the observable and auth-provider lifecycle wiring.

3. **Remove the `/permissions` API.**
   After the UI poller and all external clients are gone, remove the OpenAPI
   operation and backend handler chain, then regenerate clients.

4. **Guard against regression.**
   Add a repository check or lint rule that rejects production UI imports from
   `hooks/rbac`, `utils/rbac` and `api/policies` once they are removed.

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

After this change, it must return only the two namespace/operator-upgrade
consumers. The final removal criterion is an empty result plus removal of
the `/permissions` fetch, Casbin runtime, policy model and auth-provider
polling loop.
