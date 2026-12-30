# Environment variables

Clients and extensions find an OpenEverest API server and authenticate to it through environment variables: the CLI (`openeverest`), the MCP server, plugin backends and the tooling the provider-sdk scaffolds. They all use the names below, and no other name for the same thing. The names are part of the contract and freeze at GA. Go clients take them from this package ([env.go](env.go)) rather than spelling them out.

## The vocabulary

| Variable | Holds |
|---|---|
| `OPENEVEREST_URL` | The API server's base URL, scheme included, such as `https://openeverest.example.com`. An extension gets the in-cluster URL, such as `http://openeverest-server.openeverest-system.svc:8080`. |
| `OPENEVEREST_TOKEN` | A bearer token for the API: a personal access token or a JWT. |
| `OPENEVEREST_TOKEN_FILE` | The path of a file holding a bearer token, such as a mounted Secret. |
| `OPENEVEREST_USERNAME`, `OPENEVEREST_PASSWORD` | The credentials of a client that logs in itself. |
| `OPENEVEREST_NAMESPACE` | The namespace core runs in. |
| `OPENEVEREST_CLUSTER_NAME` | The name of the cluster an extension reports itself on. |
| `OPENEVEREST_CONTEXT` | The CLI context to use, instead of the current context of the config file. |
| `OPENEVEREST_CONFIG` | The path of the CLI's config file, instead of its default location. |
| `OPENEVEREST_CA_FILE` | Reserved for the CA bundle that will verify the API server's certificate. Nothing sets or reads it yet. |

A component reads only the variables it needs. Where a component also has flags or a config file, a flag takes precedence over its variable, and a variable over the config file.

### The CLI

- `openeverest auth login` takes the server, username and password from `--server`, `--username` and `--password`, then from `OPENEVEREST_URL`, `OPENEVEREST_USERNAME` and `OPENEVEREST_PASSWORD`, and prompts for anything still missing.
- Every command reads and writes the config file `OPENEVEREST_CONFIG` names, or the default one.
- A command that calls the API uses the context its `--context` flag names. Without the flag:
  - with `OPENEVEREST_TOKEN` or `OPENEVEREST_TOKEN_FILE` set (not both), it sends that token to `OPENEVEREST_URL`, or to the server of the context below when `OPENEVEREST_URL` is unset. Such a token is used as it is: it is never refreshed or written to the config file, so a CI job needs no config file at all;
  - otherwise it uses the context `OPENEVEREST_CONTEXT` names, or the current context. If `OPENEVEREST_URL` is set too, it must name that context's server: the CLI refuses to send a context's tokens anywhere else.
- A command that reaches the cluster through kubeconfig (`accounts`, `settings`, `version`) finds OpenEverest in the namespace its `--openeverest-namespace` flag names, then `OPENEVEREST_NAMESPACE`, then `openeverest-system`. A namespace saved with the login context may come between the variable and the default in a later release. The kube context's namespace is never used. When OpenEverest isn't in that namespace, the command says so and names the flag and the variable; installs migrated from v1 run in `everest-system`.
- `openeverest auth logout` ends the session of the context `OPENEVEREST_CONTEXT` names, or of the current context.

### Extensions: finding core

Core publishes nothing for its extensions to discover: no annotation, no ConfigMap, no Service an extension should look for. Whoever installs an extension tells it where core is, the way Istio, Linkerd and Argo CD clients are configured.

