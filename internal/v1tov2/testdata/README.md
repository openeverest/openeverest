# Fixtures of an OpenEverest v1 installation

Objects of an OpenEverest v1 1.17.1 installation on k3d, with a PXC 8.4, a PSMDB 7.0 and a PostgreSQL 17 cluster in the `everest` DB namespace:

- `dc-<engine>.yaml`: the DatabaseClusters, as `kubectl get -o yaml` exports them.
- `cr-<engine>.yaml`: the Percona custom resources v1 rendered them into, exported the same way.
- `csv-<engine>.yaml`: the ClusterServiceVersions of the operators v1 1.17.1 installs (PXC 1.20.0, PSMDB 1.23.1, PostgreSQL 3.1.0), cut down to their metadata, version and phase.

The installation had no backups or monitoring, so these objects are written after the v1 1.17.1 CRDs and controllers instead, in the shape `kubectl get -o yaml` exports:

- `backupstorage-s3.yaml`: an S3 BackupStorage, `mig-s3`.
- `monitoringconfig-pmm3.yaml`: a MonitoringConfig, `mig-pmm`, of a PMM 3 server. Its status has no `pmmServerVersion`, as on a real v1 1.17 installation: v1 looks for the PMM key under the keys of the databases' Secrets, not under the `apiKey` of the MonitoringConfig's credentials Secret, so it never reads the version of a server whose MonitoringConfig was created through its API or UI.
- `dbb-pxc.yaml`, `dbr-pxc.yaml`: a backup of the PXC cluster to `mig-s3`, and a restore of it, both succeeded.
- `dij-pg.yaml`: a data import into the PostgreSQL cluster, succeeded.

Tests change copies of these objects to cover other configurations, so keep the files as they are. `internal/v1tov2/v1test` serves them to tests from a fake cluster.
