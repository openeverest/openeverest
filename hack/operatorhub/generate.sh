#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUTPUT_DIR="${ROOT_DIR}/.operatorhub"
CHART_CHECKOUT="${OUTPUT_DIR}/helm-charts"
OPERATOR_SDK="${OUTPUT_DIR}/bin/operator-sdk"

RELEASE_VERSION="${RELEASE_VERSION:?Set RELEASE_VERSION to the OpenEverest version}"
CHART_REF="${CHART_REF:-openeverest-${RELEASE_VERSION}}"
PREVIOUS_VERSION="${PREVIOUS_VERSION:-}"

if [[ "${RELEASE_VERSION%%.*}" != "2" ]]; then
  printf 'OperatorHub automation currently supports OpenEverest v2 releases only\n' >&2
  exit 1
fi

case "${RELEASE_VERSION}" in
  *-dev*)
    printf 'Development snapshots are not published to OperatorHub\n' >&2
    exit 1
    ;;
  *-alpha*)
    BUNDLE_CHANNEL="${BUNDLE_CHANNEL:-alpha-v2}"
    ;;
  *-beta*|*-rc*)
    BUNDLE_CHANNEL="${BUNDLE_CHANNEL:-beta-v2}"
    ;;
  *)
    BUNDLE_CHANNEL="${BUNDLE_CHANNEL:-stable-v2}"
    ;;
esac

if [[ "${RELEASE_VERSION}" == *-* ]]; then
  IMAGE_NAME="${EVEREST_IMAGE_NAME:-openeverest-dev}"
else
  IMAGE_NAME="${EVEREST_IMAGE_NAME:-openeverest}"
fi

EVEREST_IMAGE_REPOSITORY="${EVEREST_IMAGE_REPOSITORY:-ghcr.io/openeverest/${IMAGE_NAME}}"
EVEREST_IMAGE="${EVEREST_IMAGE_REPOSITORY}:${RELEASE_VERSION}"
EVEREST_IMAGE_DIGEST="${EVEREST_IMAGE_DIGEST:-}"

if [[ -z "${EVEREST_IMAGE_DIGEST}" ]]; then
  digest="$(docker buildx imagetools inspect "${EVEREST_IMAGE}" --format '{{.Manifest.Digest}}')"
  EVEREST_IMAGE_DIGEST="${EVEREST_IMAGE_REPOSITORY}@${digest}"
fi

if [[ "${EVEREST_IMAGE_DIGEST}" != "${EVEREST_IMAGE_REPOSITORY}@"* ]] || [[ "${EVEREST_IMAGE_DIGEST}" != *@sha256:* ]]; then
  printf 'EVEREST_IMAGE_DIGEST must contain %s@sha256:...\n' "${EVEREST_IMAGE_REPOSITORY}" >&2
  exit 1
fi

if [[ ! -d "${CHART_CHECKOUT}/.git" ]]; then
  git clone --depth 1 --branch "${CHART_REF}" \
    https://github.com/openeverest/helm-charts.git "${CHART_CHECKOUT}"
else
  git -C "${CHART_CHECKOUT}" fetch --depth 1 origin "refs/tags/${CHART_REF}"
  git -C "${CHART_CHECKOUT}" checkout --detach "FETCH_HEAD"
fi

CHART_DIR="${CHART_CHECKOUT}/charts/everest"

if [[ ! -x "${OPERATOR_SDK}" ]]; then
  "${ROOT_DIR}/hack/operatorhub/install-operator-sdk.sh"
fi

helm dependency build "${CHART_DIR}"

mkdir -p "${OUTPUT_DIR}/rendered" "${OUTPUT_DIR}/bundle"
rm -f "${OUTPUT_DIR}/rendered/manifests.yaml" "${OUTPUT_DIR}/rendered/olm-input.yaml"

helm template openeverest "${CHART_DIR}" \
  --namespace openeverest-system \
  --include-crds \
  --values "${ROOT_DIR}/olm/values.yaml" \
  --set "server.image.repository=${EVEREST_IMAGE_REPOSITORY}" \
  --set "server.image.tag=${RELEASE_VERSION}" \
  --set "controller.image.repository=${EVEREST_IMAGE_REPOSITORY}" \
  --set "controller.image.tag=${RELEASE_VERSION}" \
  > "${OUTPUT_DIR}/rendered/manifests.yaml"

"${ROOT_DIR}/hack/operatorhub/filter-olm-input.rb" \
  < "${OUTPUT_DIR}/rendered/manifests.yaml" \
  > "${OUTPUT_DIR}/rendered/olm-input.yaml"
printf '\n---\n' >> "${OUTPUT_DIR}/rendered/olm-input.yaml"
cat "${ROOT_DIR}/olm/bootstrap-rbac.yaml" >> "${OUTPUT_DIR}/rendered/olm-input.yaml"

rm -rf "${OUTPUT_DIR}/bundle"

(
  cd "${OUTPUT_DIR}"
  cat rendered/olm-input.yaml | "${OPERATOR_SDK}" generate bundle \
    --version "${RELEASE_VERSION}" \
    --package openeverest \
    --channels "${BUNDLE_CHANNEL}" \
    --default-channel "${BUNDLE_CHANNEL}" \
    --kustomize-dir "${ROOT_DIR}/olm/manifests" \
    --output-dir bundle \
    --overwrite
)

"${ROOT_DIR}/hack/operatorhub/finalize-bundle.rb" \
  "${OUTPUT_DIR}/bundle/manifests/openeverest.clusterserviceversion.yaml" \
  "${EVEREST_IMAGE}" \
  "${EVEREST_IMAGE_DIGEST}" \
  "${ROOT_DIR}/logo.png" \
  "${ROOT_DIR}/config/samples" \
  "${PREVIOUS_VERSION}"

"${OPERATOR_SDK}" bundle validate "${OUTPUT_DIR}/bundle"

printf 'Generated bundle: %s\n' "${OUTPUT_DIR}/bundle"
