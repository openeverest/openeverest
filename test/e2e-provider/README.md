# Core e2e test provider

This provider gives release tests a lightweight Instance and real
ProviderManaged backup/restore operations without booting a database. It
creates a ready `pause` pod, writes a small payload to the configured S3
BackupStorage, reads that payload for Backup restores, and honors the Backup
deletion policy when cleaning up.

Build and install it into a running test cluster with:

```sh
make deploy-e2e-test-provider
```

The provider image is built from this checkout's binary using a minimal image
context, since the repository Docker ignore rules exclude `test/`. Its shipped
BackupClass must stay in sync between `main.go` and `manifest.yaml`. The
release suite uses the provider for core backup, restore, preset, and schedule
configuration coverage; the PXC provider remains installed for the PITR
golden path.
