FROM golang:1.27-alpine@sha256:8a5910f31396cd4d89662f56c68b3ae31d374308270a1c3bd96672ee5ed43414 AS build

WORKDIR /everest

COPY . .

RUN apk add -U --no-cache ca-certificates

FROM scratch AS openeverest

WORKDIR /

COPY ./bin/everest  /openeverest-server
COPY ./bin/manager  /openeverest-controller
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

EXPOSE 8080

ENTRYPOINT ["/openeverest-server"]

FROM scratch AS controller

WORKDIR /

COPY ./bin/manager  /openeverest-controller
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

ENTRYPOINT ["/openeverest-controller"]
