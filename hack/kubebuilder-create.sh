#!/usr/bin/env bash
# Copyright (C) 2026 The OpenEverest Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Runs `kubebuilder create <api|webhook> <flags>` in this repository, then
# `make generate`. Use it through `make kubebuilder-create ARGS="..."`, see
# api/README.md.
#
# Kubebuilder's go/v4 plugin hard-codes two files this layout doesn't have:
#
# - cmd/main.go, the controller's entry point it edits. Here that is
#   cmd/openeverest-controller/main.go, so cmd/main.go is linked to it for the
#   run. The link can't be committed: cmd/ would be a package main with
#   main.go and none of its siblings.
# - test/e2e/e2e_test.go, which `create webhook` adds checks to. This
#   repository has no kubebuilder e2e suite, so an empty one stands in.
#
# Both are removed afterwards. Kubebuilder doesn't know the webhooks written
# by hand unless PROJECT lists them (as Backup's are), and writes a second one
# that doesn't compile: so the tree must build afterwards, or this fails.
#
# Kubebuilder also builds every resource's import
# path from PROJECT's repo, the core module, and refuses to add a webhook to a
# resource whose path in PROJECT differs: PROJECT holds its paths for the run,
# and gets the api module's back afterwards. Kubebuilder then imports the
# types from the core module, where they aren't, so its `go mod tidy` fails:
# it runs with -e, and generate-kubebuilder-fixups rewrites the imports before
# anything compiles.
set -euo pipefail

usage() {
	echo "usage: $0 <kubebuilder> api|webhook [flags]" >&2
	exit 2
}
[ $# -ge 2 ] || usage
kubebuilder=$1
shift
case $1 in
api | webhook) ;;
*) usage ;;
esac

cd "$(dirname "$0")/.."
make=${MAKE:-make}

core_api=github.com/openeverest/openeverest/v2/api/
api_module=github.com/openeverest/openeverest/api/v2/
# project_paths rewrites the resource paths in PROJECT from $1 to $2.
project_paths() {
	FROM=$1 TO=$2 perl -pi -e 's{\Q$ENV{FROM}\E}{$ENV{TO}}g' PROJECT
}

created=()
cleanup() {
	for f in "${created[@]+"${created[@]}"}"; do
		rm -f "$f"
	done
	rmdir test/e2e 2>/dev/null || true
	project_paths "$core_api" "$api_module"
}

if [ -e cmd/main.go ] || [ -L cmd/main.go ]; then
	echo "cmd/main.go exists: remove it, it is linked for the run" >&2
	exit 1
fi
trap cleanup EXIT
project_paths "$api_module" "$core_api"
ln -s openeverest-controller/main.go cmd/main.go
created+=(cmd/main.go)

if [ ! -e test/e2e/e2e_test.go ]; then
	mkdir -p test/e2e
	echo 'package e2e' >test/e2e/e2e_test.go
	created+=(test/e2e/e2e_test.go)
fi

# --make=false last, so it wins: make generate can't run while cmd/main.go is
# linked, because ./... would then hold a package main that doesn't build.
GOWORK=off GOFLAGS=-e "$kubebuilder" create "$@" --make=false

cleanup
created=()

# The fixups first, so go mod tidy sees the right imports, and tidy before
# generate, whose generators load the packages.
"$make" generate-kubebuilder-fixups
GOWORK=off go mod tidy
"$make" generate

# The server embeds the UI build, which a checkout may not have: a stub, as
# the Makefile's build targets make (public/dist is ignored).
mkdir -p public/dist
[ -f public/dist/index.html ] || touch public/dist/index.html
# go vet compiles the tests too, such as the webhook and controller suites.
if ! (GOWORK=off go build ./... &&
	GOWORK=off go vet ./cmd/... ./internal/controller/... ./internal/webhook/... &&
	cd api && GOWORK=off go vet ./...); then
	cat >&2 <<-EOM

		kubebuilder create $* scaffolded code that doesn't build, see above.
		The tree is left as kubebuilder and make generate wrote it: see
		git status, and fix it or throw it away with git checkout and git clean.
		If kubebuilder wrote a second webhook or controller for a kind, list
		the one written by hand in PROJECT (see api/README.md).
	EOM
	exit 1
fi
