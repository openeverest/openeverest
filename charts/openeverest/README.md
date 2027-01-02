# OpenEverest

This helm chart deploys OpenEverest.

Useful links:
- [OpenEverest website](https://openeverest.io)
- [OpenEverest Documentation](https://openeverest.io/docs/)
- [OpenEverest GitHub](https://github.com/openeverest/openeverest)
- [Deploying with ArgoCD](./docs/argocd.md)
- [Installing on OpenShift](./docs/openshift.md)

## Usage

### 1. Add the Helm repository

```sh
helm repo add openeverest https://openeverest.io/openeverest
helm repo update
```

### 2. Install Everest
```sh
helm install openeverest openeverest/openeverest \
    --namespace openeverest-system \
    --create-namespace
```

Notes:
* The chart installs OpenEverest into the namespace given to Helm with `--namespace`. Fresh installs use `openeverest-system`, as above; installs migrated from OpenEverest v1 with `openeverest-v1-to-v2` stay in `everest-system`. Use the same namespace in every command below.
* The chart refuses to install in a cluster that runs OpenEverest v1, whose operator is the Deployment `everest-operator` in `everest-system`, and to upgrade a v1 release: only `openeverest-v1-to-v2` moves v1 to v2, see [Upgrade from OpenEverest v1](https://openeverest.io/docs/current/upgrade/from_v1/upgrade_from_v1/). The controller and the server refuse to start there too, for installs that don't render the chart against the cluster.
* We currently do not support installation without the use of chart hooks. I.e, the use of `--no-hooks` is not supported during installation.
* Install OpenEverest once per cluster. Its cluster-scoped objects (ClusterRoles, ClusterRoleBindings, the webhook configuration, admission policies, BackupStorageClasses) have fixed names, so a second release in another namespace fails on them: Helm and Flux refuse objects another release owns. With Argo CD, set the `FailOnSharedResource=true` sync option, as [the example](./docs/application.yaml) does: Argo CD otherwise takes the objects over from the first install. Nothing else stops a second install.

### 3. Retrieve the admin password

Once the installation is complete, you may retrieve the initial admin password using the following command:
```sh
kubectl get secret openeverest-initial-admin-password -n openeverest-system -o jsonpath='{.data.password}' | base64 -d
```

You may open the OpenEverest UI by port-forwarding the service to your local machine:

```sh
kubectl port-forward svc/openeverest-server -n openeverest-system 8080:8080
```

Notes:
* The default username to login to the OpenEverest UI is `admin`.
* You may specify the initial admin password using the `server.initialAdminPassword` parameter during installation. Otherwise the server generates a random one when it first starts.
* The server stores only PBKDF2 hashes of passwords, in the `openeverest-accounts` Secret, which it creates. The initial admin password is kept in plain text in the `openeverest-initial-admin-password` Secret until the admin password is changed, for example with `openeverest accounts set-password --username admin`, which deletes that Secret. You may also delete it yourself.

### 4. Uninstall

#### 4.1 Uninstalling Everest

```sh
helm uninstall openeverest -n openeverest-system
kubectl delete ns openeverest-system
```

Notes:
* `helm uninstall` is refused while OpenEverest still protects objects in use: `MonitoringDestination`s, `BackupStorage`s and Secrets carrying a finalizer that only the OpenEverest controller removes. Uninstalled, it would leave them, and the namespaces holding them, impossible to delete. A `pre-delete` hook Job checks this without changing anything; when it fails, its log lists the objects held:
  ```sh
  kubectl logs -n openeverest-system job/openeverest-controller-uninstall-check
  ```
  Delete those objects, or the namespaces holding them, while OpenEverest is still running, so that it releases them, then uninstall again.
* To uninstall anyway, run `helm uninstall --no-hooks`, then remove the finalizers from the objects left by hand.

### 5. Upgrade

#### 5.1 Upgrade CRDs

Helm installs the CRDs from the chart's `crds/` directory on the first install only, and never upgrades or deletes them. Upgrade them first with the `openeverest-crds` chart, installed as its own release, which also checks that the new release can upgrade the one the cluster runs (see [the upgrade check](./docs/upgrade-check.md)):

```sh
helm upgrade --install openeverest-crds \
    oci://ghcr.io/openeverest/charts/openeverest-crds \
    --version <version> \
    --namespace openeverest-system \
    --take-ownership
```

Use the version of the core release you upgrade to. The chart comes from the OCI registry rather than a Helm repository alias: v1 installs use the alias `openeverest` for v1's charts, whose `openeverest-crds` doesn't exist and whose CRDs are v1's.

`--take-ownership` (Helm 3.17.0 or later) lets the release adopt the CRDs that `crds/` installed, or that a release with another name, such as `everest-crds`, manages. Every CRD carries `helm.sh/resource-policy: keep`, so neither `helm uninstall` nor a release that stops rendering a CRD deletes it, and every object of its kind with it.

The core refuses to start on CRDs older than it needs, so a core upgraded first, by any means, waits with "Upgrade the CRDs first" in its pods' logs while the pods that run keep running. See [the upgrade check](./docs/upgrade-check.md#core-on-older-crds).

#### 5.2 Upgrade Helm Releases

Upgrade the Helm release for Everest (core components):
```sh
helm upgrade openeverest openeverest/openeverest --namespace openeverest-system --version $(VERSION)
```

Notes:
* :warning: When specifying values during an upgrade (i.e, using `--set`, `--set-json`, `--values`, etc.), Helm resets all the other values
to the defaults built into the chart. To preserve the previously set values, use the `--reset-then-reuse-values` flag (Helm 3.14 or later):
it starts from the new chart's defaults and applies the values you set before over them. Don't use `--reuse-values`: it also brings back the
previous chart's defaults as if you had set them, so they override the new chart's and the objects you manage in the cluster.
Alternatively, provide the full set of values, including any overrides applied during installation.
* It is recommended to upgrade 1 minor release at a time, otherwise you may run into unexpected issues.
* It is recommended to upgrade to the latest patch release first before upgrading to the next minor release.

## Permissions

The chart creates these ServiceAccounts and grants them the following, cluster-wide unless said otherwise:

* `openeverest-server`, the API server: read, write and delete the OpenEverest resources (`core`, `backup`, `monitoring` and `extensions.openeverest.io`), which the API proxies after its own authorization; Secrets and ConfigMaps, because the API creates and deletes the credentials Secrets and ConfigMaps of backup storages and monitoring destinations in database namespaces; read namespaces, nodes, pods and their logs, persistent volumes, storage classes and events. In its own namespace it also updates the Secrets and ConfigMaps that hold its accounts, signing key, RBAC policy and settings.
* `openeverest-controller`, the controller: the rules its kubebuilder markers list (`templates/openeverest-controller/clusterrole.yaml`), and in its own namespace the ConfigMaps it creates at startup, its leader election lease and its own Deployment.
* `plugin-hub-installer`, the Plugin Hub's, when `plugin-hub.installer.enabled=true` (the default): **`cluster-admin`**. The Plugin Hub installs, upgrades and uninstalls providers and plugins from its UI, and their charts ship CRDs, ClusterRoles and bindings, which needs cluster-wide rights: a narrower role would have to allow `escalate` and `bind`, which is cluster-admin in all but name. Only OpenEverest admins, the users allowed to create plugins, can start an install, but anyone who can change the Plugin Hub's image or its index URL gets those rights. To keep the Plugin Hub without them, turn the installer off: the Plugin Hub then only shows the Helm commands to run.
  ```sh
  helm upgrade openeverest openeverest/openeverest --namespace openeverest-system --reset-then-reuse-values \
      --set plugin-hub.installer.enabled=false
  ```
  To leave out the Plugin Hub altogether, set `plugins.hub.enabled=false`.

## Plugin Hub

The Plugin Hub (the `plugin-hub` sub-chart, `plugins.hub.enabled`) runs in the release namespace and finds the API server on its own at `http://openeverest-server.<release namespace>.svc:8080`, the server's Service with the default `server.service` values. A parent chart can't template its sub-chart's values, so when you change `server.service.name` or `server.service.port`, set `plugin-hub.openeverest.url` to the Service's URL: the chart refuses to render until you do, and its error gives the URL to set.

```sh
--set plugin-hub.openeverest.url=http://<server.service.name>.<namespace>.svc:<server.service.port>
```

`plugin-hub.everestAPIURL` was renamed to `plugin-hub.openeverest.url`; the chart refuses the old name.

**Server TLS.** With `server.tls.enabled`, the server serves HTTPS on in-cluster names (`*.svc`), for which no public CA issues certificates, and the Plugin Hub trusts the system roots only: it can't verify the server's self-signed or private-CA certificate. Point it at a URL of the server with a publicly trusted certificate, such as your Ingress hostname, or turn it off; the chart refuses to render otherwise:

```sh
--set plugin-hub.openeverest.url=https://<your Ingress host>   # or
--set plugins.hub.enabled=false
```

Support for a private CA is planned (`openeverest.caBundle` is reserved for it).

## Objects that values manage only when set

Some settings live in objects that the server and the controller read at runtime. The chart renders each of them only when its values are set, and then on every install and upgrade. When the values are empty, the server or the controller creates the object at startup if it is missing, and the chart leaves it alone:

| Object | Values | When unset |
|---|---|---|
| ConfigMap `openeverest-rbac` | `server.rbac.enabled`, `server.rbac.policy` | created with RBAC off; edit it to change the policy |
| ConfigMap `openeverest-settings` | `server.oidc` | created empty; `openeverest settings oidc configure` writes it |
| Secret `openeverest-jwt` | `server.jwtKey` | created with a random key; `openeverest accounts reset-jwt-keys` rotates it |

Manage each object from values or in the cluster, not both: an upgrade puts the values back over an edit. An object the server or the controller created carries the release's Helm ownership metadata, so setting its values later adopts it on the next `helm upgrade`. When the values are removed again, the release keeps the object as it is (`helm.sh/resource-policy: keep`).

**Upgrading from an earlier 2.0 pre-release.** Earlier charts rendered `openeverest-rbac` and `openeverest-settings` only on install, so you may have edited them in the cluster while their values were still set. Now the values render on every upgrade and win: an upgrade that sets them, again with `--set`, with `--values` or through `--reset-then-reuse-values`, replaces your edits. Before you upgrade, copy a hand-edited policy into `server.rbac.policy` (and `server.rbac.enabled`), and hand-edited settings into the matching `server.oidc` values, or stop setting those values so that the chart leaves the objects alone. If your values file is a copy of an older chart's `values.yaml`, remove its `server.rbac` block, or set your real policy and `enabled: true` there, before upgrading; the same goes for any other block you didn't change on purpose.

### Keeping secrets out of values

The same rule lets the Secrets come from elsewhere, such as the External Secrets Operator or Sealed Secrets: leave their values empty and create the Secret, under its fixed name, before the server first needs it. The server reads it and leaves it as it is.

| Secret | Key | Read |
|---|---|---|
| `openeverest-initial-admin-password` | `password` | at the first start, to set the admin's password, when the `openeverest-accounts` Secret doesn't exist yet |
| `openeverest-jwt` | `id_rsa`: an RSA private key in PEM, PKCS #1 or PKCS #8 | at every start |
| `server.tls.secret.name` (`openeverest-server-tls`) | `tls.crt`, `tls.key` | while serving, with `server.tls.enabled=true`; a renewed certificate is picked up without a restart |

## Server TLS

With `server.tls.enabled=true`, the server serves HTTPS with the certificate (`tls.crt`) and key (`tls.key`) in the Secret `server.tls.secret.name` (`openeverest-server-tls`). The chart takes no certificate or key in its values, and never renders that Secret. The certificate comes from one of three sources:

* **cert-manager:** set `server.tls.certificate.create=true` and the `server.tls.certificate.*` values. The chart renders a cert-manager Certificate that writes the Secret, and the server waits for it.
* **Your own certificate:** create the Secret yourself, before you install or at any time later, and set `server.tls.secret.name` to its name. The server uses it as it is, and reloads it when it changes. Create it by hand, or with External Secrets, Sealed Secrets or SOPS, so that the key stays out of Helm's release records:
  ```sh
  kubectl create secret tls openeverest-server-tls --namespace openeverest-system --cert=tls.crt --key=tls.key
  ```
* **Self-signed:** when the Secret is missing, the server creates it at startup with a self-signed certificate for its Service's names. It is meant for trying OpenEverest out, not for production. Replace the Secret's content to serve your own certificate.

An install migrated from v1 keeps v1's Secret (`everest-server-tls`, or v1's `server.tls.secret.name`) and its certificate, whatever v1's values set.

## Configuration

The following table shows the configurable parameters of the OpenEverest chart and their default values.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| compatibility.openshift | bool | `false` | Treat the cluster as OpenShift: pods leave runAsUser to the restricted-v2 SCC, which assigns a UID from the namespace range. Detected automatically from the SecurityContextConstraints API; set it when rendering without cluster access (helm template). |
| controller.affinity | object | `{}` | Affinity settings for the controller pods. When empty and `controller.replicas` is above 1, the replicas prefer different nodes. |
| controller.enabled | bool | `true` | If set, enables the Everest controller manager. |
| controller.env | list | `[]` | Additional environment variables to pass to the controller deployment. |
| controller.image | object |  | Image to use for the controller container. Defaults to the same image as the server (multi-binary image). |
| controller.image.digest | string | `""` | Digest of the controller image, which pins it instead of the tag. Defaults to `server.image.digest` when `controller.image.repository` is unset. |
| controller.image.pullPolicy | string | `""` | Pull policy for the controller image. Defaults to `server.image.pullPolicy` if not set. |
| controller.image.repository | string | `""` | Repository for the controller image. Defaults to `server.image.repository` if not set. |
| controller.image.tag | string | `""` | Tag for the controller image. Defaults to `server.image.tag` (or `.Chart.AppVersion`) if not set. |
| controller.leaderElection | object | `{"enabled":true}` | Enable leader election for the controller manager. |
| controller.metrics.enabled | bool | `true` | Serves the controller's Prometheus metrics, the openeverest_* inventory metrics included, over HTTPS with a self-signed certificate, letting through only a scrape whose token the Kubernetes API authenticates and authorizes to get `/metrics`: bind the `openeverest-metrics-reader` ClusterRole to the service account that scrapes it. |
| controller.metrics.port | int | `8443` | Port of the metrics endpoint. |
| controller.metrics.serviceMonitor.enabled | bool | `false` | Creates a Prometheus Operator ServiceMonitor for the controller's metrics endpoint. Needs the monitoring.coreos.com CRDs. |
| controller.metrics.serviceMonitor.interval | string | `""` | Scrape interval. Empty: the Prometheus default. |
| controller.metrics.serviceMonitor.labels | object | `{}` | Additional labels for the ServiceMonitor, e.g. the ones your Prometheus selects ServiceMonitors by. |
| controller.nodeSelector | object | `{}` | Node selector for the controller pods and their uninstall check. |
| controller.podAnnotations | object | `{}` | Annotations of the controller pods. |
| controller.podLabels | object | `{}` | Labels of the controller pods, besides the chart's own. |
| controller.priorityClassName | string | `""` | Priority class of the controller pods. |
| controller.replicas | int | `2` | Number of controller manager replicas. The controllers run on the elected leader only, while every replica serves the admission webhooks, which fail closed: with more than one replica, Backup, Restore and BackupImport creates keep working while a replica restarts. More than one replica requires `controller.leaderElection.enabled`. |
| controller.resources | object | `{"limits":{"cpu":"500m","memory":"128Mi"},"requests":{"cpu":"10m","memory":"64Mi"}}` | Resources to allocate for the controller container. The controller caches only the Secrets that carry `openeverest.io/definition`, so its memory does not grow with the other Secrets of the cluster: it measured about 20Mi with 10,000 Helm release Secrets, plus about 10Ki for each labelled Secret. |
| controller.tolerations | list | `[]` | Tolerations for the controller pods and their uninstall check. |
| controller.topologySpreadConstraints | list | `[]` | Topology spread constraints for the controller pods. |
| controller.webhook.certs | object | `{"ca.crt":"","tls.crt":"","tls.key":""}` | Certificate of the webhook server (`tls.crt`), its key (`tls.key`) and the CA that signed it (`ca.crt`), in PEM. Unset, the chart generates a self-signed CA and certificate. |
| controller.webhook.preserveTLSCerts | bool |  | If set to true, preserves existing TLS Certificate Secrets during upgrades. This setting is ignored if certificates are explicitly provided in controller.webhook.certs, in which case the specified certificates are used instead. This setting has no effect during installation. It also has no effect under `helm template`, which is how Argo CD renders the chart: see docs/argocd.md. |
| imagePullSecrets | list | `[]` | Secrets the server's and the controller's pods pull their images with, e.g. `[{name: my-registry}]`. |
| ingress.annotations | object | `{}` | Additional annotations for the ingress resource. |
| ingress.enabled | bool | `false` | Enable ingress for Everest server |
| ingress.hosts | list | `[{"host":"chart-example.local","paths":[{"path":"/","pathType":"ImplementationSpecific"}]}]` | List of hosts and their paths for the ingress resource. |
| ingress.ingressClassName | string | `""` | Ingress class name. This is used to specify which ingress controller should handle this ingress. |
| ingress.tls | list | `[]` | Each entry in the list specifies a TLS certificate and the hosts it applies to. |
| networkPolicy.enabled | bool | `false` | Creates NetworkPolicies that let traffic into the server and the controller pods only on the ports they serve: the API, the admission webhooks, the metrics and the health checks. It needs a CNI that enforces them. |
| plugin-hub | object | `{"installer":{"enabled":true},"plugin":{"apiVersion":"extensions.openeverest.io/v1"}}` | Values forwarded to the `plugin-hub` sub-chart. Refer to the upstream chart for the full list of configurable values: https://ghcr.io/openeverest/charts/plugin-hub |
| plugin-hub.installer.enabled | bool | `true` | One-click install/upgrade/uninstall of plugins and providers from the Plugin Hub UI (admins only). While enabled, the plugin-hub pod is bound to `cluster-admin` so it can install providers' CRDs and cluster roles. Opt out with `--set plugin-hub.installer.enabled=false` to keep the hub browse-only (copy-paste Helm commands). |
| plugin-hub.plugin.apiVersion | string | `"extensions.openeverest.io/v1"` | API version of the Plugin the sub-chart renders: this chart serves `extensions.openeverest.io/v1`. |
| plugins | object | `{"hub":{"enabled":true}}` | Configuration for OpenEverest plugins bundled with this chart. |
| plugins.hub | object | `{"enabled":true}` | Plugin Hub settings. |
| plugins.hub.enabled | bool | `true` | If set, deploys the OpenEverest Plugin Hub (`plugin-hub` sub-chart) in the release namespace alongside Everest. Disable with `--set plugins.hub.enabled=false`. |
| secretProtection.enabled | bool | `true` | Protects the Secrets that monitoring destinations and backup storages use, their credentials and CA bundles labelled `openeverest.io/definition`: the controller counts the objects using each one in annotations and holds the `openeverest.io/in-use-protection` finalizer while any does, and the `secret-in-use.openeverest.io` admission policy refuses deleting a Secret in use. Set to false to turn it off: the controller gets `--secret-protection=false` and removes its finalizer and counts from every Secret at start, and the policy binding is not installed. |
| server.affinity | object | `{}` | Affinity settings for the server pod. |
| server.apiRequestsRateLimit | int | `100` | Set the allowed number of requests per second. |
| server.env | list | `[]` | Additional environment variables to pass to the server deployment. |
| server.extraVolumeMounts | list | `[]` | Volume mounts of the server container, for `server.extraVolumes`. To trust a private CA, mount it and point `SSL_CERT_DIR` at it and the system's CAs in `server.env`, e.g. `/etc/ssl/certs:/etc/oidc-ca`. |
| server.extraVolumes | list | `[]` | Volumes of the server pod, besides the TLS certificate, e.g. a ConfigMap with the private CA of the OIDC provider. |
| server.image | object | `{"digest":"","pullPolicy":"IfNotPresent","repository":"ghcr.io/openeverest/openeverest","tag":""}` | Image to use for the server container. |
| server.image.digest | string | `""` | Digest of the server image, e.g. `sha256:…`, which pins it instead of the tag. |
| server.image.pullPolicy | string | `"IfNotPresent"` | Pull policy for the server image. |
| server.image.repository | string | `"ghcr.io/openeverest/openeverest"` | Repository for the server image. |
| server.image.tag | string | `""` | Tag for the server image. Defaults to `.Chart.AppVersion` if not set. |
| server.initialAdminPassword | string | `""` | The initial password configured for the admin user, rendered on install into the `openeverest-initial-admin-password` Secret, which the server hashes into the `openeverest-accounts` Secret when it first starts. If unset, the server generates a random password and creates that Secret with it. To keep the password out of values, create that Secret yourself before the first install, with the password under `password`. It is strongly recommended to reset the admin password after installation, which deletes the Secret. |
| server.jwtKey | string | `""` | RSA private key, in PEM, that signs the API's tokens. Set, the chart renders the `openeverest-jwt` Secret from it on every install and upgrade. Empty, the server creates that Secret with a random key when it is missing, and the chart leaves it alone: rotate it with `openeverest accounts reset-jwt-keys`. To keep the key out of values, create that Secret yourself, with the key under `id_rsa`, e.g. from an external secret store. Manage the key from values or in the cluster, not both: an upgrade puts the value back. |
| server.metrics.enabled | bool | `false` | Serves the API server's Prometheus metrics (`openeverest_rbac_*`, Go and process metrics) on their own port. |
| server.metrics.port | int | `8443` | Port of the metrics endpoint. |
| server.metrics.secure | bool | `true` | Serves the metrics over HTTPS with a self-signed certificate, letting through only a scrape whose token the Kubernetes API authenticates and authorizes to get `/metrics`: bind the `openeverest-metrics-reader` ClusterRole to the service account that scrapes it. false serves plain HTTP to anyone who can reach the port. |
| server.metrics.serviceMonitor.enabled | bool | `false` | Creates a Prometheus Operator ServiceMonitor for the API server's metrics endpoint. It scrapes every replica, as each counts its own requests. Needs the monitoring.coreos.com CRDs. |
| server.metrics.serviceMonitor.interval | string | `""` | Scrape interval. Empty: the Prometheus default. |
| server.metrics.serviceMonitor.labels | object | `{}` | Additional labels for the ServiceMonitor, e.g. the ones your Prometheus selects ServiceMonitors by. |
| server.nodeSelector | object | `{}` | Node selector for the server pod. |
| server.oidc | object | `{}` | OIDC configuration (`issuerUrl`, `clientId`, `scopes`). Set, the chart renders the `openeverest-settings` ConfigMap from it on every install and upgrade. Empty, the controller and the server create that ConfigMap when it is missing, and the chart leaves it alone: configure OIDC with `openeverest settings oidc configure`. Manage it from values or in the cluster, not both: an upgrade puts the values back. |
| server.podAnnotations | object | `{}` | Annotations of the server pod. |
| server.podLabels | object | `{}` | Labels of the server pod, besides the chart's own. |
| server.priorityClassName | string | `""` | Priority class of the server pod. |
| server.rbac.enabled | bool |  | Turns the API's RBAC on (`true`) or off (`false`). Unset (`null`): the chart doesn't manage `openeverest-rbac`. |
| server.rbac.policy | string | `""` | The RBAC policy, in Casbin CSV. Empty, with `rbac.enabled` set: `g, admin, role:admin`. |
| server.replicas | int | `1` | Number of API server replicas. Each serves the whole API; with more than one, a PodDisruptionBudget keeps one serving during a node drain, and the replicas prefer different nodes unless `server.affinity` is set. Rate limits such as `apiRequestsRateLimit` apply per replica. |
| server.resources | object | `{"limits":{"cpu":"200m","memory":"500Mi"},"requests":{"cpu":"100m","memory":"20Mi"}}` | Resources to allocate for the server container. |
| server.reviewRequestsInFlightPerUser | int | `16` | The most self-access reviews and authorization dry runs (`dryRun=Authorization`) a user may have in flight at once on each API server replica; above it the replica answers 429 with `Retry-After`. It is a per-replica limit, as the kube-apiserver's in-flight limits are: with N replicas a user may have up to N times as many in flight across them. Normal use of the UI never reaches it. |
| server.service | object | `{"annotations":{},"loadBalancerClass":"","name":"openeverest-server","port":null,"type":"ClusterIP"}` | Service configuration for the server. |
| server.service.annotations | object | `{}` | Annotations of the server's Service, e.g. for a cloud load balancer. |
| server.service.loadBalancerClass | string | `""` | LoadBalancer class for the service. Only applies when `service.type=LoadBalancer`. Ref: https://kubernetes.io/docs/concepts/services-networking/service/#load-balancer-class |
| server.service.name | string | `"openeverest-server"` | Name of the server's Service. A self-signed certificate that the server creates (`tls.enabled=true`, no `tls.certificate.create` and no Secret `tls.secret.name`) is valid for it. |
| server.service.port | int |  | Port of the server's Service, which forwards to the server's port 8080. Empty: 8080, or 443 with `tls.enabled=true`. |
| server.service.type | string | `"ClusterIP"` | Type of service to create. |
| server.tls.certificate.additionalHosts | list | `[]` | Certificate Subject Alternate Names (SANs) |
| server.tls.certificate.create | bool | `false` | Create a Certificate resource (requires cert-manager to be installed) If set, creates a Certificate resource instead of a Secret. The Certificate uses the Secret name provided by `tls.secret.name` The Everest server pod will come up only after cert-manager has reconciled the Certificate resource. |
| server.tls.certificate.domain | string | `""` | Certificate primary domain (commonName) |
| server.tls.certificate.duration | string |  | The requested 'duration' (i.e. lifetime) of the certificate. # Ref: https://cert-manager.io/docs/usage/certificate/#renewal |
| server.tls.certificate.issuer.group | string | `""` | Certificate issuer group. Set if using an external issuer. Eg. `cert-manager.io` |
| server.tls.certificate.issuer.kind | string | `""` | Certificate issuer kind. Either `Issuer` or `ClusterIssuer` |
| server.tls.certificate.issuer.name | string | `""` | Certificate issuer name. Eg. `letsencrypt` |
| server.tls.certificate.privateKey.algorithm | string | `"RSA"` | Algorithm used to generate certificate private key. One of: `RSA`, `Ed25519` or `ECDSA` |
| server.tls.certificate.privateKey.encoding | string | `"PKCS1"` | The private key cryptography standards (PKCS) encoding for private key. Either: `PCKS1` or `PKCS8` |
| server.tls.certificate.privateKey.rotationPolicy | string | `"Never"` | Rotation policy of private key when certificate is re-issued. Either: `Never` or `Always` |
| server.tls.certificate.privateKey.size | int | `2048` | Key bit size of the private key. If algorithm is set to `Ed25519`, size is ignored. |
| server.tls.certificate.renewBefore | string |  | How long before the expiry a certificate should be renewed. # Ref: https://cert-manager.io/docs/usage/certificate/#renewal |
| server.tls.certificate.secretTemplate | object | `{"annotations":{},"labels":{}}` | Template for the Secret created by the Certificate resource. |
| server.tls.certificate.secretTemplate.annotations | object | `{}` | Annotations to add to the Secret created by the Certificate resource. |
| server.tls.certificate.secretTemplate.labels | object | `{}` | Labels to add to the Secret created by the Certificate resource. |
| server.tls.certificate.usages | list | `[]` | Usages for the certificate ## Ref: https://cert-manager.io/docs/reference/api-docs/#cert-manager.io/v1.KeyUsage |
| server.tls.enabled | bool | `false` | Serves the API over HTTPS, with the certificate in the Secret `tls.secret.name`: one that cert-manager issues (`tls.certificate.create`), one you create, or, when that Secret is missing, a self-signed one the server creates. See "Server TLS" above. |
| server.tls.secret.name | string | `"openeverest-server-tls"` | Name of the Secret holding the server's certificate (`tls.crt` and `tls.key`). The chart never renders it: create it yourself (by hand, External Secrets, Sealed Secrets, SOPS) to serve your own certificate. |
| server.tolerations | list | `[]` | Tolerations for the server pod. |
| server.topologySpreadConstraints | list | `[]` | Topology spread constraints for the server pod. |
| server.workloadTokenAudience | string | `""` | Audience of the projected ServiceAccount tokens that plugin daemons exchange at `POST /v1/auth/token` for an OpenEverest workload token. Defaults to `openeverest-workload:<namespace>`, where `<namespace>` is the namespace OpenEverest is installed in, if not set. Plugin charts must project their ServiceAccount tokens with exactly this audience; the server rejects any other. Keep it specific to this installation, and never set it to an audience the Kubernetes API server accepts (such as `https://kubernetes.default.svc`): a token with that audience could also be used against the Kubernetes API. Changing it invalidates the tokens of running plugin daemons until they are redeployed with the new audience. |
| telemetry.dryRun | bool | `false` | Writes the report to the server log instead of sending it. |
| telemetry.enabled | bool | `true` | Sends the anonymous usage report. Only release and RC builds have an endpoint to send it to. |
| telemetry.interval | string | `""` | How often the report is sent, at least `1h`. Empty: `24h`. |
| telemetry.url | string | `""` | Where the report is sent, instead of the endpoint the build sets, e.g. an organisation's own collector. |
| upgrade.acknowledgeUnsupportedFrom | string | `""` | Start the controller anyway over this OpenEverest release, e.g. `2.0.0-alpha.1`, which the controller's release record (the `openeverest-release` ConfigMap) names, although this release can't upgrade it in place, or roll back or downgrade from it when it's newer. Without it, the controller of a release refuses to start there. The openeverest-crds chart has a value of the same name for its own check. |
| upgrade.crdChecks | bool | `true` | Ensures that CRDs are upgraded first (default: true). Set to false to disable. |

## Notice for developers
The chart lives in `charts/openeverest` of the [openeverest/openeverest](https://github.com/openeverest/openeverest) repository, next to the `openeverest-crds` chart in `charts/openeverest-crds`. The CRDs are that chart's templates, which this chart's `crds/` links to, so that its first install installs them; this chart doesn't depend on `openeverest-crds`. The CRDs, the controller RBAC and the built-in BackupStorageClasses are generated from `config/` in the same repository: after changing them, run at the root of the repository:
```bash
make generate-chart
```

`make generate` runs it too, and CI fails when the chart and `config/` disagree. Before creating a PR that changes the chart's values or dependencies, run in the `charts/openeverest` directory:
```bash
make prepare-pr
```
