REPO_ROOT=$(shell dirname "$(realpath $(firstword $(MAKEFILE_LIST)))")
RELEASE_VERSION ?= v0.0.0-$(shell git rev-parse --short HEAD)
RELEASE_FULLCOMMIT ?= $(shell git rev-parse HEAD)
IMAGE_PREFIX ?= ghcr.io/openeverest
SERVER_DEV_IMAGE_NAME ?= openeverest-dev
CONTROLLER_DEV_IMAGE_NAME ?= openeverest-controller-dev
IMAGE_TAG ?= 0.0.0
IMG = $(IMAGE_PREFIX)/$(SERVER_DEV_IMAGE_NAME):$(IMAGE_TAG)
CONTROLLER_IMG = $(IMAGE_PREFIX)/$(CONTROLLER_DEV_IMAGE_NAME):$(IMAGE_TAG)
CONTROLLER_TOOLS_VERSION ?= v0.18.0

.PHONY: default
default: help

##@ General

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

## Location to install binaries to
CWD := $(CURDIR)
LOCALBIN := $(CWD)/bin

.PHONY: ensure-localbin
ensure-localbin:
	mkdir -p "$(LOCALBIN)"

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
# TOOL runs a development tool pinned in hack/tools/go.mod. -modfile is refused
# in workspace mode, hence GOWORK=off.
TOOL = GOWORK=off go tool -modfile=$(CURDIR)/hack/tools/go.mod

# MODULES lists the directories of the Go modules of this repository, the
# root first. A pattern such as ./... stops at the boundary of a nested
# module, even in workspace mode, so every target that covers the Go code
# runs once in each of them. TOOL_MODULES hold only development tools.
MODULES ?= . api backupstorageclasses client provider-runtime provider-sdk
TOOL_MODULES = hack/tools
# foreach_module runs the shell command $(1) in the directory of each module of
# MODULES, with $$m set to that directory, and stops at the first failure.
foreach_module = set -e; for m in $(MODULES); do (cd "$$m" && $(1)); done

# LINT_MODULES are the modules the linters check. provider-sdk came from a
# repository of its own that ran no linter, and joins once its backlog is
# cleared.
LINT_MODULES ?= $(filter-out provider-sdk,$(MODULES))

# foreach_lint_module is foreach_module over LINT_MODULES.
foreach_lint_module = set -e; for m in $(LINT_MODULES); do (cd "$$m" && $(1)); done
ENVTEST ?= $(LOCALBIN)/setup-envtest
KUSTOMIZE ?= $(LOCALBIN)/kustomize
KUBECTL ?= kubectl

## Tool Versions
KUSTOMIZE_VERSION ?= v5.7.0

# ENVTEST_VERSION is the version of controller-runtime release branch to fetch the envtest setup script.
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?([0-9]+)\.([0-9]+).*/release-\1.\2/')

# ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries.
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

##@ Development

.PHONY: generate-crds-openapi
generate-crds-openapi: ## Extract OpenAPI schemas from CRD manifests.
	go run hack/gen-crds-openapi/main.go

.PHONY: generate-openapi-ts-types
generate-openapi-ts-types: ## Generate TypeScript types from all OpenAPI YAML files in api/openapi/.
	$(MAKE) -C ui generate-openapi-types
	$(MAKE) -C api-tests generate-types

.PHONY: generate-kubebuilder-fixups
generate-kubebuilder-fixups: ## Undo what `kubebuilder create api` and `create webhook` get wrong about this layout (see api/README.md).
	@# config/crd loads every CRD from api/crds, so a bases/ entry names a file that doesn't exist.
	@perl -ni -e 'print unless m{^- bases/}' config/crd/kustomization.yaml
	@# Kubebuilder builds a resource's path from PROJECT's repo, the core module.
	@perl -pi -e 's{github\.com/openeverest/openeverest/v2/api/}{github.com/openeverest/openeverest/api/v2/}' PROJECT
	@# And imports the types from there, in the Go files it writes or edits.
	@GOWORK=off go run ./hack/kubebuilder-fixups cmd internal api

# kubebuilder-create is how to run `kubebuilder create api` and `create webhook`
# here: kubebuilder hard-codes cmd/main.go, and the controller's is in
# cmd/openeverest-controller. See hack/kubebuilder-create.sh and api/README.md.
.PHONY: kubebuilder-create
kubebuilder-create: kubebuilder ## Run `kubebuilder create $(ARGS)`, then `make generate`. E.g. ARGS="api --group core --version v1 --kind Foo --resource --controller=false".
	MAKE="$(MAKE)" hack/kubebuilder-create.sh "$(KUBEBUILDER)" $(ARGS)

# kubebuilder-scaffold-e2e scaffolds a kind, a second version of it and a
# webhook in a copy of this checkout, as api/README.md says to, then builds the
# copy and runs the tests of what was scaffolded, so a layout change can't
# break scaffolding unseen. CI runs it.
.PHONY: kubebuilder-scaffold-e2e
kubebuilder-scaffold-e2e: kubebuilder setup-envtest ## Scaffold a kind, a version and a webhook with kubebuilder in a copy of this checkout, then build and test it.
	KUBEBUILDER="$(KUBEBUILDER)" \
	KUBEBUILDER_ASSETS="$$("$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" \
	hack/kubebuilder-scaffold-e2e.sh

# Kubebuilder also runs `make generate`, after `kubebuilder create api` and
# `create webhook`.
.PHONY: generate
generate: generate-kubebuilder-fixups generate-crds-deepcopy manifests generate-backupstorageclasses generate-crds-openapi generate-openapi-ts-types generate-contract generate-chart ## Generate code.
	$(call foreach_module,GOWORK=off go generate ./...)
	python3 hack/add_copyright.py \
		internal/server/api/everest-server.gen.go \
		internal/server/api/crds.gen.go \
		client/everest-client.gen.go \
		client/crds.gen.go \
		internal/server/handlers/mock_handler.go \
		ui/api/crds.gen.types.ts \
		ui/api/http-api.types.ts \
		ui/api/index.ts || true
	$(MAKE) format

.PHONY: format
# GO_FILES are the Go files of the repository the formatters rewrite: not
# those in a directory the go command ignores, such as the provider-sdk
# scaffold's templates, which are not Go until rendered.
GO_FILES = $(shell git ls-files --cached --others --exclude-standard -- '*.go' | grep -v -E '(^|/)[_.]')
# GO_HAND_WRITTEN_FILES are GO_FILES without generated code, which gofumpt
# leaves alone when it walks a directory but not when a file is named.
GO_HAND_WRITTEN_FILES = $(shell grep -L '^// Code generated .* DO NOT EDIT\.$$' $(GO_FILES))

format:                 ## Format source code.
	$(TOOL) gofumpt -l -w $(GO_HAND_WRITTEN_FILES)
	$(TOOL) goimports -local github.com/openeverest/openeverest -l -w $(GO_FILES)
	$(TOOL) gci write --skip-generated -s standard -s default -s "prefix(github.com/openeverest/openeverest)" $(GO_FILES)

.PHONY: check
check:                  ## Run checks/linters for the whole project.
# We need to ensure that /public/dist/index.html exists before linting because
# it's embedded into the binary and a missing file breaks typechecking.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	$(call foreach_lint_module,$(TOOL) go-consistent -pedantic ./...)
	$(call foreach_lint_module,LOG_LEVEL=error $(TOOL) golangci-lint run)
	$(MAKE) check-api

