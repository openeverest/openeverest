# Fixtures of the backup conversion

v1 BackupStorages, written after the v1 1.17.1 BackupStorage CRD and controller in the shape `kubectl get -o yaml` exports, since the exported 1.17.1 installation in `internal/v1tov2/testdata` had none:

- `bs-aws.yaml`: Amazon S3 without an endpoint, as v1's UI creates it.
- `bs-minio.yaml`: MinIO with a custom endpoint, path-style URLs and a description.
- `bs-ceph-insecure.yaml`: Ceph RGW without TLS verification, with a credentials Secret not named after the storage, so not created by v1's API.
- `bs-azure.yaml`: Azure Blob Storage, which v2 doesn't support.

The BackupClasses of the v2 providers, copied unchanged from their charts' `generated/backupclasses/`:

- `backupclass-pxc.yaml`: provider-percona-xtradb-cluster `main` at 9bbfb2d.
- `backupclass-psmdb.yaml`: provider-percona-server-mongodb `main` at 9b69ef1.
- `backupclass-psmdb-0.6.1.yaml`: provider-percona-server-mongodb v0.6.1, which declares no PITR parameters.
- `backupclass-pg.yaml`: provider-percona-postgresql `main` at 9076ed9.

The tests read the DatabaseClusters of `internal/v1tov2/testdata`, which have no backup schedules and PITR off, and change copies of them and of these objects to cover other configurations, so keep the files as they are.
