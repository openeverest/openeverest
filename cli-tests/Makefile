IMAGE_PREFIX ?= ghcr.io/openeverest
SERVER_DEV_IMAGE_NAME ?= openeverest-dev

init:               ## Install dependencies
	npm ci
	# Tests only use the page fixture on chromium; skip firefox/webkit/ffmpeg.
	npx playwright install chromium-headless-shell

install-operators:  ## Install OpenEverest to k8s with Helm
	$(MAKE) -C .. helm-install-dev \
		OPENEVEREST_NAMESPACE=openeverest-system \
		DB_NAMESPACES=percona-everest-operators \
		IMAGE_PREFIX=$(IMAGE_PREFIX) \
		SERVER_DEV_IMAGE_NAME=$(SERVER_DEV_IMAGE_NAME)

test-cli:           ## Run all tests
	npx playwright test --project=cli

lint:               ## Run linter typescript checks
	npm run lint:ts && npm run typecheck && echo 'Lint OK'

lint-fix:           ## Fix linter errors where possible
	npx eslint --fix .
