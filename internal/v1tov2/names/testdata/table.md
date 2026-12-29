| v1 | v2 | Change | When | Why |
| --- | --- | --- | --- | --- |
| Namespace `everest-system` | Namespace `everest-system` | kept | always | v2 runs where v1 ran: the server's Service and Ingresses are there, and keep their addresses. |
| Helm release `everest-system/<release>` | Helm release `everest-system/everest-system` | not carried over; v1's deleted at switch | always | switch takes v1's release apart object by object, and installs v2's core chart as a release named after the namespace. |
| Deployment `everest-system/everest-server` | Deployment `everest-system/openeverest-server` | not carried over; v1's deleted at switch | always | v2's chart installs v2's server. |
| Deployment `everest-system/everest-operator` | Deployment `everest-system/openeverest-controller` | not carried over; v1's deleted at switch | always | v2's controller takes over from v1's operator. |
| Service `everest-system/everest` | Service `everest-system/everest` | kept | under v1's server.service.name | its cluster IP, node ports and load balancer stay, so clients and Ingresses keep reaching the server. |
| Secret `everest-system/everest-server-tls` | Secret `everest-system/everest-server-tls` | kept | when v1 serves HTTPS, under v1's server.tls.secret.name | the server keeps serving its certificate. |
| Secret `everest-system/everest-accounts` | Secret `everest-system/openeverest-accounts` | copied at switch; v1's deleted at finalize | always | the users and their passwords: each v1 hash keeps its salt, and is rehashed at the user's next login. |
| Secret `everest-system/everest-accounts` | Secret `everest-system/openeverest-initial-admin-password` | copied at switch; v1's deleted at finalize | while admin's password is the generated one | v1 keeps admin's generated password in plain text with the accounts; v2 keeps it apart until it is changed. |
| Secret `everest-system/everest-jwt` | Secret `everest-system/openeverest-jwt` | not carried over; v1's deleted at finalize | always | v2 signs sessions with a new key: every user logs in once more after switch. |
| Secret `everest-system/everest-blocklist` | Secret `everest-system/openeverest-session-blocklist` | not carried over; v1's deleted at finalize | always | it lists sessions of v1's key, which v2 doesn't accept anyway. |
| ConfigMap `everest-system/everest-rbac` | ConfigMap `everest-system/openeverest-rbac` | copied at switch; v1's deleted at finalize | always | the RBAC policy, translated to v2's resources. |
| ConfigMap `everest-system/everest-settings` | ConfigMap `everest-system/openeverest-settings` | copied at switch; v1's deleted at finalize | always | the settings: OIDC. |
| Label `app.kubernetes.io/managed-by=everest` on Namespace `<DB namespace>` | Label `openeverest.io/managed-namespace=true` on Namespace `<DB namespace>` | copied at switch; v1's deleted at finalize | on each DB namespace | v2 finds the namespaces it manages by its own label. |
| Secret `<DB namespace>/everest-secrets-<database>` | Secret `<DB namespace>/everest-secrets-<database>` | kept | for each database | the database users' credentials, which the provider keeps using. |
| DatabaseEngine `<DB namespace>/<engine>` | Provider `<engine>` | not carried over; v1's deleted at finalize | for each engine in use | the provider's chart installs a Provider for the engine, for the whole cluster. |
| Kind `DatabaseCluster.everest.percona.com` | Kind `Instance.core.openeverest.io` | converted at adopt; v1's deleted at finalize | for the databases | adopt makes an Instance of each database, under its name. |
| Kind `DatabaseClusterBackup.everest.percona.com` | Kind `Backup.backup.openeverest.io` | converted at adopt; v1's deleted at finalize | for the backups | adopt makes a Backup of each of the database's backups, under its name. |
| Kind `DatabaseClusterRestore.everest.percona.com` | - | not carried over; v1's deleted at finalize | for the restores | a restore is history; v2's Restores record those made in v2. |
| Kind `BackupStorage.everest.percona.com` | Kind `BackupStorage.backup.openeverest.io` | converted at switch; v1's deleted at finalize | for the backup storages | switch makes a v2 BackupStorage of each one in use, under its name. |
| Kind `MonitoringConfig.everest.percona.com` | Kind `MonitoringDestination.monitoring.openeverest.io` | converted at switch; v1's deleted at finalize | for the monitoring configurations | switch makes a MonitoringDestination of each one in use, under its name. |
| Kind `DatabaseEngine.everest.percona.com` | Kind `Provider.core.openeverest.io` | not carried over; v1's deleted at finalize | always | the providers' charts install the Providers. |
| Kind `PodSchedulingPolicy.everest.percona.com` | - | converted at adopt; v1's deleted at finalize | always | adopt carries the policy of each database into its Instance. |
| Kind `LoadBalancerConfig.everest.percona.com` | - | converted at adopt; v1's deleted at finalize | always | adopt carries the annotations of each database's load balancer into its Instance. |
| Kind `DataImporter.everest.percona.com` | - | not carried over; v1's deleted at finalize | always | v2 has no data importers. |
| Kind `DataImportJob.everest.percona.com` | - | not carried over; v1's deleted at finalize | for the data imports | v2 has no data import jobs; the data they imported is in the databases. |
| Kind `SplitHorizonDNSConfig.enginefeatures.everest.percona.com` | - | not carried over; v1's deleted at finalize | for the databases that use one | v2 has no split-horizon DNS. |
