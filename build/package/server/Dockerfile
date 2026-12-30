FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build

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
