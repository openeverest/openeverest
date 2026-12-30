# Provider development with Tilt

This directory contains a [Tilt](https://tilt.dev/) setup for developing
`[[ .ProjectName ]]`. It installs the latest released OpenEverest v2 core and
then builds and deploys this provider, with live-reload on every code change.

You do **not** need a local checkout of the OpenEverest core.

## Prerequisites

- [Docker](https://docs.docker.com/get-docker/)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [Helm](https://helm.sh/docs/intro/install/)
- [k3d](https://k3d.io/)
  - **Linux:** load the `br_netfilter` kernel module before creating the
    cluster (`sudo modprobe br_netfilter`). Without it, Service ClusterIPs
    blackhole for pods sharing a node with their backend — see
    [Troubleshooting](#troubleshooting).
- [Tilt](https://docs.tilt.dev/install.html)

## Quick start

```bash
# 1. (Optional) configure the environment
cp dev/.env.example dev/.env

# 2. Create the local cluster and start Tilt
make dev-up
```

Tilt opens its dashboard at <http://localhost:10350>. Once everything is green:

- The Everest UI/API is available at <http://localhost:8080>
  (default credentials: `admin` / `admin`).
- Apply an example Instance to exercise the provider:

  ```bash
  kubectl apply -f examples/instance-example.yaml
  kubectl get instances -w
  ```

Edit any provider Go code and Tilt rebuilds the binary and live-updates the
running pod without recreating it.

To tear things down:

```bash
make dev-down      # stop Tilt (keeps the cluster)
make dev-destroy   # stop Tilt and delete the cluster
```

## Using a cluster you already have

`make dev-up` creates a local k3d cluster, which is what we recommend for day-to-day
work. Development itself only needs *a* cluster, though — kind, GKE, or a shared dev
cluster work just as well, and are often faster for multi-node testing. Skip
`make dev-up`, point Tilt at the context, and push images to a registry the cluster
can pull from:

```bash
cp dev/.env.example dev/.env   # set K8S_CONTEXT and DOCKER_REGISTRY_URL
tilt up -f dev/Tiltfile
```

## Configuration

All settings live in `dev/.env` (see `dev/.env.example`). Common options:

| Variable | Default | Description |
|----------|---------|-------------|
| `INSTALL_OPENEVEREST` | `true` | Install the released OpenEverest core. |
| `OPENEVEREST_VERSION` | `2.0.0-alpha.2` | Core chart version to install. |
| `OPENEVEREST_NAMESPACE` | `openeverest-system` | Namespace the OpenEverest core is installed into. |
| `PROVIDER_NAMESPACE` | `default` | Namespace for the provider + operator. |
| `ENABLE_SEAWEEDFS` | `false` | Deploy SeaweedFS + a `BackupStorage` CR for backups. |
| `K8S_CONTEXT` | _(unset)_ | Restrict Tilt to a specific Kubernetes context. |
| `DOCKER_REGISTRY_URL` | _(unset)_ | Push images here instead of the cluster's local registry. |

> **Note:** `OPENEVEREST_VERSION` is an exact version: the core release that
> `go.mod` requires. v2 ships as pre-releases, which Helm's default "latest"
> resolution skips — it would install v1, whose CRDs a v2 provider cannot use.
> A range such as `>=2.0.0-0 <3.0.0` does not help either: SemVer sorts
> pre-release labels alphabetically, so `2.0.0-dev.4` ranks above
> `2.0.0-alpha.2`. Move it together with the core version in `go.mod`.

## Developing the core and the provider together

When you need to test against a locally built core (not a release), run two
Tilt instances against the same cluster:

1. In the **openeverest** core repo, start the core dev environment
   (`make dev-up`). It manages `openeverest-system` and the core CRDs.
2. In this repo, start the provider Tilt instance on a different port with the
   core installation disabled:

   ```bash
   INSTALL_OPENEVEREST=false tilt up -f dev/Tiltfile --port 10351
   ```

The two instances manage disjoint Kubernetes objects, so they run side by side
without conflicting. With `INSTALL_OPENEVEREST=false`, the OpenEverest core
CRDs are expected to already exist in the cluster (installed by the core Tilt
instance).

## Troubleshooting

### An Instance never becomes ready (DNS times out on some pods)

The Instance stays `Pending`, never `Ready`, and some pods restart in a loop on
liveness probe timeouts, but which pods are affected changes on every
`make dev-up`. On Linux this means `br_netfilter` is not loaded on the host, so
kube-proxy's DNAT is bypassed for traffic that stays on one node's bridge. Pods
sharing a node with CoreDNS lose DNS entirely, which breaks any engine whose
members address each other by DNS name. Confirm with:

```bash
docker logs k3d-[[ .ProjectName ]]-test-server-0 2>&1 | grep br_netfilter
```

Then load the module and recreate the cluster:

```bash
sudo modprobe br_netfilter
echo br_netfilter | sudo tee /etc/modules-load.d/k8s.conf  # persist
make dev-destroy && make dev-up
```
