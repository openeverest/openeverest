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

The projected head after #3959 still has 15 production consumers of
`hooks/rbac` outside tests and the hook itself:

- 13 are in disabled, unreferenced or orphaned legacy surfaces and are removal
  candidates.
- 2 form one orphaned but directly routable namespace/operator-upgrade flow.
  That flow has no v2 API operation contract, so it needs a product/API
  decision rather than an approximate operation-review migration.
- 0 of the 15 have a direct v2 `operationId` equivalent.

The absence of an operation ID is intentional. RBAC reviews must not guess a
different resource or operation that happens to look similar.

## Inventory

### Namespace and operator upgrade

| Consumer                                                                                | Reachability                                                                      | Legacy RBAC/resource      | v2 equivalent                                      | Disposition                                                                                                               |
| --------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------- | ------------------------- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `ui/apps/everest/src/pages/settings/namespaces/namespace-details/namespace-details.tsx` | Direct route `/settings/namespaces/:namespace`; no current navigation entry       | `database-engines` update | None                                               | Product decision: remove the orphaned route and legacy operator-upgrade flow, or define a v2 operator lifecycle API first |
| `ui/apps/everest/src/pages/settings/namespaces/OperatorCell.tsx`                        | Its table column and related navigation are commented out                         | `database-engines` read   | None                                               | Delete with the legacy namespace operator UI                                                                              |
| `ui/apps/everest/src/hooks/api/db-cluster/useDbCluster.ts`                              | Used only by the old namespace upgrade dialogs through the v1 conflict-retry hook | `database-clusters` read  | None; `getInstance` is not an equivalent operation | Delete with the legacy namespace operator UI, unless the v2 operator API is added                                         |

The namespace list remains a live v2 screen and must stay. The audit only
targets its commented operator-upgrade projection, the direct detail route,
and the old `DatabaseCluster` mutation path.

### Disabled instance components and logs

| Consumer                                                                      | Reachability                                             | Legacy RBAC/resource     | v2 equivalent               | Disposition                                                                         |
| ----------------------------------------------------------------------------- | -------------------------------------------------------- | ------------------------ | --------------------------- | ----------------------------------------------------------------------------------- |
| `ui/apps/everest/src/hooks/api/db-cluster/useDbClusterComponents.ts`          | Used by the components page whose route is commented out | `database-clusters` read | No component-list operation | Delete with the disabled components page                                            |
| `ui/apps/everest/src/hooks/api/db-cluster/useDbClusterComponentLogsStream.ts` | Used by the logs page whose route is commented out       | `database-clusters` read | No component-log operation  | Delete with the disabled logs page, or restore only after a v2 logs contract exists |

These are not converted to `getInstance`: that would claim that permission to
read an instance also includes component inventory or log streaming.

### Replaced overview cards

| Consumer                                                                                                                               | Reachability                                                                                         | Legacy RBAC/resource           | v2 equivalent                                                                                | Disposition                      |
| -------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------- | ------------------------------ | -------------------------------------------------------------------------------------------- | -------------------------------- |
| `ui/apps/everest/src/pages/db-cluster-details/cluster-overview/old-cards/db-details/db-details.tsx`                                    | Not rendered by the current cluster overview; marked legacy and depends on a removed monitoring hook | `monitoring-instances` read    | No `monitoring-instances` API exists in v2; monitoring destinations are a different resource | Delete the old card subtree      |
| `ui/apps/everest/src/pages/db-cluster-details/cluster-overview/old-cards/db-details/advanced-configuration/advanced-configuration.tsx` | Child of the unrendered old details card                                                             | `pod-scheduling-policies` read | No settings-policy operation                                                                 | Delete with the old card subtree |

The current overview uses the schema-driven cards, `MonitoringCard` and
`BackupsDetails`. The old details card is not part of that tree.

### Disabled policy settings pages

All policy routes are commented out in `ui/apps/everest/src/router/router.tsx`.
The v2 OpenAPI has no operations for these legacy resources.

