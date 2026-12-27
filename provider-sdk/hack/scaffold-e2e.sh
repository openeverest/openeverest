#!/usr/bin/env bash
# Copyright (C) 2026 The OpenEverest Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# scaffold-e2e.sh scaffolds a provider with this checkout's provider-sdk,
# points it at this checkout's OpenEverest modules, and generates, builds,
# tests and lints it, as a provider author would after `provider-sdk init`.
# make generate and make lint run the development tools of the scaffold's
# tools/go.mod. A change to
# core, provider-runtime or the scaffold that breaks a new provider fails here.
#
# Usage: provider-sdk/hack/scaffold-e2e.sh [dir]
#
# The provider is scaffolded into dir, a new directory, or a temporary one
# that is removed afterwards.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
if [ $# -gt 0 ]; then
	dest=$1
else
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT
	dest="$work/provider-e2e-db"
fi

export GOWORK=off

echo "--- provider-sdk init"
(cd "$root/provider-sdk" && go run ./cmd/provider-sdk init --non-interactive \
	--name e2e-db --module example.com/provider-e2e-db --output-dir "$dest")

cd "$dest"
echo "--- provider-sdk add backup"
(cd "$root/provider-sdk" && go build -o "$dest/bin/provider-sdk" ./cmd/provider-sdk)
bin/provider-sdk add backup --include-mirror

echo "--- build against this checkout"
for m in api backupstorageclasses provider-runtime provider-sdk; do
	go mod edit -replace "github.com/openeverest/openeverest/$m/v2=$root/$m"
done
go mod tidy

echo "--- make generate"
make generate

echo "--- go build, vet and test"
go build ./...
go vet ./...
go test ./...

echo "--- make lint"
make lint
