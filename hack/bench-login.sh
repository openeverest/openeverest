#!/usr/bin/env bash
# Runs BenchmarkLogin (internal/session) in a container limited to the
# chart's CPU limit of the API server, and prints the latency of a login
# at 1, 2 and 4 concurrent logins.
#
# Usage: hack/bench-login.sh [CPUS]
#
#   CPUS       the CPU limit of the container, as docker run --cpus takes
#              it: 0.2 by default, the 200m of server.resources.limits.cpu
#              in the chart.
#   BENCHTIME  how many operations each case runs (-test.benchtime), 5x
#              by default.
#   COUNT      how many times each case runs (-test.count), 1 by default.
#   IMAGE      the image the benchmark runs in; it needs nothing but a
#              Linux kernel, as the test binary is static.
#
# The test binary is built on the host, for the architecture of the Docker
# daemon, so that compiling it doesn't run under the CPU limit.
set -euo pipefail

cpus="${1:-0.2}"
benchtime="${BENCHTIME:-5x}"
count="${COUNT:-1}"
image="${IMAGE:-golang:1.25}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
arch="$(docker version --format '{{.Server.Arch}}')"
# Under the repository rather than in TMPDIR, which Docker Desktop doesn't
# share with its VM on macOS.
mkdir -p "$root/bin"
work="$(mktemp -d "$root/bin/bench-login.XXXXXX")"
trap 'rm -rf "$work"' EXIT

echo "Building the benchmark for linux/${arch}..." >&2
(cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOWORK=off \
	go test -c -o "$work/session.test" ./internal/session)

echo "Running BenchmarkLogin with --cpus ${cpus}..." >&2
docker run --rm --cpus "$cpus" -v "$work:/bench:ro" "$image" \
	/bench/session.test -test.run '^$' -test.bench '^BenchmarkLogin$' \
	-test.benchtime "$benchtime" -test.count "$count"
