#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BIN_DIR="${ROOT_DIR}/.operatorhub/bin"
OPERATOR_SDK_VERSION="${OPERATOR_SDK_VERSION:-v1.42.3}"

case "$(uname -s)/$(uname -m)" in
  Darwin/arm64)
    asset="operator-sdk_darwin_arm64"
    ;;
  Darwin/x86_64)
    asset="operator-sdk_darwin_amd64"
    ;;
  Linux/aarch64|Linux/arm64)
    asset="operator-sdk_linux_arm64"
    ;;
  Linux/x86_64)
    asset="operator-sdk_linux_amd64"
    ;;
  *)
    printf 'Unsupported platform: %s/%s\n' "$(uname -s)" "$(uname -m)" >&2
    exit 1
    ;;
esac

mkdir -p "${BIN_DIR}"

gh release download "${OPERATOR_SDK_VERSION}" \
  --repo operator-framework/operator-sdk \
  --pattern "${asset}" \
  --pattern checksums.txt \
  --dir "${BIN_DIR}" \
  --clobber

expected_checksum="$(awk -v asset="${asset}" '$2 == asset { print $1 }' "${BIN_DIR}/checksums.txt")"
actual_checksum="$(shasum -a 256 "${BIN_DIR}/${asset}" | awk '{ print $1 }')"

if [[ -z "${expected_checksum}" || "${expected_checksum}" != "${actual_checksum}" ]]; then
  printf 'Operator SDK checksum mismatch\n' >&2
  exit 1
fi

mv "${BIN_DIR}/${asset}" "${BIN_DIR}/operator-sdk"
chmod 0755 "${BIN_DIR}/operator-sdk"
"${BIN_DIR}/operator-sdk" version
