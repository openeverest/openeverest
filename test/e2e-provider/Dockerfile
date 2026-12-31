# Build the binary on the host, then use only that binary as the image context.
FROM scratch
COPY provider /provider
USER 65532:65532
ENTRYPOINT ["/provider"]
