# The test provider of the compat e2e suite. `make docker-build-compat-provider`
# builds the binary on the host, for the host's architecture, and builds this
# image from a context holding only that binary.
FROM scratch
COPY provider /provider
USER 65532:65532
ENTRYPOINT ["/provider"]
