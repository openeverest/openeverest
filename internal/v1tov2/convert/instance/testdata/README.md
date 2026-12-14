# Fixtures of the conversion

`../../../testdata` has the objects of a real v1 1.17.1 installation, which the tests convert as exported. The files here are the rest of the input.

## Providers

`provider-<engine>.yaml` is the Provider each provider's chart installs, built from `charts/<chart>/generated/provider-spec.yaml` on the provider's `main` branch, without the UI schemas, which the conversion doesn't read:

| File | Repository | Commit |
|---|---|---|
| `provider-pxc.yaml` | openeverest/provider-percona-xtradb-cluster | 9bbfb2d |
| `provider-psmdb.yaml` | openeverest/provider-percona-server-mongodb | 9b69ef1 |
| `provider-pg.yaml` | openeverest/provider-percona-postgresql | 9076ed9 |

`adoption_test.go` renders Instances into Percona custom resources the way those commits' `Sync` does. Refresh both together.

The exported PostgreSQL cluster runs 17.11.1-3, which that catalog doesn't have yet (openeverest/provider-percona-postgresql#135): the tests add it.

## Hand-written clusters

These are written by hand, the way v1 1.17 renders such a DatabaseCluster into its custom resource, for what the real installation doesn't cover:

- `dc-pxc-proxysql.yaml`, `cr-pxc-proxysql.yaml`: PXC 8.0 with ProxySQL, three nodes, a storage class, a custom users Secret, custom certificate Secrets, and a load balancer.
- `dc-psmdb-sharded.yaml`, `cr-psmdb-sharded.yaml`: MongoDB 8.0 sharded in two shards, with a config server, mongos behind a load balancer, and a custom users Secret.
- `dc-pg-tuned.yaml`, `cr-pg-tuned.yaml`: PostgreSQL 16 with Patroni parameters YAML reads as other types unless quoted (`on`, `off`), PgBouncer settings, and a load balancer.
- `lbc-internal-lb.yaml`: the LoadBalancerConfig the three load balancers use, with a template v1 renders for each cluster.
- `psp-<name>.yaml`: the PodSchedulingPolicy of each cluster.
