#!/usr/bin/env bash
# Sets up SSO for the e2e test in ui/apps/everest/.e2e/pr/sso: deploys Dex
# (dev/resources/dex.yaml) and points OpenEverest at it.
#
# Expects the kind cluster from dev/kind_config.yaml, which maps Dex's NodePort
# to http://localhost:5556, with OpenEverest installed in OPENEVEREST_NAMESPACE.
set -euo pipefail

OPENEVEREST_NAMESPACE="${OPENEVEREST_NAMESPACE:-openeverest-system}"
ISSUER_URL="http://dex.localhost:5556/dex"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

kubectl apply -f "${REPO_ROOT}/dev/resources/dex.yaml"

# The API server must reach the issuer under the URL the browser uses, so
# resolve dex.localhost to the Dex Service inside the cluster.
corefile="$(kubectl -n kube-system get configmap coredns -o jsonpath='{.data.Corefile}')"
if ! grep -q 'rewrite name dex.localhost' <<<"${corefile}"; then
  awk '{ print } /^\.:53 \{/ { print "    rewrite name dex.localhost dex.dex.svc.cluster.local" }' \
    <<<"${corefile}" >"${TMPDIR:-/tmp}/Corefile"
  kubectl -n kube-system create configmap coredns --from-file=Corefile="${TMPDIR:-/tmp}/Corefile" \
    --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n kube-system rollout restart deployment/coredns
fi
kubectl -n kube-system rollout status deployment/coredns --timeout=2m
kubectl -n dex rollout status deployment/dex --timeout=2m

# What `openeverest settings oidc configure` does, without its reachability
# check: that runs on this host, where dex.localhost need not resolve.
# The value is the YAML the CLI writes; "\n" in the JSON patch are its newlines.
kubectl -n "${OPENEVEREST_NAMESPACE}" patch configmap openeverest-settings --type merge \
  -p '{"data":{"oidc.config":"issuerUrl: '"${ISSUER_URL}"'\nclientId: everest\nscopes:\n- openid\n- profile\n- email\n"}}'
# The API server reads the OIDC settings at startup.
kubectl -n "${OPENEVEREST_NAMESPACE}" rollout restart deployment/openeverest-server
kubectl -n "${OPENEVEREST_NAMESPACE}" rollout status deployment/openeverest-server --timeout=5m

# Dex through the kind port mapping, as the browser reaches it.
curl -fsS -o /dev/null "http://localhost:5556/dex/.well-known/openid-configuration"
echo "SSO is set up: ${ISSUER_URL}, client everest"