.PHONY: check-api
check-api: ## Check the CRD types against the Kubernetes API conventions (kube-api-linter).
	cd api && LOG_LEVEL=error $(TOOL) golangci-lint-kube-api-linter run -c .golangci-kal.yml ./...

.PHONY: check-pr
check-pr: ## Run checks/linters against main branch.
# We need to ensure that /public/dist/index.html exists before linting because
# it's embedded into the binary and a missing file breaks typechecking.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	{ $(call foreach_lint_module,$(TOOL) go-consistent -pedantic ./... | sed "s|^\./|$$m/|") ; } \
	| { grep -v '/zz_generated\.' || true; } \
	| $(TOOL) reviewdog -efm="%f:%l:%c: %m" -diff="git diff main" -reporter=local -filter-mode=added
	$(call foreach_lint_module,LOG_LEVEL=error $(TOOL) golangci-lint run --new-from-rev=main)

.PHONY: copyright-check
copyright-check: COPYRIGHT_FLAGS=--check
copyright-check: ## Check changed .go/.ts/.tsx files for missing copyright headers.

.PHONY: copyright-headers
copyright-headers: COPYRIGHT_FLAGS=

.PHONY: copyright-headers copyright-check
copyright-headers: copyright-run ## Add missing copyright headers to changed .go/.ts/.tsx files.
copyright-check: copyright-run

.PHONY: copyright-run
copyright-run:
	@TMP_FILES_LIST=$$(mktemp "$${TMPDIR:-/tmp}/everest_copyright.XXXXXX" 2>/dev/null || mktemp -t everest_copyright.XXXXXX); \
	cleanup() { rm -f "$$TMP_FILES_LIST"; }; \
	trap cleanup EXIT; \
	if [ -n "$(FILES_FILE)" ]; then \
		while IFS= read -r file; do \
			[ -n "$$file" ] && printf '%s\0' "$$file"; \
		done < "$(FILES_FILE)" > "$$TMP_FILES_LIST"; \
	elif [ -n "$(FILES)" ]; then \
		for file in $(FILES); do \
			printf '%s\0' "$$file"; \
		done > "$$TMP_FILES_LIST"; \
	else \
		BASE_BRANCH_LOCAL=$${BASE_BRANCH:-main}; \
		if ! BASE=$$(git merge-base HEAD "$$BASE_BRANCH_LOCAL" 2>/dev/null); then \
			echo "Failed to determine merge base with '$$BASE_BRANCH_LOCAL'. Ensure the branch exists and is fetched, or set BASE_BRANCH explicitly."; \
			exit 1; \
		fi; \
		git diff -z --name-only --diff-filter=ACM "$$BASE" -- '*.go' '*.ts' '*.tsx' > "$$TMP_FILES_LIST"; \
		git ls-files -z --others --exclude-standard -- '*.go' '*.ts' '*.tsx' >> "$$TMP_FILES_LIST"; \
	fi; \
	if [ ! -s "$$TMP_FILES_LIST" ]; then \
		echo "No changed .go/.ts/.tsx files to process."; \
		exit 0; \
	fi; \
	echo "Processing copyright headers for changed files..."; \
	python3 hack/add_copyright.py $(COPYRIGHT_FLAGS) --paths-nul-file "$$TMP_FILES_LIST"

HELM=$(TOOL) helm

##@ Build
# GOOS and GOARCH default to the host but may be overridden from the
# environment (e.g. GOARCH=arm64 make release) for cross-compilation.
export GOOS ?= $(shell go env GOHOSTOS)
export CGO_ENABLED = 0
export GOARCH ?= $(shell go env GOHOSTARCH)

# Everest API server
SERVER_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/version.Version=$(RELEASE_VERSION)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.FullCommit=$(RELEASE_FULLCOMMIT)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.ProjectName=Everest API Server'
SERVER_BUILD_TAGS =
SERVER_GC_FLAGS =

# Helper target to build Everest API server binary.
# GOOS is forced to linux because the Everest API server only runs inside a
# container. GOARCH is taken from the environment (defaulting to the host
# arch) so release builds can produce a binary per target architecture.
.PHONY: build-server
build-server-helper: GOOS = linux
build-server-helper: ensure-localbin
# We need to ensure that /public/dist/index.html exists before building Everest
# API server because it's embedded into the binary and missing file will cause
# build failure. We avoid touching the file if it already exists to prevent
# unnecessary rebuilds when only the timestamp of the file changes.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	$(info Building Everest API server for $(GOOS)/$(GOARCH) with CGO_ENABLED=$(CGO_ENABLED))
	go build -v $(SERVER_BUILD_TAGS) $(SERVER_GC_FLAGS) -ldflags "$(SERVER_LD_FLAGS)" -o "$(LOCALBIN)/everest" ./cmd/openeverest-server

.PHONY: build
build: SERVER_LD_FLAGS += -s -w
build: build-server-helper 	## Build Everest API server binary.

.PHONY: build-debug
build-debug: SERVER_BUILD_TAGS = -tags debug
build-debug: SERVER_GC_FLAGS = -gcflags=all="-N -l"
build-debug: build-server-helper	## Build Everest API server binary with debug symbols.

# Only release and RC builds have a telemetry endpoint: no other build sends
# telemetry unless TELEMETRY_URL is set at runtime. Builds that use `make rc`
# for testing, such as feature builds, run `TELEMETRY_URL= BUILD_CHANNEL=feature make rc`
# to have none, and to report their own channel if one is set at runtime.
TELEMETRY_URL ?= https://telemetry.openeverest.tech/v2/heartbeat
TELEMETRY_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/config.TelemetryURL=$(TELEMETRY_URL)' \
	-X 'github.com/openeverest/openeverest/v2/internal/config.BuildChannel=$(BUILD_CHANNEL)'

.PHONY: rc
rc: BUILD_CHANNEL ?= rc
rc: SERVER_LD_FLAGS += $(TELEMETRY_LD_FLAGS)
rc: build-server-helper	## Build Everest API server RC version.
rc: build-controller-helper	## Build Everest controller RC version.

.PHONY: release
release: BUILD_CHANNEL = release
release: SERVER_LD_FLAGS += $(TELEMETRY_LD_FLAGS)
release: build-server-helper	## Build Everest API server release version. (Use for building release only!)
release: build-controller-helper	## Build Everest controller release version. (Use for building release only!)

