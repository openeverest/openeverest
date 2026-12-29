# The contract

OpenEverest core and its extensions (providers, backup and monitoring extensions, plugins) share a surface: the CRDs, the HTTP API, the conventions of webhooks and status, and the Go identifiers and rules both sides use. That surface is the **contract**. This package holds its version, the check that decides whether an extension can run on a core, and the keys of the annotations that carry versions. The package documentation, in [doc.go](doc.go), describes each of them.

## The window

The contract version is a core release number, so a message can say "needs OpenEverest 2.1.0 or later" without a lookup table. A core serves extensions built for any contract version in its window `[MinVersion, Version]`. A patch release never changes the contract, so it keeps the contract version of its line.

## Development values

Between releases, `Version` is a development value that sorts after the last release and before any release `main` can build next: `R.next` after a pre-release `R`, such as `2.0.0-alpha.1.next`, and `X.(Y+1).0-alpha.0` after a release `X.Y.Z`, such as `2.1.0-alpha.0`. `IsDevelopment` recognises both. An extension stamped with one was built against an unreleased core and must not be published. Messages to users never show these values: they say "an unreleased OpenEverest build".

## Stamping and checking

- **Stamp.** Extension tooling stamps every build with the `Version` of the core it was built against, as `VersionAnnotation` on the objects core interprets and in the extension's `Chart.yaml`. Extensions never pick a number, and there are no version ranges.
- **Read the window.** Core publishes its window as `VersionAnnotation`, `MinVersionAnnotation` and `UpgradableFromAnnotation` on every CRD it serves. The CRDs are what a cluster actually runs, so read it there ([why](MAINTAINING.md#where-core-publishes-its-window)).
- **Check.** Every enforcement point checks `MinVersion ≤ stamp ≤ Version` by SemVer 2.0.0 precedence, with `Check`, or with `Window.Check` on a window `WindowFromAnnotations` reads. A reader that sees several CRDs takes the `Intersect` of their windows.
- **Gate the rollout.** Every workload built with an OpenEverest SDK runs [`gate`](gate) at startup, before it starts controllers or serves requests, because some apply paths bypass the install-time checks and admission. A new build, one whose `Version` differs from the `status.contractVersion` on its root object, waits alive and unready until the window on the CRD of its root kind supports it or an acknowledgement holds, then records its version there. A build with the recorded version starts without the check, so restarts and a core rolled back underneath it never take a running extension down.

## Finding core

Core publishes nothing for its extensions to discover. The installer of an extension tells it where core is, through the Helm values `openeverest.url` and `openeverest.namespace`, which every extension chart maps to `OPENEVEREST_URL` and `OPENEVEREST_NAMESPACE`. When they are unset, an extension assumes core runs in its own namespace (`POD_NAMESPACE`) behind the default Service, `http://openeverest-server.<namespace>.svc:8080`; `LocateCore` applies this precedence. An extension chart must accept keys under `openeverest:` it doesn't know, so that values installers add later never break an install; `openeverest.caBundle` and `OPENEVEREST_CA_FILE` are reserved for CA support. The details, and the environment variables clients and extensions use to find and authenticate to the API server: [ENVIRONMENT.md](ENVIRONMENT.md).

How core works out the version, what the other files here are, what the release records hold and when a pull request needs a decision label: [MAINTAINING.md](MAINTAINING.md).
