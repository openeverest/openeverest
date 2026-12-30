TEST_ROOT=$(shell dirname $(realpath $(firstword $(MAKEFILE_LIST))))
##@ General
.PHONY: default
default: help

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Environment preparation

.PHONY: init
init:     ## Install tests dependencies.
	$(info Installing dependencies)
	pnpm install
	#npm ci
	# Tests only use the page fixture on chromium; skip firefox/webkit/ffmpeg.
	npx playwright install chromium-headless-shell

.PHONY: generate-types
generate-types: ## Generate TypeScript types from the OpenAPI spec (api/openapi/http-api.yaml).
	pnpm install
	pnpm generate-types

CI_INIT_DEPS := init create-test-users
CI_INIT_DEPS += deploy-seaweedfs create-test-manifests
.PHONY: ci-init
ci-init: $(CI_INIT_DEPS) 	## Prepare environment for running tests.

OPENEVEREST_CLI=$(TEST_ROOT)/../bin/openeverest
# The namespace core is installed into: by default the one `make deploy`
# installs into. Exported, so that the CLI finds core there and the tests
# read it: they never name a namespace of core's themselves.
ifeq ($(origin OPENEVEREST_NAMESPACE),undefined)
OPENEVEREST_NAMESPACE := $(shell $(MAKE) -s --no-print-directory -C $(TEST_ROOT)/.. print-openeverest-namespace)
endif
export OPENEVEREST_NAMESPACE
.PHONY: create-test-users
create-test-users: ## Create test users and add everest_ci user to admin role.
	$(info Creating test users in Everest)
	$(OPENEVEREST_CLI) accounts create -u test -p password
	$(OPENEVEREST_CLI) accounts create -u everest_ci -p password
	kubectl patch configmap openeverest-rbac -n $(OPENEVEREST_NAMESPACE) --patch "$$(kubectl get configmap openeverest-rbac -n $(OPENEVEREST_NAMESPACE) -o json | jq '.data["policy.csv"] += "\ng, everest_ci, role:admin"' | jq '{data: { "policy.csv": .data["policy.csv"] } }')"
	kubectl get configmap openeverest-rbac -n $(OPENEVEREST_NAMESPACE) -ojsonpath='{.data.policy\.csv}'

SEAWEEDFS_RESOURCE=$(TEST_ROOT)/../dev/resources/seaweedfs.yaml
.PHONY: deploy-seaweedfs
deploy-seaweedfs:
	$(info Deploying SeaweedFS to the test cluster)
	kubectl apply -f $(SEAWEEDFS_RESOURCE)
	if ! kubectl wait deploy/seaweedfs --for=condition=Available -n seaweedfs --timeout=600s; then \
		echo "❌ SeaweedFS deployment did not become ready in time"; \
		echo "🔎 Deployment YAML:"; \
		kubectl get deploy seaweedfs -n seaweedfs -o yaml || true; \
		echo "🔎 Pods:"; \
		kubectl get pods -n seaweedfs -o wide || true; \
		echo "🔎 Events:"; \
		kubectl get events -n seaweedfs --sort-by=.lastTimestamp || true; \
		exit 1; \
    fi

TEST_PROVIDER_RESOURCE=$(TEST_ROOT)/manifests/test-provider.yaml
TEST_PRESET_RESOURCE=$(TEST_ROOT)/manifests/test-preset.yaml
TEST_BACKUP_CLASS_RESOURCE=$(TEST_ROOT)/manifests/test-backup-class.yaml
TEST_MONITORING_CLASS_RESOURCE=$(TEST_ROOT)/manifests/test-monitoring-class.yaml
.PHONY: create-test-manifests
create-test-manifests:
	$(info Deploying test provider and preset)
	kubectl apply -f $(TEST_PROVIDER_RESOURCE)
	kubectl apply -f $(TEST_BACKUP_CLASS_RESOURCE)
	kubectl apply -f $(TEST_MONITORING_CLASS_RESOURCE)
	kubectl apply -f $(TEST_PRESET_RESOURCE)

.PHONY: cleanup-test-manifests
cleanup-test-manifests:
	$(info Cleaning up test provider and preset)
	kubectl delete -f $(TEST_PRESET_RESOURCE) --ignore-not-found=true
	kubectl delete -f $(TEST_PROVIDER_RESOURCE) --ignore-not-found=true
	kubectl delete -f $(TEST_BACKUP_CLASS_RESOURCE) --ignore-not-found=true
	kubectl delete -f $(TEST_MONITORING_CLASS_RESOURCE) --ignore-not-found=true

##@ Development

.PHONY: lint
lint:               ## Run linter typescript checks.
	npm run lint:ts && npm run typecheck && echo 'Lint OK'

.PHONY: lint-fix
lint-fix:           ## Fix linter errors where possible.
	npx eslint --fix .

##@ Test

# Set a particular test, e.g. make test TEST=database-cluster.spec.ts
PROJECT = api-tests
FLAGS =
.PHONY: test
test:               ## Run all tests.
	@{ \
  	set -xe ;\
	export CI_USER="everest_ci" ;\
	export CI_PASSWORD="password" ;\
	export TEST_USER="test" ;\
	export TEST_PASSWORD="password" ;\
	projects=$$(echo $(PROJECT) | tr ',' ' ') ;\
	cmd_proj="" ;\
	for project in $${projects} ; do \
	  cmd_proj="$${cmd_proj} --project=$${project}" ;\
	done ;\
	npx playwright test --config=./playwright.config.ts $${cmd_proj} $${FLAGS};\
	}