| Consumer                                                                                                                                | Legacy resource                                          | Disposition                                                                                       |
| --------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `ui/apps/everest/src/pages/settings/policies/load-balancer-configuration/configurations-list/configurations-list.tsx`                   | `load-balancer-configs` create                           | Delete with the disabled policy settings subtree                                                  |
| `ui/apps/everest/src/pages/settings/policies/load-balancer-configuration/load-balancer-config-detials/load-balancer-config-detials.tsx` | `load-balancer-configs` update                           | Delete with the disabled policy settings subtree                                                  |
| `ui/apps/everest/src/pages/settings/policies/load-balancer-configuration/load-balancer-row-actions/load-balancer-row-actions.tsx`       | `load-balancer-configs` delete                           | Delete with the disabled policy settings subtree                                                  |
| `ui/apps/everest/src/pages/settings/policies/pod-scheduling-policies/policies-list/policies-list.tsx`                                   | `pod-scheduling-policies` create                         | Delete the settings list; retain reusable form types where the current database form imports them |
| `ui/apps/everest/src/pages/settings/policies/pod-scheduling-policies/policies-list/policy-row-actions.tsx`                              | `pod-scheduling-policies` delete                         | Delete with the disabled policy settings list                                                     |
| `ui/apps/everest/src/pages/settings/policies/pod-scheduling-policies/policy-details/policy-details.tsx`                                 | `pod-scheduling-policies` update                         | Delete with the disabled policy details page                                                      |
| `ui/apps/everest/src/pages/settings/policies/split-horizon/row-actions.tsx`                                                             | `enginefeatures/split-horizon-dns-configs` update/delete | Delete with the disabled split-horizon settings page                                              |
| `ui/apps/everest/src/pages/settings/policies/split-horizon/split-horizon.tsx`                                                           | `enginefeatures/split-horizon-dns-configs` create        | Delete with the disabled split-horizon settings page                                              |

Do not map these checks to generic `ConfigMap` or `Instance` operations. The
old settings APIs have different resources and lifecycle semantics; a guessed
mapping would silently broaden or narrow access.

## Removal boundary

After the final disposition decision, the removal PR should remove the
following production boundaries as one coherent cleanup:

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
- the disabled components/logs pages and their old `db-cluster` hooks
- the unrendered `old-cards/db-details` subtree
- the disabled policy settings pages
- the namespace operator-upgrade route and legacy `database-engines` /
  `database-clusters` subtree if no v2 contract is approved

Keep the current namespace list and its v2 `listNamespaces` review path.

### Reusable code that must not be deleted blindly

The current database form imports affinity field definitions from the old
pod-scheduling settings subtree. Before deleting that subtree, move the
reused form concerns into the current database-form/policy component area and
update their imports. Removing the entire folder in one pass would break an
active v2 form.

## Follow-up PRs

1. **Remove disabled legacy detail surfaces.**
   Delete the disabled components/logs routes, unrendered old details cards and
   their hooks. No v2 operation contract is required.

2. **Remove disabled legacy policy settings.**
   Delete load-balancer, pod-scheduling and split-horizon settings routes.
   First move the affinity form primitives that the active database form
   still imports.

3. **Resolve namespace operator upgrades.**
   Product decision:

   - remove the orphaned direct route and legacy v1 upgrade UI, or
   - define v2 operator/engine lifecycle operations and migrate the flow.

4. **Remove the browser authorizer.**
   After the previous consumers are gone, remove Casbin.js, `permissions`
   polling, the model, the observable and auth-provider lifecycle wiring.

5. **Guard against regression.**
   Add a repository check or lint rule that rejects production UI imports from
   `hooks/rbac`, `utils/rbac` and `api/policies` once they are removed.

## Verification query

This reproduces the 15-consumer inventory against the audited base:

```sh
git grep -lE "from ['\"]hooks/rbac|from ['\"].*hooks/rbac" \
  -- 'ui/apps/everest/src/**/*.ts' \
     'ui/apps/everest/src/**/*.tsx' \
     ':!ui/apps/everest/src/hooks/rbac/**' \
     ':!ui/apps/everest/src/**/*.test.ts' \
     ':!ui/apps/everest/src/**/*.test.tsx' \
     ':!ui/apps/everest/src/**/*.spec.tsx'
```

The final removal criterion is not just an empty result for this command.
The `/permissions` fetch, Casbin runtime, policy model and auth-provider
polling loop must also be absent.
