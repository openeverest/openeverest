# The controller of the compat e2e suite: this checkout's controller, built
# as a release that needs a fresh install, so that its startup check refuses
# the release the suite records. `make docker-build-compat-controller` builds
# the binary on the host, for the host's architecture, and builds this image
# from a context holding only that binary.
FROM scratch
COPY openeverest-controller /openeverest-controller
USER 65532:65532
ENTRYPOINT ["/openeverest-controller"]
