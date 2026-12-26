# OpenEverest OperatorHub bundle

This directory defines the public, OSS OpenEverest OLM package. It is
independent from the Solanica Platform certification bundle.

Generate the bundle for a published OpenEverest release or pre-release:

```bash
make operatorhub-bundle RELEASE_VERSION=2.0.0
```

The generator uses the matching `openeverest-2.0.0` Helm chart tag, renders the
operator without PMM or the bundled monitoring stack, includes the public
Plugin Hub, pins every deployment image to a manifest digest, and validates the
result with Operator SDK.

The generated bundle is written below `.operatorhub/` and is not committed. The
OperatorHub workflow publishes its bundle image, opens the versioned pull
request in `k8s-operatorhub/community-operators`, and initializes
`operators/openeverest/ci.yaml` on the first submission. Later releases add
`spec.replaces` automatically from the previous published version. Alpha
releases use `alpha-v2`, beta/RC releases use `beta-v2`, and stable releases
use `stable-v2`. Development snapshots (`-dev`) are never submitted.

The workflow requires the existing `ROBOT_TOKEN` organization secret to push a
branch to the `openeverest/community-operators` fork.
