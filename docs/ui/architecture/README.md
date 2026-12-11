# UI Architecture (High Level)

This section captures the high-level UI architecture and serves as the single
entry point for navigating core architecture documents.

Goal: speed up onboarding, align architectural understanding, and reduce
dependence on tribal knowledge.

## Table of Contents

1. [UI Monorepo Overview](./ui-monorepo-overview.md)
2. [Everest App Overview](./everest-app-overview.md)
3. [Plugins Architecture](./plugins-architecture.md)
4. [UI Generator](./ui-generator/README.md)
5. [RBAC in the Everest UI](./rbac.md)

## How to Use This Section

1. Start with [UI Monorepo Overview](./ui-monorepo-overview.md) to understand apps/packages/tooling boundaries.
2. Continue with [Everest App Overview](./everest-app-overview.md) to see composition root, routing, and major subsystems.
3. Open [Plugins Architecture](./plugins-architecture.md) as a standalone integration contract document.
4. Dive into [UI Generator](./ui-generator/README.md) for the schema-driven form engine (pipeline stages and the full schema reference).
5. Read [RBAC in the Everest UI](./rbac.md) for the host-side authorization
   review contract, caching and revalidation lifecycle.

## Maintenance Principles

1. Keep documents in this section high-level; avoid function-level internals.
2. Reuse deep subsystem docs instead of duplicating them
3. Mermaid diagrams are the canonical source of truth.

## Metadata

- Owner: UI
- Last updated: 2026-12-12
