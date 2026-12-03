FROM golang:1.27-alpine@sha256:8a5910f31396cd4d89662f56c68b3ae31d374308270a1c3bd96672ee5ed43414 AS build

ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /everest
COPY . .
RUN apk add -U --no-cache ca-certificates
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /everest-agent ./cmd/agent

FROM scratch
COPY --from=build /everest-agent /everest-agent
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
USER 65532:65532
EXPOSE 9443
ENTRYPOINT ["/everest-agent"]
