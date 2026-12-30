# Fixtures of the conversion

`../../../testdata` has the objects of a real v1 1.17.1 installation, which the tests convert as exported. The files here are the rest of the input.

## Providers

`provider-<engine>.yaml` is the Provider each provider's chart installs, built from `charts/<chart>/generated/provider-spec.yaml` at the provider's latest release, without the UI schemas, which the conversion doesn't read (`yq 'del(.. | select(tag=="!!map") | .uiSchema)'`). `metadata.name` is the chart's default `provider.name`, except in `provider-pg.yaml`, which carries the bare `percona-postgresql` that the provider's Provider is named after the rename (openeverest/provider-percona-postgresql#188), instead of v0.8.0's `provider-percona-postgresql`.

| File | Repository | Release | Commit |
|---|---|---|---|
| `provider-pxc.yaml` | openeverest/provider-percona-xtradb-cluster | v0.6.0 | a5301ac |
| `provider-psmdb.yaml` | openeverest/provider-percona-server-mongodb | v0.8.0, pending: built from the head of openeverest/provider-percona-server-mongodb#222 until the release exists, with `spec.release.version` set to 0.8.0 | aeb8fd0 |
| `provider-pg.yaml` | openeverest/provider-percona-postgresql | v0.8.0 | 82d74d2 |

`adoption_test.go` renders Instances into Percona custom resources the way those releases' `Sync` does, and `internal/v1tov2/providers/minimums.go`, `resource_rules.go` and `scheduling.go` carry the providers' admission rules, minimums, resource rules and scheduling defaults by release, which the conversion (`psmdb_admission.go`, `resource_rules.go`, `component.go`) and assess read. Refresh them together. The affinity is rendered by the release the Provider names, so a test that sets `spec.release.version` renders that release's: before PSMDB 0.8.0 and PXC 0.7.0, a component without a scheduling policy gets the operator's required anti-affinity (none for mongos and the PXC proxies), and from them a preferred anti-affinity, which is why the conversion writes the operator's out for those releases.

## Hand-written clusters

These are written by hand, the way v1 1.17 renders such a DatabaseCluster into its custom resource, for what the real installation doesn't cover:

- `dc-pxc-proxysql.yaml`, `cr-pxc-proxysql.yaml`: PXC 8.0 with ProxySQL, three nodes, a storage class, a custom users Secret, custom certificate Secrets, and a load balancer.
- `dc-psmdb-sharded.yaml`, `cr-psmdb-sharded.yaml`: MongoDB 8.0 sharded in two shards, with a config server, mongos behind a load balancer, and a custom users Secret.
- `dc-pg-tuned.yaml`, `cr-pg-tuned.yaml`: PostgreSQL 16 with Patroni parameters YAML reads as other types unless quoted (`on`, `off`), PgBouncer settings, and a load balancer.
- `lbc-internal-lb.yaml`: the LoadBalancerConfig the three load balancers use, with a template v1 renders for each cluster.
- `psp-<name>.yaml`: the PodSchedulingPolicy of each cluster.
