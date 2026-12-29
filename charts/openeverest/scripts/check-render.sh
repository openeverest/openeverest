#!/usr/bin/env bash
# Copyright (C) 2026 The OpenEverest Contributors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Checks the chart's output, rendered in the namespace given as the only
# argument and read from stdin, hooks and the subcharts' objects included:
#   - every namespace it names is that one, and every object but those of
#     cluster-scoped kinds names it, so that `helm template | kubectl apply`
#     puts it there too, not in kubectl's own namespace;
#   - no value, URLs included, names a fixed core namespace, openeverest-system
#     or everest-system, but the v1 guard's, which names v1's namespace on
#     purpose (openeverest.v1.systemNamespace);
#   - every object of the chart's own, not a subchart's, carries the
#     recommended labels, which openeverest.labels in _helpers.tpl sets.
set -euo pipefail

namespace=${1:?usage: check-render.sh NAMESPACE < rendered.yaml}
# The kinds of the objects the chart renders that no namespace holds.
cluster_scoped='ClusterRole|ClusterRoleBinding|ValidatingWebhookConfiguration|ValidatingAdmissionPolicy|ValidatingAdmissionPolicyBinding|BackupStorageClass|Plugin'

out=$(cat)
others=$(yq -N '.. | select(tag == "!!map" and has("namespace")) | .namespace' <<<"$out" | grep -vxF "$namespace" || true)
if [[ -n $others ]]; then
  echo "The chart names namespaces other than the release's, $namespace: ${others//$'\n'/ }" >&2
  exit 1
fi
# Comments are dropped: they may name v1's namespace to explain the guard.
# The v1 guard lets the controller get v1's Namespace by name.
fixed=$(yq -N '... comments="" |
  del(select(.kind == "ClusterRole" and .metadata.name == "openeverest-controller") | .rules[] |
    select(.resources[0] == "namespaces" and (.resourceNames | length) == 1 and .resourceNames[0] == "everest-system") |
    .resourceNames)' <<<"$out" |
  grep -E '(^|[^-a-z0-9])(open)?everest-system([^-a-z0-9]|$)' || true)
if [[ -n $fixed ]]; then
  echo "The chart names a fixed namespace instead of the release's, $namespace: ${fixed//$'\n'/ }" >&2
  exit 1
fi
unscoped=$(yq -N 'select(.kind != null and .metadata.namespace == null) | .kind + "/" + .metadata.name' <<<"$out" |
  grep -vE "^($cluster_scoped)/" || true)
if [[ -n $unscoped ]]; then
  echo "These objects name no namespace, so kubectl apply puts them in its own: ${unscoped//$'\n'/ }" >&2
  exit 1
fi
unlabelled=$(yq -N 'select(.kind != null and .metadata.labels."app.kubernetes.io/name" != "plugin-hub") |
  select((.metadata.labels // {}) as $l | ["app.kubernetes.io/name", "app.kubernetes.io/component", "app.kubernetes.io/part-of",
    "app.kubernetes.io/instance", "app.kubernetes.io/version", "app.kubernetes.io/managed-by", "helm.sh/chart"] |
    any_c(. as $k | $l | has($k) | not)) | .kind + "/" + .metadata.name' <<<"$out")
if [[ -n $unlabelled ]]; then
  echo "These objects lack some of the chart's labels (openeverest.labels): ${unlabelled//$'\n'/ }" >&2
  exit 1
fi
kustomize=$(yq -N 'select(.metadata.labels."app.kubernetes.io/managed-by" == "kustomize") | .kind + "/" + .metadata.name' <<<"$out")
if [[ -n $kustomize ]]; then
  echo "These objects say kustomize manages them: ${kustomize//$'\n'/ }" >&2
  exit 1
fi
