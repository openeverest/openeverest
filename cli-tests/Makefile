IMAGE_PREFIX ?= ghcr.io/openeverest
EVEREST_SERVER_DEV_IMAGE_NAME ?= openeverest-dev

init:               ## Install dependencies
	npm ci
	# Tests only use the page fixture on chromium; skip firefox/webkit/ffmpeg.
	npx playwright install chromium-headless-shell

install-operators:  ## Install OpenEverest to k8s with Helm
	$(MAKE) -C .. helm-install-dev \
		EVEREST_NAMESPACE=openeverest-system \
		DB_NAMESPACES=percona-everest-operators \
		IMAGE_PREFIX=$(IMAGE_PREFIX) \
		EVEREST_SERVER_DEV_IMAGE_NAME=$(EVEREST_SERVER_DEV_IMAGE_NAME)

test-cli:           ## Run all tests
	npx playwright test --project=cli

test-all-operators:       ## Run mongo operator flow tests. Requires minikube installed and /etc/hosts updated
	npx playwright test tests/flow/all-operators.spec.ts

test-mongo-operator:       ## Run mongo operator flow tests. Requires minikube installed and /etc/hosts updated
	npx playwright test tests/flow/mongodb-operator.spec.ts

test-pg-operator:       ## Run pg operator flow tests. Requires minikube installed and /etc/hosts updated
	npx playwright test tests/flow/pg-operator.spec.ts

test-pxc-operator:       ## Run pxc operator flow tests. Requires minikube installed and /etc/hosts updated
	npx playwright test tests/flow/pxc-operator.spec.ts

test-namespaces:
	npx playwright test tests/flow/namespaces.spec.ts

lint:               ## Run linter typescript checks
	npm run lint:ts && npm run typecheck && echo 'Lint OK'

lint-fix:           ## Fix linter errors where possible
	npx eslint --fix .
