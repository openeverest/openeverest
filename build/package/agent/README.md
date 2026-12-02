# Agent image

Build from the repository root:

```sh
docker build -f build/package/agent/Dockerfile -t openeverest-agent:dev .
```

This image contains only the static agent binary and CA trust bundle, runs as a
non-root user, and does not require the UI or server binaries to be built first.
The feature-build workflow publishes matching amd64/arm64 images at
`ghcr.io/openeverest/openeverest-agent-dev:<feature-build-version>`.

The agent listens on HTTPS port 9443 and reads `BEARER_TOKEN`, `TLS_CERT_PATH`,
`TLS_KEY_PATH` and optionally `LISTEN_ADDRESS`. Its Kubernetes credentials come
from the pod's ServiceAccount. Use the agent Helm chart in
[openeverest/helm-charts](https://github.com/openeverest/helm-charts) for the full
spoke installation, including core CRDs/controllers and optional Plugin Hub.
