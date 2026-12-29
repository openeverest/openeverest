VERSION ?= 0.0.0
# The core release these CRDs belong to, which the upgrade check
# (templates/_helpers.tpl) reads from the CRDs in the cluster.
VERSION_LABEL := openeverest.io/version
.PHONY: release
release:
	@if [ -z "$(VERSION)" ]; then \
		echo "Error: VERSION is not set."; \
		exit 1; \
	fi
	@for crd in templates/*.yaml; do \
		yq eval '.metadata.labels["$(VERSION_LABEL)"] = "$(VERSION)"' $$crd -i; \
	done

# The CRD templates are generated from config/crd: run `make generate-chart`
# at the root of the repository.
