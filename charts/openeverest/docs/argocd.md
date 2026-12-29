# Using OpenEverest Helm Chart with ArgoCD

## Overview
OpenEverest can be installed and managed with ArgoCD. This guide lists what to configure so that the two work together.

## Two Applications: the CRDs, then core

Helm installs the CRDs from the core chart's `crds/` directory on the first install only, and never upgrades them. Manage them with the `openeverest-crds` chart, in an Application of its own, and set `skipCrds: true` on the core Application, so that the two don't both manage the CRDs. Sync the CRDs Application first, on every upgrade: core refuses to start on CRDs older than it needs. With an app of apps, `argocd.argoproj.io/sync-wave` orders the two, as in [application.yaml](./application.yaml).

The `openeverest-crds` chart is published only to the OCI registry `ghcr.io/openeverest/charts`. ArgoCD needs a Helm repository with `enableOCI: "true"` for it, or a version that takes `oci://` repository URLs.

## Objects the chart manages only when values set them

The chart renders these objects only when their values are set, and then on every sync. When the values are empty, the server or the controller creates the object at startup if it is missing, and the chart leaves it alone, so an edit made in the cluster stays:

| Object | Values | When unset |
|---|---|---|
| ConfigMap `openeverest-rbac` | `server.rbac.enabled`, `server.rbac.policy` | created with RBAC off; edit it to change the policy |
| ConfigMap `openeverest-settings` | `server.oidc` | created empty; `openeverest settings oidc configure` writes it |
| Secret `openeverest-jwt` | `server.jwtKey` | created with a random key; `openeverest accounts reset-jwt-keys` rotates it |

Manage each object from values or in the cluster, not both: a sync puts the values back over an edit. The rendered objects carry `argocd.argoproj.io/sync-options: Prune=false`, so that removing the values leaves the object in place instead of deleting it: deleted, `openeverest-rbac` would come back with RBAC off. The objects the server and the controller create aren't part of the Application, so ArgoCD neither shows nor prunes them.

Because nothing in them is generated at render time, none of these needs an entry in `ignoreDifferences`.

The chart never renders the server's TLS Secret (`server.tls.secret.name`): it comes from cert-manager (`server.tls.certificate.create`), from a Secret you manage outside the chart (for example with External Secrets or Sealed Secrets, in this Application's source or another), or from the server, which creates a self-signed one when it is missing. See "Server TLS" in the [chart's README](../README.md).

## Known issues (and solutions)

* The chart doesn't render the `openeverest-accounts` Secret: the API server creates it when it first starts, with a hash of the initial admin password, and `openeverest accounts` changes it.
The initial admin password is in the `openeverest-initial-admin-password` Secret, which the server creates with a random password, or the chart renders from `server.initialAdminPassword` when it is set.
Changing the admin password deletes that Secret, but ArgoCD renders it again on the next sync while `server.initialAdminPassword` is set, with a password that no longer works: set the value only for the first sync, or leave it unset.
* Unless `controller.webhook.certs` is set, the chart generates the controller's webhook certificate, and the CA that signs it, at render time.
It reuses the existing certificate on upgrade (`controller.webhook.preserveTLSCerts`) only through `lookup` and `.Release.IsUpgrade`, neither of which applies under `helm template`, which is how ArgoCD renders the chart.
So every sync writes a new certificate to the `openeverest-controller-webhook-tls` Secret and a new CA to the `caBundle` of each webhook in the `openeverest-controller-webhook` ValidatingWebhookConfiguration.
The API server trusts the new CA at once, but the controller keeps serving the old certificate until the kubelet refreshes the mounted Secret, so creating a `Backup`, `BackupImport` or `Restore` fails for a minute or so after each sync (the webhooks use `failurePolicy: Fail`).
To avoid this, add both the Secret's `/data` and the webhooks' `caBundle` to `spec.ignoreDifferences`, and set the `RespectIgnoreDifferences=true` sync option: without it, `ignoreDifferences` only affects the diff and the sync still applies the newly rendered values.
Always ignore the two together. Ignoring only one of them leaves a `caBundle` that did not sign the served certificate, and the webhooks then reject every request.
If that has already happened, delete both the Secret and the ValidatingWebhookConfiguration and sync: ArgoCD recreates them from a single render, which is also how to rotate the certificate later.
None of these entries is needed for certificates you supply through `controller.webhook.certs`.
* Deleting the Application runs a `PreDelete` hook that refuses the deletion while OpenEverest still protects objects in use (`MonitoringDestination`s, `BackupStorage`s and Secrets with its in-use finalizer); its Job's log lists them. Delete those objects, or their namespaces, first.
ArgoCD runs `PreDelete` hooks from version 3.3. Older versions skip the check, and deleting the Application then leaves those objects with a finalizer that nothing removes any more.

#### Recommended configuration example:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: openeverest
  annotations:
    # After the openeverest-crds Application.
    argocd.argoproj.io/sync-wave: "1"
spec:
  ...
  source:
    chart: openeverest
    helm:
      # The openeverest-crds Application manages the CRDs.
      skipCrds: true
  syncPolicy:
    syncOptions:
    - CreateNamespace=true
    # Keeps the sync from overwriting the fields in ignoreDifferences.
    - RespectIgnoreDifferences=true
    # To prevent issues with synchronising some CRDs.
    - ServerSideApply=true
  ...
  ignoreDifferences:
  # Unless `controller.webhook.certs` is set, the chart generates a new
  # webhook certificate and CA on each render. Ignore the Secret and the
  # webhooks' caBundle together, or they stop matching and the webhooks
  # reject every request. RespectIgnoreDifferences=true keeps the sync
  # from overwriting them.
  - group: ""
    jsonPointers:
    - /data
    kind: Secret
    name: openeverest-controller-webhook-tls
    namespace: openeverest-system
  - group: admissionregistration.k8s.io
    jqPathExpressions:
    - .webhooks[]?.clientConfig.caBundle
    kind: ValidatingWebhookConfiguration
    name: openeverest-controller-webhook
...
```

Complete example, with the `openeverest-crds` Application, can be found [here](./application.yaml).
