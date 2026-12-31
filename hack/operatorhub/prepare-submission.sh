#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RELEASE_VERSION="${RELEASE_VERSION:?Set RELEASE_VERSION}"
COMMUNITY_REPO="${1:?Usage: prepare-submission.sh <community-operators-checkout>}"
BUNDLE_DIR="${2:-${ROOT_DIR}/.operatorhub/bundle}"
PACKAGE_DIR="${COMMUNITY_REPO}/operators/openeverest"
VERSION_DIR="${PACKAGE_DIR}/${RELEASE_VERSION}"
CSV_PATH="${VERSION_DIR}/manifests/openeverest.clusterserviceversion.yaml"

mkdir -p "${PACKAGE_DIR}"
rm -rf "${VERSION_DIR}"
cp -R "${BUNDLE_DIR}" "${VERSION_DIR}"

if [[ ! -f "${PACKAGE_DIR}/ci.yaml" ]]; then
  cp "${ROOT_DIR}/olm/operatorhub-ci.yaml" "${PACKAGE_DIR}/ci.yaml"
fi

previous_version="$(
  ruby -rrubygems -e '
    package_dir, release_version = ARGV
    current = Gem::Version.new(release_version)
    versions = Dir.children(package_dir).select do |entry|
      File.directory?(File.join(package_dir, entry)) &&
        Gem::Version.correct?(entry) &&
        !entry.include?("-dev") &&
        Gem::Version.new(entry) < current
    end
    puts versions.max_by { |entry| Gem::Version.new(entry) }
  ' "${PACKAGE_DIR}" "${RELEASE_VERSION}"
)"

if [[ -n "${previous_version}" ]]; then
  PREVIOUS_VERSION="${previous_version}" \
    ruby "${ROOT_DIR}/hack/operatorhub/finalize-bundle.rb" \
    "${CSV_PATH}" \
    "ghcr.io/openeverest/openeverest:${RELEASE_VERSION}" \
    "$(ruby -e 'require "yaml"; d=YAML.load_file(ARGV[0]); print d.dig("metadata","annotations","containerImage")' "${CSV_PATH}")" \
    "${ROOT_DIR}/logo.png" \
    "${ROOT_DIR}/config/samples" \
    "${previous_version}"
fi
