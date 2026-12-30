# The core of the compat e2e suite's previous release: this checkout's
# server and controller, built to need only the contract version of
# previous, so that they start on its CRDs. `make docker-build-compat-previous`
# builds the binaries on the host, for the host's architecture, and builds
# this image from a context holding only them.
FROM scratch
COPY openeverest-server /openeverest-server
COPY openeverest-controller /openeverest-controller
USER 65532:65532
ENTRYPOINT ["/openeverest-server"]