# openeverest, the OpenEverest CLI.
# The OpenEverest servers it supports, as the lowest and highest major.minor,
# such as 2.0 and 2.1: set both or neither. Unset, the CLI derives them from
# its own version, one minor either side, the rule while it is released with
# core (#4144).
CLI_SUPPORTED_SERVERS_LOWEST ?=
CLI_SUPPORTED_SERVERS_HIGHEST ?=
ifneq ($(CLI_SUPPORTED_SERVERS_LOWEST)$(CLI_SUPPORTED_SERVERS_HIGHEST),)
ifeq ($(shell printf '%s %s' '$(CLI_SUPPORTED_SERVERS_LOWEST)' '$(CLI_SUPPORTED_SERVERS_HIGHEST)' | grep -Ex '[0-9]+[.][0-9]+ [0-9]+[.][0-9]+'),)
$(error Set both CLI_SUPPORTED_SERVERS_LOWEST and CLI_SUPPORTED_SERVERS_HIGHEST to a major.minor such as 2.1, or neither)
endif
ifneq ($(shell printf '%s\n%s\n' '$(CLI_SUPPORTED_SERVERS_LOWEST)' '$(CLI_SUPPORTED_SERVERS_HIGHEST)' | sort -t. -k1,1n -k2,2n | head -1),$(CLI_SUPPORTED_SERVERS_LOWEST))
$(error CLI_SUPPORTED_SERVERS_LOWEST is above CLI_SUPPORTED_SERVERS_HIGHEST)
endif
endif
CLI_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/version.Version=$(RELEASE_VERSION)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.FullCommit=$(RELEASE_FULLCOMMIT)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.ProjectName=openeverest' \
	-X 'github.com/openeverest/openeverest/v2/internal/cli/skew.Lowest=$(CLI_SUPPORTED_SERVERS_LOWEST)' \
	-X 'github.com/openeverest/openeverest/v2/internal/cli/skew.Highest=$(CLI_SUPPORTED_SERVERS_HIGHEST)'
CLI_BUILD_TAGS =
CLI_GC_FLAGS =
# Where build-cli-helper writes the binary; release-cli sets it per platform.
CLI_BIN = $(LOCALBIN)/openeverest
# The GOOS/GOARCH pairs release-cli builds, as the release assets
# openeverest-<os>-<arch>, with .exe on Windows.
CLI_PLATFORMS = linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

# Helper target to build Everest CLI binary.
.PHONY: build-cli-helper
build-cli-helper: ensure-localbin
	$(info Building the openeverest CLI for $(GOOS)/$(GOARCH) with CGO_ENABLED=$(CGO_ENABLED))
	go build -v $(CLI_BUILD_TAGS) $(CLI_GC_FLAGS) -ldflags "$(CLI_LD_FLAGS)" -o "$(CLI_BIN)" ./cmd/openeverest

.PHONY: build-cli
build-cli: CLI_LD_FLAGS += -s -w
build-cli: build-cli-helper	## Build the openeverest CLI binary.

.PHONY: build-cli-debug
build-cli-debug: CLI_BUILD_TAGS = -tags debug
build-cli-debug: CLI_GC_FLAGS = -gcflags=all="-N -l"
build-cli-debug: build-cli-helper	## Build the openeverest CLI binary with debug symbols.

# openeverest-v1-to-v2, the tool that upgrades an OpenEverest v1 installation to
# v2 in place. It is removed when v1 reaches end of life (#3923).
V1_TO_V2_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/version.Version=$(RELEASE_VERSION)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.FullCommit=$(RELEASE_FULLCOMMIT)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.ProjectName=openeverest-v1-to-v2'
# Where build-v1-to-v2 writes the binary; release-v1-to-v2 sets it per platform.
V1_TO_V2_BIN = $(LOCALBIN)/openeverest-v1-to-v2
# The GOOS/GOARCH pairs release-v1-to-v2 builds, which the Release workflow
# attaches to the GitHub release of every core release.
V1_TO_V2_PLATFORMS = linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.PHONY: build-v1-to-v2
build-v1-to-v2: V1_TO_V2_LD_FLAGS += -s -w
build-v1-to-v2: ensure-localbin	## Build the openeverest-v1-to-v2 binary, which upgrades an OpenEverest v1 installation to v2.
	$(info Building openeverest-v1-to-v2 for $(GOOS)/$(GOARCH) with CGO_ENABLED=$(CGO_ENABLED))
	go build -v -ldflags "$(V1_TO_V2_LD_FLAGS)" -o "$(V1_TO_V2_BIN)" ./cmd/openeverest-v1-to-v2