- **The Helm values.** Every extension chart has `openeverest.url` and `openeverest.namespace` (`URLValuePath`, `NamespaceValuePath`), and maps them to `OPENEVEREST_URL` and `OPENEVEREST_NAMESPACE` on its workloads, leaving a variable out when its value is empty. It also sets `POD_NAMESPACE` from the downward API (`fieldRef: metadata.namespace`). Plugin Hub fills both values on every install and upgrade, from its 0.4.0 release.
- **Unknown keys under `openeverest:`.** An extension chart must accept keys under `openeverest:` that it doesn't know: no `additionalProperties: false` there in its `values.schema.json`. Installers will add keys there, and a chart that refuses them breaks the install. `openeverest.caBundle` (`CABundleValuePath`) is reserved for the CA support that comes later.
- **The precedence.** An extension takes core's namespace from `OPENEVEREST_NAMESPACE`, or, when it is unset, assumes core runs beside it, in its own namespace, `POD_NAMESPACE`. It takes the API server's URL from `OPENEVEREST_URL`, or, when it is unset, `http://openeverest-server.<that namespace>.svc:8080`, the core chart's default Service (`DefaultURL`). Go extensions call `LocateCore`, which applies exactly this.
- **Errors say what to set.** When the API server can't be reached, its certificate isn't trusted, or `POST /v1/auth/token` answers 401, the error names the URL or namespace in use, where it came from, and the variable and Helm value that change it (`CoreLocation.URLHint`, `CoreLocation.AudienceHint`). The API server expects projected ServiceAccount tokens with the audience `openeverest-workload:<core namespace>` by default (`DefaultWorkloadAudience`), and its 401 names the audience it expects.
- **Never** read service-link variables, assume `everest-system` or `openeverest-system`, or name a Service `<name>.<namespace>.svc.cluster.local`: the cluster domain isn't always `cluster.local`, and `<name>.<namespace>.svc` resolves on every cluster.

`OPENEVEREST_CA_FILE` and `openeverest.caBundle` are reserved for an API server that serves TLS with a certificate from a private CA. Until they exist, an extension verifies the API server's certificate against the system roots only, so with the core chart's `server.tls.enabled` it must be given a URL with a publicly trusted certificate, such as the Ingress hostname.

## Reserved prefixes

No variable may start with `OPENEVEREST_SERVER_` or `OPENEVEREST_CONTROLLER_`. Kubernetes injects service-link variables named after every Service in a pod's namespace, such as `OPENEVEREST_SERVER_SERVICE_HOST` and `OPENEVEREST_SERVER_PORT` for the `openeverest-server` Service, unless the pod sets `enableServiceLinks: false`, as every pod of core's chart and the Deployment the provider-sdk scaffolds do. `IsReservedEnv` reports whether a name is reserved. Find the server through `OPENEVEREST_URL`, not through service-link variables.

## Not part of the contract

These variables are not part of the vocabulary, and may change in any release:

- **The API server's and the controller's own settings**, such as `PORT`, `NAMESPACE`, `TELEMETRY_URL` and `TRUSTED_PROXIES` ([internal/config/config.go](../../internal/config/config.go)), and `ENABLE_WEBHOOKS` for the controller, which also reads `POD_NAMESPACE` as extensions do. Only the core chart sets them, and so does the upgrade hook's `NAMESPACE`. Configure core through the chart's values, never through these variables.
- **Development and test tooling.** It uses the `OPENEVEREST_` prefix too, and the vocabulary's names where it means the same thing:
  - core's `Makefile` and `dev/Tiltfile`: `OPENEVEREST_NAMESPACE`, `OPENEVEREST_CHART_DIR`, `OPENEVEREST_DEBUG`, `OPENEVEREST_BACKEND_BUILD_ENV`, and `OPENEVEREST_OUT_DIR`, where the UI build writes its output;
  - the provider-sdk scaffold's `dev/.env`: `OPENEVEREST_VERSION`, `OPENEVEREST_HELM_REPO` and `OPENEVEREST_NAMESPACE`;
  - the API and UI end-to-end tests: `OPENEVEREST_URL` and `OPENEVEREST_NAMESPACE`, and their own `OPENEVEREST_LOCATION_*`, `OPENEVEREST_S3_*`, `OPENEVEREST_BUCKETS_NAMESPACES_MAP` and `OPENEVEREST_DIR`;
  - `openeverest-v1-to-v2`'s fault injection for tests, `OPENEVEREST_V1TOV2_FAULT`.
- **Build parameters** of the `Makefile`s and workflows, such as `IMAGE_PREFIX`, `IMAGE_TAG`, `SERVER_DEV_IMAGE_NAME` and `CONTROLLER_IMG`, which carry no prefix.

No OpenEverest 2 component reads an `EVEREST_*` variable: that prefix belongs to 1.x.
