## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

HELM ?= helm
HELM_UNITTEST_VERSION ?= v1.0.3
HELM_PLUGINS_DIR ?= $(LOCALBIN)/helm-plugins

# ---- Build ----

.PHONY: build
build: ## Build the provider-sdk CLI binary.
	go build -o $(LOCALBIN)/provider-sdk ./cmd/provider-sdk

.PHONY: install
install: ## Install the provider-sdk CLI binary to $GOPATH/bin.
	go install ./cmd/provider-sdk

.PHONY: generate
generate: ## Regenerate the committed copies of the chart templates generate writes, and their Helm test suites.
	go run ./hack/gen-compat-tests

.PHONY: test
test: ## Run unit tests.
	go test ./...

.PHONY: scaffold-e2e
scaffold-e2e: ## Scaffold a provider and generate, build and test it against this checkout's OpenEverest modules.
	hack/scaffold-e2e.sh

.PHONY: migrate-consumers
migrate-consumers: ## Run migrate on the providers and integrations hack/migrate-consumers/consumers.yaml lists, against this checkout's modules, and build them, compile their tests and vet them.
	GOWORK=off go run ./hack/migrate-consumers $(if $(ONLY),-only $(ONLY))

.PHONY: check-release
check-release: ## Check go.mod and the scaffold require a released OpenEverest, as a release must (run by the release workflow).
	go run ./hack/check-release-core

.PHONY: test-helm
test-helm: helm-unittest ## Run the helm-unittest suites of the chart templates generate writes.
	HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) unittest test/helm/openeverest-compat

.PHONY: helm-unittest
helm-unittest: ## Install the helm-unittest plugin into bin/helm-plugins.
	@HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) plugin list | grep -q '^unittest' || \
		HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) plugin install https://github.com/helm-unittest/helm-unittest --version $(HELM_UNITTEST_VERSION)