.PHONY: release-v1-to-v2
release-v1-to-v2: ## Build openeverest-v1-to-v2 for every platform in V1_TO_V2_PLATFORMS, as dist/openeverest-v1-to-v2-<os>-<arch>. (Use for building release only!)
	@set -e; for platform in $(V1_TO_V2_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		$(MAKE) --no-print-directory build-v1-to-v2 GOOS=$$os GOARCH=$$arch \
			V1_TO_V2_BIN="$(CWD)/dist/openeverest-v1-to-v2-$$os-$$arch"; \
	done

UI_DIR = $(CWD)/ui
.PHONY: build-ui
build-ui:
	$(info Building Everest UI)
	$(MAKE) -C "$(UI_DIR)" init
	$(MAKE) -C "$(UI_DIR)" build OPENEVEREST_OUT_DIR="$(CWD)/public/dist"

.PHONY: release-cli
release-cli: ## Build the openeverest CLI for every platform in CLI_PLATFORMS, as dist/openeverest-<os>-<arch>, with .exe on Windows. (Use for building release only!)
	@set -e; for platform in $(CLI_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		ext=""; if [ "$$os" = windows ]; then ext=".exe"; fi; \
		$(MAKE) --no-print-directory build-cli GOOS=$$os GOARCH=$$arch \
			CLI_BIN="$(CWD)/dist/openeverest-$$os-$$arch$$ext"; \
	done

# Everest controller manager
CONTROLLER_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/version.Version=$(RELEASE_VERSION)' \
	-X 'github.com/openeverest/openeverest/v2/internal/version.FullCommit=$(RELEASE_FULLCOMMIT)'
CONTROLLER_BUILD_TAGS =
CONTROLLER_GC_FLAGS =

# Helper target to build the Everest controller manager binary.
# GOOS is forced to linux because the controller only runs inside a container.
# GOARCH is taken from the environment (defaulting to the host arch) so
# release builds can produce a binary per target architecture.
.PHONY: build-controller-helper
build-controller-helper: GOOS = linux
build-controller-helper: ensure-localbin
	$(info Building Everest controller manager for $(GOOS)/$(GOARCH) with CGO_ENABLED=$(CGO_ENABLED))
	go build -v $(CONTROLLER_BUILD_TAGS) $(CONTROLLER_GC_FLAGS) -ldflags "$(CONTROLLER_LD_FLAGS)" -o "$(LOCALBIN)/manager" ./cmd/openeverest-controller

.PHONY: build-controller
build-controller: CONTROLLER_LD_FLAGS += -s -w
build-controller: build-controller-helper	## Build Everest controller manager binary.

.PHONY: build-controller-debug
build-controller-debug: CONTROLLER_BUILD_TAGS = -tags debug
build-controller-debug: CONTROLLER_GC_FLAGS = -gcflags=all="-N -l"
build-controller-debug: build-controller-helper	## Build Everest controller manager binary with debug symbols.

.PHONY: run-controller
run-controller: ## Run the Everest controller manager from your host.
	go run ./cmd/openeverest-controller

.PHONY: vet
vet: ## Run go vet against code.
	$(call foreach_module,go vet ./...)

.PHONY: modules
modules: ## Print the directories of the Go modules, for scripts that loop over them.
	@echo $(MODULES)

.PHONY: lint-modules
lint-modules: ## Print the directories of the Go modules the linters check.
	@echo $(LINT_MODULES)

.PHONY: mod-tidy
mod-tidy: ## Run go mod tidy in every module, the tool modules included.
	set -e; for m in $(MODULES) $(TOOL_MODULES); do (cd "$$m" && GOWORK=off go mod tidy); done

.PHONY: mod-tidy-check
mod-tidy-check: ## Fail when go mod tidy would change a go.mod or go.sum.
	set -e; for m in $(MODULES) $(TOOL_MODULES); do (cd "$$m" && GOWORK=off go mod tidy -diff); done

.PHONY: docker-build
docker-build: ## Build docker image with Everest API server and controller.
	docker build -f build/package/server/Dockerfile --target openeverest -t ${IMG} .

.PHONY: docker-build-controller
docker-build-controller: build-controller ## Build docker image with Everest controller.
	docker build -f build/package/server/Dockerfile --target controller -t ${CONTROLLER_IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with Everest API server and controller.
	docker push ${IMG}

.PHONY: clean
clean:
	rm -rf "$(LOCALBIN)"/*
	rm -rf ./dist/*

##@ Test

.PHONY: test
test: setup-envtest ## Run unit tests.
# We need to ensure that /public/dist/index.html exists before running tests
# because it's embedded into the binary and missing file will cause test
# failure. We avoid touching the file if it already exists to prevent
# unnecessary rebuilds when only the timestamp of the file changes.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	KUBEBUILDER_ASSETS="$$("$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" \
	$(call foreach_module,CGO_ENABLED=1 go test -race -timeout=20m ./...)

.PHONY: test-cover
test-cover: setup-envtest ## Run unit tests and collect per-package coverage information.
# We need to ensure that /public/dist/index.html exists before running tests
# because it's embedded into the binary and missing file will cause test
# failure. We avoid touching the file if it already exists to prevent
# unnecessary rebuilds when only the timestamp of the file changes.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	KUBEBUILDER_ASSETS="$$("$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" \
	echo "mode: atomic" > cover.out
	$(call foreach_module,CGO_ENABLED=1 go test -race -timeout=20m -count=1 -coverprofile="$(CURDIR)/cover.part" -covermode=atomic ./... && tail -n +2 "$(CURDIR)/cover.part" >> "$(CURDIR)/cover.out")
	rm -f cover.part

.PHONY: test-crosscover
test-crosscover: setup-envtest ## Run unit tests and collect cross-package coverage information.
# We need to ensure that /public/dist/index.html exists before running tests
# because it's embedded into the binary and missing file will cause test
# failure. We avoid touching the file if it already exists to prevent
# unnecessary rebuilds when only the timestamp of the file changes.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	KUBEBUILDER_ASSETS="$$("$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" \
	echo "mode: atomic" > crosscover.out
	$(call foreach_module,CGO_ENABLED=1 go test -race -timeout=20m -count=1 -coverprofile="$(CURDIR)/crosscover.part" -covermode=atomic -p=1 -coverpkg=./... ./... && tail -n +2 "$(CURDIR)/crosscover.part" >> "$(CURDIR)/crosscover.out")
	rm -f crosscover.part

# CI builds the controller image once (build_images in ci.yaml) and loads it
# pre-built; SKIP_IMAGE_BUILD skips the local image build.
CONTROLLER_IMAGE_PREREQ = $(if $(SKIP_IMAGE_BUILD),,docker-build-controller)

.PHONY: test-integration-backup
test-integration-backup: $(CONTROLLER_IMAGE_PREREQ) upload-controller-image deploy-test-controller
	chainsaw test --config test/integration/.backup.yaml --set-string coreNamespace=$(TEST_CONTROLLER_NAMESPACE) test/integration/backup

.PHONY: test-integration-monitoring
test-integration-monitoring: $(CONTROLLER_IMAGE_PREREQ) upload-controller-image deploy-test-controller
	chainsaw test --config test/integration/.monitoring.yaml --set-string coreNamespace=$(TEST_CONTROLLER_NAMESPACE) test/integration/monitoring

# The openeverest-v1-to-v2 e2e suite: installs OpenEverest v1 on a kind or k3d
# cluster and upgrades it. Environment variables in test/v1tov2/README.md;
# E2E_RUN selects tests, as go test -run; E2E_TIMEOUT bounds the run (CI sets
# it below the job's timeout); E2E_GOFLAGS adds go test flags, such as -json.
E2E_TIMEOUT ?= 110m
.PHONY: test-v1-to-v2-e2e
test-v1-to-v2-e2e: ## Run the openeverest-v1-to-v2 e2e suite on kind or k3d.
	go test -tags e2e -timeout $(E2E_TIMEOUT) -count=1 -v $(E2E_GOFLAGS) $(if $(E2E_RUN),-run "$$E2E_RUN") ./test/v1tov2

# The core the openeverest-v1-to-v2 e2e suite migrates into, built from this
# checkout, in V1_TO_V2_E2E_CORE_DIR: the image of the server and the
# controller, saved as images.tar (E2E_CORE_IMAGES, which the suite loads
# into its cluster), and the chart in charts/openeverest packaged to run it,
# openeverest-<version>.tgz (E2E_CORE_CHART). The chart keeps its version
# and appVersion, the image's tag; only the server's image repository, which
# the controller's defaults to, changes, to one no registry has, so that v2
# can only run the image the suite loaded.
V1_TO_V2_E2E_CORE_DIR ?= $(LOCALBIN)/v1-to-v2-e2e-core
V1_TO_V2_E2E_CORE_REPOSITORY ?= openeverest.local/openeverest
V1_TO_V2_E2E_CORE_IMG = $(V1_TO_V2_E2E_CORE_REPOSITORY):$(shell sed -n 's/^appVersion: *"*\([^"]*\)"*$$/\1/p' $(CHART_DIR)/Chart.yaml)
.PHONY: v1-to-v2-e2e-core
v1-to-v2-e2e-core: build build-controller dev-chart ## Build the core the openeverest-v1-to-v2 e2e suite migrates into, from this checkout: image and chart.
	docker build -f build/package/server/Dockerfile --target openeverest -t $(V1_TO_V2_E2E_CORE_IMG) .
	sed 's|^    repository: ghcr.io/openeverest/openeverest$$|    repository: $(V1_TO_V2_E2E_CORE_REPOSITORY)|' \
		"$(DEV_CHART_DIR)/values.yaml" > "$(DEV_CHART_DIR)/values.yaml.e2e"
	grep -q '^    repository: $(V1_TO_V2_E2E_CORE_REPOSITORY)$$' "$(DEV_CHART_DIR)/values.yaml.e2e" \
		|| { echo "$(CHART_DIR)/values.yaml no longer names the server's image repository as this target expects" >&2; exit 1; }
	mv "$(DEV_CHART_DIR)/values.yaml.e2e" "$(DEV_CHART_DIR)/values.yaml"
	rm -rf "$(V1_TO_V2_E2E_CORE_DIR)"
	mkdir -p "$(V1_TO_V2_E2E_CORE_DIR)"
	$(HELM) package "$(DEV_CHART_DIR)" --destination "$(V1_TO_V2_E2E_CORE_DIR)"
	docker save -o "$(V1_TO_V2_E2E_CORE_DIR)/images.tar" $(V1_TO_V2_E2E_CORE_IMG)
	@echo "E2E_CORE_CHART=$$(ls "$(V1_TO_V2_E2E_CORE_DIR)"/openeverest-*.tgz) E2E_CORE_IMAGES=$(V1_TO_V2_E2E_CORE_DIR)/images.tar"

# Checks, against the live v1 releases and Plugin Hub index, that the newest
# v1 release can be upgraded by the provider releases the tool would choose.
.PHONY: test-v1-to-v2-drift
test-v1-to-v2-drift: ## Check the newest v1 release against the live Hub index.
	go test -tags drift -count=1 -v ./test/v1tov2/drift

# The compat e2e suite: installs OpenEverest with Helm on the
# $(CLUSTER_PROVIDER) test cluster, upgrades and rolls it back, and runs a
# provider built from this checkout through it. See test/compat/README.md.
# The cluster must not run OpenEverest yet. CI builds the OpenEverest image
# once and loads it pre-built; SKIP_IMAGE_BUILD skips the local build.
COMPAT_E2E_PROVIDER_IMG ?= $(IMAGE_PREFIX)/compat-e2e-provider:$(IMAGE_TAG)
COMPAT_E2E_TIMEOUT ?= 15m
SERVER_IMAGE_PREREQ = $(if $(SKIP_IMAGE_BUILD),,build-debug build-controller docker-build)

.PHONY: docker-build-compat-provider
docker-build-compat-provider: ensure-localbin ## Build the compat e2e suite's test provider image from this checkout's provider-runtime.
	CGO_ENABLED=0 GOOS=linux go build -o "$(LOCALBIN)/compat-e2e-provider/provider" ./test/compat/provider
	docker build -f test/compat/provider/Dockerfile -t $(COMPAT_E2E_PROVIDER_IMG) "$(LOCALBIN)/compat-e2e-provider"

# The suite's previous release runs this checkout's core built to need
# only COMPAT_E2E_PREVIOUS_CONTRACT, the contract version of previous: core
# refuses to start on CRDs older than its own contract version.
COMPAT_E2E_PREVIOUS_IMG ?= $(IMAGE_PREFIX)/compat-e2e-previous:$(IMAGE_TAG)
COMPAT_E2E_PREVIOUS_CONTRACT ?= 2.0.0-alpha.1
COMPAT_E2E_PREVIOUS_LD_FLAGS = -X 'github.com/openeverest/openeverest/v2/internal/upgrade.contractVersion=$(COMPAT_E2E_PREVIOUS_CONTRACT)'

.PHONY: docker-build-compat-previous
docker-build-compat-previous: ensure-localbin ## Build the compat e2e suite's previous core image, this checkout's core needing contract version COMPAT_E2E_PREVIOUS_CONTRACT.
	mkdir -p ./public/dist && [ -f ./public/dist/index.html ] || touch ./public/dist/index.html
	CGO_ENABLED=0 GOOS=linux go build -ldflags "$(COMPAT_E2E_PREVIOUS_LD_FLAGS)" \
		-o "$(LOCALBIN)/compat-e2e-previous/openeverest-server" ./cmd/openeverest-server
	CGO_ENABLED=0 GOOS=linux go build -ldflags "$(COMPAT_E2E_PREVIOUS_LD_FLAGS)" \
		-o "$(LOCALBIN)/compat-e2e-previous/openeverest-controller" ./cmd/openeverest-controller
	docker build -f test/compat/previous/Dockerfile -t $(COMPAT_E2E_PREVIOUS_IMG) "$(LOCALBIN)/compat-e2e-previous"

# The suite's controller image holds this checkout's controller built as
# COMPAT_E2E_CONTROLLER_RELEASE, a release that needs a fresh install: only
# a release's build checks the release record at startup. It runs on the
# CRDs of previous, so it needs only previous's contract version too.
COMPAT_E2E_CONTROLLER_IMG ?= $(IMAGE_PREFIX)/compat-e2e-controller:$(IMAGE_TAG)
COMPAT_E2E_CONTROLLER_RELEASE ?= 99.0.0

.PHONY: docker-build-compat-controller
docker-build-compat-controller: ensure-localbin ## Build the compat e2e suite's controller image, this checkout's controller built as release COMPAT_E2E_CONTROLLER_RELEASE.
	CGO_ENABLED=0 GOOS=linux go build -ldflags "\
		-X 'github.com/openeverest/openeverest/v2/internal/version.Version=v$(COMPAT_E2E_CONTROLLER_RELEASE)' \
		-X 'github.com/openeverest/openeverest/v2/internal/upgrade.Release=$(COMPAT_E2E_CONTROLLER_RELEASE)' \
		-X 'github.com/openeverest/openeverest/v2/internal/upgrade.upgradableFrom=' \
		$(COMPAT_E2E_PREVIOUS_LD_FLAGS)" \
		-o "$(LOCALBIN)/compat-e2e-controller/openeverest-controller" ./cmd/openeverest-controller
	docker build -f test/compat/controller/Dockerfile -t $(COMPAT_E2E_CONTROLLER_IMG) "$(LOCALBIN)/compat-e2e-controller"

.PHONY: test-compat-e2e
test-compat-e2e: $(SERVER_IMAGE_PREREQ) docker-build-compat-provider docker-build-compat-previous docker-build-compat-controller dev-chart ## Run the compat e2e suite: install, upgrade and rollback checks with a provider built from this checkout.
	$(MAKE) $(CLUSTER_PROVIDER)-upload-server-image
	$(MAKE) $(CLUSTER_PROVIDER)-load-image LOAD_IMAGE=$(COMPAT_E2E_PROVIDER_IMG)
	$(MAKE) $(CLUSTER_PROVIDER)-load-image LOAD_IMAGE=$(COMPAT_E2E_PREVIOUS_IMG)
	$(MAKE) $(CLUSTER_PROVIDER)-load-image LOAD_IMAGE=$(COMPAT_E2E_CONTROLLER_IMG)
	COMPAT_E2E_NAMESPACE="$(OPENEVEREST_NAMESPACE)" \
	COMPAT_E2E_CHART="$(DEV_CHART_DIR)" \
	COMPAT_E2E_IMAGE="$(IMG)" \
	COMPAT_E2E_PROVIDER_IMAGE="$(COMPAT_E2E_PROVIDER_IMG)" \
	COMPAT_E2E_PREVIOUS_IMAGE="$(COMPAT_E2E_PREVIOUS_IMG)" \
	COMPAT_E2E_PREVIOUS_CONTRACT="$(COMPAT_E2E_PREVIOUS_CONTRACT)" \
	COMPAT_E2E_CONTROLLER_IMAGE="$(COMPAT_E2E_CONTROLLER_IMG)" \
	COMPAT_E2E_CONTROLLER_RELEASE="$(COMPAT_E2E_CONTROLLER_RELEASE)" \
	COMPAT_E2E_HELM="$$($(TOOL) -n helm)" \
	CLUSTER_PROVIDER=$(CLUSTER_PROVIDER) \
	go test -tags e2e -timeout $(COMPAT_E2E_TIMEOUT) -count=1 -v ./test/compat

.PHONY: k3d-load-image
k3d-load-image:
	k3d image import -c everest-server-test $(LOAD_IMAGE)

.PHONY: kind-load-image
kind-load-image:
	kind load docker-image --name $(KIND_CLUSTER_NAME) $(LOAD_IMAGE)

##@ Deployment management

DB_NAMESPACES = everest
# Comma- or space-separated; the list form is for kubectl.
comma := ,
DB_NAMESPACE_LIST = $(subst $(comma), ,$(DB_NAMESPACES))
# Namespace of the dev install. Fresh installs use openeverest-system;
# installs migrated from v1 stay in everest-system.
OPENEVEREST_NAMESPACE ?= openeverest-system
# Name of the server's Service in the dev install, the chart's
# server.service.name. CI sets a non-default one, and a namespace of its own
# per run, so that a name hard-coded anywhere fails the e2e lanes.
OPENEVEREST_SERVER_SERVICE ?= openeverest-server
# The URL of the server's API inside the cluster.
OPENEVEREST_URL_IN_CLUSTER = http://$(OPENEVEREST_SERVER_SERVICE).$(OPENEVEREST_NAMESPACE).svc:8080
# Helm release name of the dev install.
OPENEVEREST_RELEASE ?= openeverest

# The api-tests read the namespace from here when it isn't set.
.PHONY: print-openeverest-namespace
print-openeverest-namespace:
	@echo $(OPENEVEREST_NAMESPACE)
# The Helm chart of OpenEverest, and the openeverest-crds chart next to it,
# which its crds/ links to.
CHART_DIR = charts/openeverest
CRDS_CHART_DIR = charts/openeverest-crds
# The copy of both that dev-chart makes, side by side as in charts/.
DEV_CHARTS_DIR ?= $(LOCALBIN)/dev-charts
DEV_CHART_DIR = $(DEV_CHARTS_DIR)/openeverest
# Extra flags for `helm upgrade --install`, e.g. --set server.apiRequestsRateLimit=200.
HELM_ARGS ?=

.PHONY: dev-chart
dev-chart: ## Copy the Helm charts in charts/openeverest and charts/openeverest-crds to DEV_CHARTS_DIR and build the first's dependencies.
	rm -rf "$(DEV_CHARTS_DIR)"
	mkdir -p "$(DEV_CHART_DIR)" "$(DEV_CHARTS_DIR)/openeverest-crds"
	@# A copy keeps the dependencies Helm downloads out of the source tree.
	@# cp -R copies the links in crds/ as links, to the copy of openeverest-crds.
	cp -R "$(CHART_DIR)/." "$(DEV_CHART_DIR)/"
	cp -R "$(CRDS_CHART_DIR)/." "$(DEV_CHARTS_DIR)/openeverest-crds/"
	$(HELM) dependency build "$(DEV_CHART_DIR)"

.PHONY: helm-install-dev
helm-install-dev: dev-chart ## Install the dev chart and image into OPENEVEREST_NAMESPACE, then create DB_NAMESPACES.
	$(info Installing OpenEverest ($(IMG)) into namespace $(OPENEVEREST_NAMESPACE) with Helm)
	$(HELM) upgrade --install $(OPENEVEREST_RELEASE) "$(DEV_CHART_DIR)" \
	--namespace $(OPENEVEREST_NAMESPACE) --create-namespace \
	--set server.image.repository=$(IMAGE_PREFIX)/$(SERVER_DEV_IMAGE_NAME) \
	--set server.image.tag=$(IMAGE_TAG) \
	--set telemetry=false \
	--set server.service.name=$(OPENEVEREST_SERVER_SERVICE) \
	--set plugin-hub.openeverest.url=$(OPENEVEREST_URL_IN_CLUSTER) \
	$(HELM_ARGS)
	kubectl rollout status deployment/openeverest-server --namespace $(OPENEVEREST_NAMESPACE) --timeout=10m
	kubectl rollout status deployment/openeverest-controller --namespace $(OPENEVEREST_NAMESPACE) --timeout=10m
	@for ns in $(DB_NAMESPACE_LIST); do \
		kubectl create namespace "$$ns" --dry-run=client -o yaml | kubectl apply -f -; \
	done

DEPLOY_HELM_ARGS = \
	--set server.apiRequestsRateLimit=500 \
	--set server.initialAdminPassword=admin

.PHONY: deploy
deploy: ## Deploy OpenEverest to the K8S cluster with Helm, from the chart in charts/openeverest.
	$(MAKE) helm-install-dev HELM_ARGS="$(DEPLOY_HELM_ARGS) $(HELM_ARGS)"
	$(MAKE) expose

# Test cluster runtime: k3d locally, kind on CI (containerized runners).
CLUSTER_PROVIDER ?= k3d

DEPLOY_ALL_DEPS := build-ui build-debug build-controller-debug docker-build
DEPLOY_ALL_DEPS += build-cli-debug
DEPLOY_ALL_DEPS += $(CLUSTER_PROVIDER)-upload-server-image deploy
.PHONY: deploy-all
deploy-all: $(DEPLOY_ALL_DEPS) ## Helper to build Everest and its dependencies and deploy to the $(CLUSTER_PROVIDER) test cluster.

.PHONY: undeploy
undeploy: ## Delete DB_NAMESPACES, then uninstall OpenEverest from OPENEVEREST_NAMESPACE.
	@# The database namespaces go first, while the controller still runs to
	@# release its in-use finalizers; the chart's pre-delete hook refuses otherwise.
	$(if $(strip $(DB_NAMESPACE_LIST)),kubectl delete namespace $(DB_NAMESPACE_LIST) --ignore-not-found --wait)
	$(HELM) uninstall $(OPENEVEREST_RELEASE) --namespace $(OPENEVEREST_NAMESPACE) --ignore-not-found --wait
	kubectl delete namespace $(OPENEVEREST_NAMESPACE) --ignore-not-found

PXC_PROVIDER_DIR ?= ../provider-percona-xtradb-cluster
PXC_PROVIDER_IMG ?= ghcr.io/openeverest/provider-percona-xtradb-cluster-dev:latest
PXC_PROVIDER_K3D_CLUSTER ?= everest-server-test
PXC_PROVIDER_NAMESPACE ?= provider-system
PXC_PROVIDER_CHART_DIR ?= $(PXC_PROVIDER_DIR)/charts/provider-percona-xtradb-cluster
.PHONY: deploy-pxc-provider
deploy-pxc-provider: ## Build + Helm-install the PXC provider into the test cluster (needs the provider repo checked out at PXC_PROVIDER_DIR).
	$(info Building and Helm-installing the PXC provider from $(PXC_PROVIDER_DIR))
	$(MAKE) -C "$(PXC_PROVIDER_DIR)" docker-build IMG=$(PXC_PROVIDER_IMG)
	$(MAKE) $(CLUSTER_PROVIDER)-upload-pxc-provider-image
	# Install the provider the way users do: on top of an already deployed
	# Everest, in a namespace of its own, told where core is through the
	# chart values openeverest.namespace and openeverest.url (#4203).
	# OpenEverest CRDs come only from core (this checkout); the PXC
	# operator CRDs come from the chart's pxc-operator dependency. Do not use the
	# provider's `install-crds`: it applies the OpenEverest CRDs pinned in the
	# provider's go.mod, which conflict with core's as soon as main changes a CRD.
	$(HELM) repo add percona https://percona.github.io/percona-helm-charts/
	$(HELM) dependency build "$(PXC_PROVIDER_CHART_DIR)"
	$(HELM) upgrade --install provider-percona-xtradb-cluster "$(PXC_PROVIDER_CHART_DIR)" \
		--create-namespace \
		--namespace $(PXC_PROVIDER_NAMESPACE) \
		--set openeverest.namespace=$(OPENEVEREST_NAMESPACE) \
		--set openeverest.url=$(OPENEVEREST_URL_IN_CLUSTER) \
		--set image.repository=$(firstword $(subst :, ,$(PXC_PROVIDER_IMG))) \
		--set image.tag=$(lastword $(subst :, ,$(PXC_PROVIDER_IMG))) \
		--set image.pullPolicy=Never \
		--set operator.replicaCount=1 \
		--wait --timeout 5m

E2E_TEST_PROVIDER_IMG ?= openeverest/e2e-test-provider:dev
.PHONY: docker-build-e2e-test-provider
docker-build-e2e-test-provider: ensure-localbin ## Build the release lane's lightweight backup/restore test provider image.
	mkdir -p "$(LOCALBIN)/e2e-test-provider"
	CGO_ENABLED=0 GOOS=linux go build -o "$(LOCALBIN)/e2e-test-provider/provider" ./test/e2e-provider
	docker build -f test/e2e-provider/Dockerfile -t $(E2E_TEST_PROVIDER_IMG) "$(LOCALBIN)/e2e-test-provider"

.PHONY: deploy-e2e-test-provider
deploy-e2e-test-provider: docker-build-e2e-test-provider ## Build and deploy the lightweight test provider into the test cluster.
	$(MAKE) $(CLUSTER_PROVIDER)-upload-e2e-test-provider-image
	kubectl create namespace provider-e2e --dry-run=client -o yaml | kubectl apply -f -
	kubectl apply -f test/e2e-provider/manifest.yaml
	kubectl set image deployment/core-e2e-test provider=$(E2E_TEST_PROVIDER_IMG) --namespace=provider-e2e
	kubectl rollout status deployment/core-e2e-test --namespace=provider-e2e --timeout=5m

.PHONY: k3d-upload-e2e-test-provider-image
k3d-upload-e2e-test-provider-image:
	k3d image import -c $(PXC_PROVIDER_K3D_CLUSTER) $(E2E_TEST_PROVIDER_IMG)

.PHONY: kind-upload-e2e-test-provider-image
kind-upload-e2e-test-provider-image:
	kind load docker-image --name $(KIND_CLUSTER_NAME) $(E2E_TEST_PROVIDER_IMG)

.PHONY: k3d-upload-pxc-provider-image
k3d-upload-pxc-provider-image:
	k3d image import -c $(PXC_PROVIDER_K3D_CLUSTER) $(PXC_PROVIDER_IMG)

.PHONY: kind-upload-pxc-provider-image
kind-upload-pxc-provider-image:
	kind load docker-image --name $(KIND_CLUSTER_NAME) $(PXC_PROVIDER_IMG)

.PHONY: expose
expose:
	kubectl patch svc -n $(OPENEVEREST_NAMESPACE) $(OPENEVEREST_SERVER_SERVICE) --type=merge \
	-p '{"spec": {"type": "NodePort", "ports": [{"name": "http", "port": 8080, "protocol": "TCP", "targetPort": 8080, "nodePort": 30080}]}}'

.PHONY: k3d-cluster-up
k3d-cluster-up: ## Create a K8S cluster for testing.
	$(info Creating K3D cluster for testing)
	k3d cluster create --config ./dev/k3d_config.yaml

.PHONY: k3d-cluster-down
k3d-cluster-down: ## Destroy the K8S cluster for testing.
	$(info Destroying K3D test cluster)
	k3d cluster delete --config ./dev/k3d_config.yaml

.PHONY: k3d-cluster-reset
k3d-cluster-reset: k3d-cluster-down k3d-cluster-up ## Reset the K8S cluster for testing.

.PHONY: k3d-upload-server-image
k3d-upload-server-image: ## Upload the Everest API server image to the testing k3d cluster.
	$(info Uploading Everest API server image=$(IMG) to K3D testing cluster)
	k3d image import -c everest-server-test $(IMG)

.PHONY: k3d-upload-controller-image
k3d-upload-controller-image: ## Upload the Everest controller image to the testing k3d cluster.
	$(info Uploading Everest controller image=$(CONTROLLER_IMG) to K3D testing cluster)
	k3d image import -c everest-server-test $(CONTROLLER_IMG)

.PHONY: upload-controller-image
upload-controller-image: $(CLUSTER_PROVIDER)-upload-controller-image ## Upload the controller image to the $(CLUSTER_PROVIDER) test cluster.

KIND_CLUSTER_NAME = everest-server-test

.PHONY: kind-cluster-up
kind-cluster-up: ## Create a kind cluster for testing.
	$(info Creating kind cluster for testing)
	kind create cluster --config ./dev/kind_config.yaml --wait 120s

.PHONY: kind-cluster-down
kind-cluster-down: ## Destroy the kind test cluster.
	$(info Destroying kind test cluster)
	kind delete cluster --name $(KIND_CLUSTER_NAME)

.PHONY: kind-upload-server-image
kind-upload-server-image: ## Upload the Everest API server image to the testing kind cluster.
	$(info Uploading Everest API server image=$(IMG) to kind testing cluster)
	kind load docker-image --name $(KIND_CLUSTER_NAME) $(IMG)

.PHONY: kind-upload-controller-image
kind-upload-controller-image: ## Upload the Everest controller image to the testing kind cluster.
	$(info Uploading Everest controller image=$(CONTROLLER_IMG) to kind testing cluster)
	kind load docker-image --name $(KIND_CLUSTER_NAME) $(CONTROLLER_IMG)

.PHONY: cert
cert:                   ## Create dev TLS certificates.
	mkcert -install
	mkcert -cert-file=dev-cert.pem -key-file=dev-key.pem everest everest.localhost 127.0.0.1

##@ Development with Tilt

.PHONY: k3d-cluster-up-dev
k3d-cluster-up-dev:     ## Create a K8S cluster for Tilt development (no port conflicts).
	@if ! k3d cluster list | grep -q "everest-dev"; then \
		echo "Creating K3D cluster for Tilt development"; \
		k3d cluster create --config ./dev/k3d_config.dev.yaml; \
	else \
		echo "K3D cluster everest-dev already exists"; \
	fi

.PHONY: k3d-cluster-down-dev
k3d-cluster-down-dev:   ## Destroy the K8S cluster for Tilt development.
	@if k3d cluster list | grep -q "everest-dev"; then \
		echo "Destroying K3D dev cluster"; \
		k3d cluster delete --config ./dev/k3d_config.dev.yaml; \
	else \
		echo "K3D cluster everest-dev does not exist"; \
	fi

.PHONY: dev-up
dev-up: k3d-cluster-up-dev  ## Create k3d cluster for Tilt development and start Tilt.
	tilt up -f dev/Tiltfile

.PHONY: dev-down
dev-down:               ## Stop Tilt (keeps cluster running for later reuse).
	tilt down -f dev/Tiltfile

.PHONY: dev-destroy
dev-destroy: k3d-cluster-down-dev ## Destroy the k3d cluster.

##@ GitHub PR

.PHONY: prepare-pr
prepare-pr: generate ## Prepare code for pushing to GitHub PR.

.PHONY: generate-crds-deepcopy
generate-crds-deepcopy: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	$(call foreach_module,GOWORK=off "$(CONTROLLER_GEN)" object:headerFile="$(CURDIR)/hack/boilerplate.go.txt" paths="./...")

# Both generators below write manifests that generate-contract stamps with the
# contract version, so each runs it after, to put the stamps back. The preset
# CRDs embed the Instance spec; preset-crds drops the rules on it that read
# oldSelf, since nothing reconciles from a preset, and its defaults, which
# clients would copy from a preset into every Instance.
.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	GOWORK=off "$(CONTROLLER_GEN)" rbac:roleName=manager-role webhook paths="./..."
	cd api && GOWORK=off "$(CONTROLLER_GEN)" crd:allowDangerousTypes=true paths="./..." output:crd:artifacts:config=crds
	go run ./hack/preset-crds \
		api/crds/core.openeverest.io_instancepresets.yaml \
		api/crds/core.openeverest.io_clusterinstancepresets.yaml
	@# api/crds/Kustomization lists exactly the CRDs controller-gen wrote:
	@# before the api module, kubebuilder's bases/ entry did that. It is named
	@# Kustomization, which kustomize reads and kubectl apply -f skips, so that
	@# kubectl apply -f api/crds applies the CRDs and nothing else.
	@# One line: make hands a backslash-newline to the shell, and perl would read the backslash.
	@cd api/crds && perl -i -e 'my %disk = map { $$_ => 1 } glob "*.yaml"; my %listed; while (<>) { my ($$f) = /^- (\S+)$$/; my $$keep = !defined $$f || $$disk{$$f}; $$listed{$$f} = 1 if defined $$f && $$keep; print if $$keep; print map { "- $$_\n" } grep { !$$listed{$$_} } sort keys %disk if eof }' Kustomization
	go run ./hack/gen-contract

.PHONY: generate-backupstorageclasses
generate-backupstorageclasses: controller-gen ## Generate the built-in BackupStorageClasses from their Go types.
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	GOWORK=off "$(CONTROLLER_GEN)" crd paths=./hack/gen-backupstorageclasses/_schema output:crd:dir="$$tmp" && \
	go run ./hack/gen-backupstorageclasses -crd-dir "$$tmp" -out config/backupstorageclasses
	go run ./hack/gen-contract

# generate-chart writes the files of the Helm chart that come from config/: the
# CRDs, the controller's RBAC and the built-in BackupStorageClasses. Helm reads
# no file outside the chart, and the templates add to what config/ holds, so
# they are generated, and CI fails when they drift. generate runs it after
# generate-contract, which stamps the manifests it reads. See hack/gen-chart.
.PHONY: generate-chart
generate-chart: kustomize ## Generate the chart's CRDs, controller RBAC and built-in BackupStorageClasses from config/.
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
	mkdir "$$tmp/crd" "$$tmp/rbac" "$$tmp/backupstorageclasses" && \
	"$(KUSTOMIZE)" build config/crd --output "$$tmp/crd" && \
	"$(KUSTOMIZE)" build config/rbac --output "$$tmp/rbac" && \
	"$(KUSTOMIZE)" build config/backupstorageclasses --output "$$tmp/backupstorageclasses" && \
	go run ./hack/gen-chart -chart $(CHART_DIR) -crds "$$tmp/crd" -rbac "$$tmp/rbac" -backupstorageclasses "$$tmp/backupstorageclasses"

# generate lists it after every generator whose output the contract fingerprint covers.
.PHONY: generate-contract
generate-contract: ## Work out the contract version from the contract artifacts and api/contract/releases, and stamp it on the manifests core ships.
	go run ./hack/gen-contract

# The branch a release would be cut from: CI passes the base branch of the
# pull request, so that a patch release of release-X.Y keeps the contract.
CONTRACT_BRANCH ?= $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null)

.PHONY: check-contract-release
check-contract-release: ## Check that a patch release cut from CONTRACT_BRANCH (default: the current branch) keeps the contract of the latest release.
	go run ./hack/gen-contract -check-release -branch "$(CONTRACT_BRANCH)"

.PHONY: contract-diff
contract-diff: ## Show how the contract changed since REF (default: the tag of the latest release). INPUT=<name> for one input, RAW=1 for the bytes each digest hashes.
	@go run ./hack/gen-contract diff $(if $(REF),-ref "$(REF)") $(if $(INPUT),-input "$(INPUT)") $(if $(RAW),-raw)

##@ Kustomize Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy-controller
deploy-controller: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${CONTROLLER_IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy-controller
undeploy-controller: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: build-installer
build-installer: manifests kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

# The namespace deploy-test-controller deploys the controller into: the one
# config/default sets, from which it also derives the webhook certificate's
# names. The chainsaw suites read it as the binding $values.coreNamespace.
TEST_CONTROLLER_NAMESPACE := $(shell sed -n 's/^namespace: *//p' config/default/kustomization.yaml)

.PHONY: deploy-test-controller
deploy-test-controller: manifests kustomize deploy-cert-manager
	cd config/test && "$(KUSTOMIZE)" edit set image controller=${CONTROLLER_IMG}
	"$(KUSTOMIZE)" build config/crd | kubectl apply -f -
	kubectl wait --for condition=established --timeout=30s crd backupstorageclasses.backup.openeverest.io
	"$(KUSTOMIZE)" build config/test | kubectl apply -f -
	kubectl delete pod -n $(TEST_CONTROLLER_NAMESPACE) -l control-plane=controller-manager
	$(MAKE) wait-test-controller

.PHONY: wait-test-controller
wait-test-controller: # Wait for the test controller deployment to be available.
	kubectl wait --for=condition=available --timeout=60s deploy/openeverest-controller-manager -n $(TEST_CONTROLLER_NAMESPACE)

##@ Dependencies

.PHONY: controller-gen
controller-gen: ensure-localbin ## Download controller-gen locally if necessary. If wrong version is installed, it will be overwritten.
	test -s "$(LOCALBIN)/controller-gen" && "$(LOCALBIN)/controller-gen" --version | grep -q $(CONTROLLER_TOOLS_VERSION) || \
	GOBIN="$(LOCALBIN)" go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

# KUBEBUILDER_VERSION is the kubebuilder that last wrote PROJECT, so that a
# scaffold doesn't rewrite what another version writes differently.
KUBEBUILDER_VERSION ?= v$(shell sed -n 's/^cliVersion: //p' PROJECT)
KUBEBUILDER ?= $(LOCALBIN)/kubebuilder

.PHONY: kubebuilder
kubebuilder: ensure-localbin ## Download kubebuilder locally if necessary.
	$(call go-install-tool,$(KUBEBUILDER),sigs.k8s.io/kubebuilder/v4,$(KUBEBUILDER_VERSION))

.PHONY: kustomize
kustomize: ensure-localbin ## Download kustomize locally if necessary.
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: ensure-localbin ## Download setup-envtest locally if necessary.
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: deploy-cert-manager
deploy-cert-manager: # Install cert-manager used by controller webhook.
	kubectl apply -f https://github.com/cert-manager/cert-manager/releases/latest/download/cert-manager.yaml
	kubectl wait --for=condition=available --timeout=120s deployment/cert-manager -n cert-manager
	kubectl wait --for=condition=available --timeout=120s deployment/cert-manager-webhook -n cert-manager
	kubectl wait --for=condition=available --timeout=120s deployment/cert-manager-cainjector -n cert-manager

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist.
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef
