# This image is used to run everestctl in Helm chart hooks (e.g. pre-upgrade checks).
# Stage 1: Build the everestctl binary inside Docker
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=0.0.0
ARG RELEASE_FULLCOMMIT=unknown

WORKDIR /everest

# Copy all source needed for CLI build (go mod download uses network, not build context)
COPY go.mod go.sum ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY api/ api/
COPY backupstorageclasses/ backupstorageclasses/
COPY client/ client/
COPY provider-runtime/ provider-runtime/
COPY data/ data/

# Create the required stub for embedded UI asset
RUN mkdir -p ./public/dist && touch ./public/dist/index.html

RUN go mod download && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -ldflags "-s -w \
      -X 'github.com/openeverest/openeverest/v2/internal/version.Version=${VERSION}' \
      -X 'github.com/openeverest/openeverest/v2/internal/version.FullCommit=${RELEASE_FULLCOMMIT}' \
      -X 'github.com/openeverest/openeverest/v2/internal/version.ProjectName=everestctl'" \
    -o /usr/local/bin/everestctl \
    ./cmd/openeverest

# Stage 2: Minimal runtime image
FROM alpine:3.23@sha256:5b10f432ef3da1b8d4c7eb6c487f2f5a8f096bc91145e68878dd4a5019afde11

COPY --from=builder /usr/local/bin/everestctl /usr/local/bin/everestctl

ENTRYPOINT ["everestctl"]
