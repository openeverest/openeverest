# Fixtures of an OpenEverest v1 installation

Objects of an OpenEverest v1 1.17.1 installation on k3d, with a PXC 8.4, a PSMDB 7.0 and a PostgreSQL 17 cluster in the `everest` DB namespace:

- `dc-<engine>.yaml`: the DatabaseClusters, as `kubectl get -o yaml` exports them.
- `cr-<engine>.yaml`: the Percona custom resources v1 rendered them into, exported the same way.
- `csv-<engine>.yaml`: the ClusterServiceVersions of the operators v1 1.17.1 installs (PXC 1.20.0, PSMDB 1.23.1, PostgreSQL 3.1.0), cut down to their metadata, version and phase.

Tests change copies of these objects to cover other configurations, so keep the files as exported.
