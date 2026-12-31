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

# Scaffolds with kubebuilder, the way api/README.md says to, in a copy of this
# checkout: a webhook for Backup, which must be refused, a kind in an existing
# group, a second version of it, a kind with a controller in a new group, and
# defaulting and validating webhooks. Then it
# checks that make generate is stable, that the tree builds and vets, and that
# the tests of what was scaffolded pass. Run it with
# `make kubebuilder-scaffold-e2e`, which sets KUBEBUILDER and
# KUBEBUILDER_ASSETS.
#
# The copy holds the files git tracks or would track, as they are on disk, so
# uncommitted changes are tested too. Set KEEP=1 to keep it.
set -euo pipefail

: "${KUBEBUILDER:?set KUBEBUILDER to the kubebuilder binary}"
: "${KUBEBUILDER_ASSETS:?set KUBEBUILDER_ASSETS to the envtest binaries}"
export KUBEBUILDER_ASSETS GOWORK=off

src=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/kubebuilder-scaffold-e2e.XXXXXX")
if [ "${KEEP:-}" = 1 ]; then
	echo "Scaffolding in $work, kept afterwards"
else
	trap 'rm -rf "$work"' EXIT
	echo "Scaffolding in $work"
fi

cd "$src"
git ls-files -z --cached --others --exclude-standard |
	while IFS= read -r -d '' f; do
		if [ -e "$f" ] || [ -L "$f" ]; then printf '%s\0' "$f"; fi
	done |
	tar --null -T - -cf - | tar -xf - -C "$work"

cd "$work"
git init -q
git add -A
git -c user.name=e2e -c user.email=e2e@localhost commit -qm base
# The server embeds the UI build, which a checkout doesn't have.
mkdir -p public/dist
touch public/dist/index.html

# The copy shares the tools this checkout downloaded.
kb() {
	make -s kubebuilder-create LOCALBIN="$src/bin" ARGS="$*"
}

step() { printf '\n=== %s\n' "$*"; }

step "A webhook for Backup, whose webhook is written by hand, is refused"
if kb webhook --group backup --version v1 --kind Backup --programmatic-validation; then
	echo "kubebuilder-create scaffolded a second webhook for Backup" >&2
	exit 1
fi
if [ -n "$(git status --porcelain)" ]; then
	git status --short
	echo "the refused kubebuilder-create left the tree changed" >&2
	exit 1
fi

step "A kind in an existing group and version"
kb api --group core --version v1 --kind ScratchKind --resource --controller=false

step "A second version of that kind"
# A kind with two versions stores one of them, marked before make generate.
perl -0pi -e 's{(// \+kubebuilder:object:root=true\n// \+kubebuilder:subresource:status\n)}{$1// +kubebuilder:storageversion\n}' api/core/v1/scratchkind_types.go
grep -q '+kubebuilder:storageversion' api/core/v1/scratchkind_types.go
kb api --group core --version v2 --kind ScratchKind --resource --controller=false

step "A kind with a controller, in a new group"
kb api --group scratch --version v1alpha1 --kind ScratchThing --resource --controller=true

step "Defaulting and validating webhooks"
kb webhook --group core --version v1 --kind ScratchKind --defaulting --programmatic-validation

step "No leftovers, and the fixups applied"
for f in cmd/main.go test/e2e; do
	if [ -e "$f" ] || [ -L "$f" ]; then
		echo "kubebuilder-create left $f behind" >&2
		exit 1
	fi
done
if git grep -n --untracked -e 'openeverest/openeverest/v2/api/' -e '"config", "crd", "bases"' -- 'cmd/*.go' 'internal/*.go' 'api/*.go' PROJECT; then
	echo "make generate left kubebuilder's paths in the files above" >&2
	exit 1
fi
git status --short

step "What a new kind needs by hand"
# Every kind is in the openeverest category (test/crds).
for f in api/core/v1/scratchkind_types.go api/core/v2/scratchkind_types.go api/scratch/v1alpha1/scratchthing_types.go; do
	perl -0pi -e 's{(// \+kubebuilder:object:root=true\n// \+kubebuilder:subresource:status\n)}{$1// +kubebuilder:resource:categories=openeverest\n}' "$f"
	grep -q 'categories=openeverest' "$f"
done
# The controller may read only the CRDs it names (see startup_check.go).
perl -pi -e 's{^(// \+kubebuilder:rbac:groups=apiextensions\.k8s\.io,resources=customresourcedefinitions,verbs=get,resourceNames=.*)$}{$1;scratchkinds.core.openeverest.io;scratchthings.scratch.openeverest.io}' cmd/openeverest-controller/startup_check.go
grep -q 'scratchthings.scratch.openeverest.io' cmd/openeverest-controller/startup_check.go
make -s generate LOCALBIN="$src/bin"

step "make generate is stable"
git add -A
make -s generate LOCALBIN="$src/bin"
git status --short
git diff --exit-code

step "Build and vet"
make -s vet
# create webhook edits config/default.
make -s kustomize LOCALBIN="$src/bin"
"$src/bin/kustomize" build config/default >/dev/null
for m in $(make -s modules); do
	(cd "$m" && go build ./...)
done

step "Tests of what was scaffolded"
go test ./hack/kubebuilder-fixups/ ./cmd/openeverest-controller/ ./internal/webhook/... ./internal/controller/scratch/... ./test/crds/...
(cd api && go test ./...)

echo
echo "kubebuilder scaffolding works"
