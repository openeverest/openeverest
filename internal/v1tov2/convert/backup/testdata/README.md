# Fixtures of the backup conversion

v1 BackupStorages, written after the v1 1.17.1 BackupStorage CRD and controller in the shape `kubectl get -o yaml` exports, since the exported 1.17.1 installation in `internal/v1tov2/testdata` had none:

- `bs-aws.yaml`: Amazon S3 without an endpoint, as v1's UI creates it.
- `bs-minio.yaml`: MinIO with a custom endpoint, path-style URLs and a description.
- `bs-ceph-insecure.yaml`: Ceph RGW without TLS verification, with a credentials Secret not named after the storage, so not created by v1's API.
- `bs-azure.yaml`: Azure Blob Storage, which v2 doesn't support.

The BackupClasses of the v2 providers, copied unchanged from their charts' `generated/backupclasses/` at the releases stamped for OpenEverest 2.0.0-alpha.2:

- `backupclass-pxc.yaml`: provider-percona-xtradb-cluster v0.6.0.
- `backupclass-psmdb.yaml`: provider-percona-server-mongodb v0.7.0. The tests remove its PITR parameters schema to cover the releases before it, which declare none.
- `backupclass-pg.yaml`: provider-percona-postgresql v0.8.0, with `providerRef` set to `percona-postgresql`, the name its Provider has after the rename (openeverest/provider-percona-postgresql#188).

The tests read the DatabaseClusters of `internal/v1tov2/testdata`, which have no backup schedules and PITR off, and change copies of them and of these objects to cover other configurations, so keep the files as they are.
