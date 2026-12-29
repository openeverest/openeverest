HELM ?= helm
GO ?= go

# values to override
IMAGE_PREFIX ?= ghcr.io/openeverest
SERVER_IMAGE_NAME ?= openeverest
TELEMETRY ?= true
VERSION ?= 2.0.0-dev.2
CHART_VERSION ?= $(VERSION)

# The root of the OpenEverest repository, which holds this chart.
REPO_ROOT := $(abspath $(CURDIR)/../..)

.PHONY: prepare-chart
prepare-chart:
	CHART_FILES="Chart.yaml ./charts/openeverest-crds/Chart.yaml"; \
	for chart in $$CHART_FILES; do \
		yq eval -i '.version = "${CHART_VERSION}"' $$chart; \
		yq eval -i '.appVersion = "${VERSION}"' $$chart; \
	done
	yq eval -i '.server.image.repository = "$(IMAGE_PREFIX)/$(SERVER_IMAGE_NAME)"' values.yaml
	yq eval -i '.upgrade.check.image.repository = "$(IMAGE_PREFIX)/$(SERVER_IMAGE_NAME)"' charts/openeverest-crds/values.yaml
	yq eval -i '.telemetry.enabled = $(TELEMETRY)' values.yaml
	yq eval -i '(.dependencies[] | select(.name == "openeverest-crds")).version = "${CHART_VERSION}"' Chart.yaml
	$(MAKE) annotate-chart UPGRADE_CHECK=$(UPGRADE_CHECK)
	$(MAKE) deps
	

# UPGRADE_CHECK=true also records the annotations in the openeverest-crds chart,
# whose upgrade check (templates/check-upgrade.tpl) then refuses an in-place
# upgrade from a release openeverest.io/upgradable-from doesn't list. Only a
# release sets it: `make release` does, and the release workflow passes it to
# `make release-dev` for a pre-release. Feature builds, which also run
# release-dev, are left unchecked.
UPGRADE_CHECK ?= false

.PHONY: annotate-chart
annotate-chart: ## Record the core release and the compatibility window of its CRDs in Chart.yaml annotations; with UPGRADE_CHECK=true, in the openeverest-crds chart's too.
	CHART_FILE=Chart.yaml \
	CRD_DIR=charts/openeverest-crds/templates \
	VERSION=$(VERSION) \
	bash scripts/annotate-chart.sh
	@if [ "$(UPGRADE_CHECK)" = "true" ]; then \
		CHART_FILE=charts/openeverest-crds/Chart.yaml \
		CRD_DIR=charts/openeverest-crds/templates \
		VERSION=$(VERSION) \
		bash scripts/annotate-chart.sh; \
	fi

.PHONY: check-bundled-compat
check-bundled-compat: ## Refuse a chart whose locked OCI dependencies are outside the compatibility window in its Chart.yaml annotations.
	$(GO) run -C $(REPO_ROOT) ./hack/bundled-compat-check -chart $(CURDIR)

.PHONY: release-crds
release-crds:
	VERSION=$(VERSION) \
	$(MAKE) release -C charts/openeverest-crds


.PHONY: release
release: UPGRADE_CHECK = true
release: release-crds
release: prepare-chart

.PHONY: release-dev
release-dev: SERVER_IMAGE_NAME := openeverest-dev
release-dev: TELEMETRY=false
release-dev: release-crds
release-dev: prepare-chart

.PHONY: add-repos
add-repos:
	$(HELM) version
	$(HELM) repo add prometheus-community https://prometheus-community.github.io/helm-charts
	$(HELM) repo add vm https://victoriametrics.github.io/helm-charts
	$(HELM) repo add percona https://percona.github.io/percona-helm-charts/

.PHONY: deps
deps: add-repos
	$(HELM) dependency update .
	$(HELM) dependency update ./charts/pmm3

# Like 'deps' but uses the lock file without updating repo indices — fast when .tgz files are cached.
.PHONY: deps-build
deps-build: add-repos
	$(HELM) dependency build .
	$(HELM) dependency build ./charts/pmm3

.PHONY: docs-gen
docs-gen:
	docker run --rm -v "$(PWD)/:/helm-docs" -u $(shell id -u) jnorwood/helm-docs:v1.14.2

# The chart installs into any namespace. Its tests render it in one that no
# example uses, so that a template that names a namespace fails them.
RENDER_TEST_NAMESPACE ?= oe-render-test

.PHONY: test
test:
	@for values in values.yaml test/test-values.yaml; do \
		echo "Rendering the chart in $(RENDER_TEST_NAMESPACE) with $$values"; \
		out=$$($(HELM) template test . --namespace $(RENDER_TEST_NAMESPACE) -f $$values 2>/dev/null) || \
			{ $(HELM) template test . --namespace $(RENDER_TEST_NAMESPACE) -f $$values >/dev/null; exit 1; }; \
		if echo "$$out" | grep -nE '^[[:space:]]*namespace: "?(open)?everest-system"?$$'; then \
			echo "The chart puts objects in a fixed namespace instead of the release's"; exit 1; \
		fi; \
	done

HELM_UNITTEST_VERSION ?= v1.0.3
HELM_PLUGINS_DIR ?= $(REPO_ROOT)/bin/helm-plugins

.PHONY: test-unit
test-unit: helm-unittest ## Run the chart's helm-unittest suites (tests/) and those under test/chart at the repository root.
	HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) unittest $(CURDIR) $(REPO_ROOT)/test/chart/upgrade-check $(REPO_ROOT)/test/chart/v1-check

.PHONY: helm-unittest
helm-unittest: ## Install the helm-unittest plugin into bin/helm-plugins at the repository root.
	@HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) plugin list | grep -q '^unittest' || \
		HELM_PLUGINS=$(HELM_PLUGINS_DIR) $(HELM) plugin install https://github.com/helm-unittest/helm-unittest --version $(HELM_UNITTEST_VERSION)

# `make generate-chart` at the repository root writes the links in crds/ with
# the CRDs. link-crds recreates them in a copy of the chart that lost them, such
# as the one everestctl embeds: embed.FS has no symlinks.
.PHONY: link-crds
link-crds:
	@mkdir -p crds
	@# Drop the links to CRDs that generate-chart no longer writes.
	@find crds -maxdepth 1 -type l -name '*.yaml' -delete
	@for crd in charts/openeverest-crds/templates/*.yaml; do \
		ln -sf "../$${crd}" crds/; \
		echo "Linked $$crd → crds/"; \
	done

# The CRDs, the controller RBAC and the built-in BackupStorageClasses come from
# config/: `make generate-chart` at the repository root writes them, and
# `make generate` runs it.
.PHONY: prepare-pr
prepare-pr:
	$(MAKE) deps
	$(MAKE) docs-gen
	$(MAKE) -C $(REPO_ROOT) generate-chart
