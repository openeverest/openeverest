# Fixtures of OpenEverest v1's RBAC policy

- `v1-model.conf`: v1's Casbin model, `data/rbac/model.conf` on the v1.x branch, which v2 kept as it is. The tests run v1's enforcer, Casbin, with it.
- `v1-policy-1-good.csv`: `pkg/rbac/testdata/policy-1-good.csv` on the v1.x branch, the valid policy of v1's own tests.
- `v1-policy-docs.csv`: the examples of v1's RBAC documentation, adapted as its header says.
- `v1-policy-edge.csv`: hand-written rules a v1 policy may hold that the documentation doesn't show.
- `v2/<policy>.csv` and `v2/<policy>.notes.txt`: what each policy becomes in v2, and the notes on it. `TestTranslatePolicyGolden` checks them; after a deliberate change, rewrite them with `go test ./internal/v1tov2/convert/platform -run TestTranslatePolicyGolden -update-golden` and review the diff.

The Secrets and the other ConfigMaps are hand-written in the tests, with values that are no real credentials.
