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
# every namespace it names is that one, and every object but those of
# cluster-scoped kinds names it, so that `helm template | kubectl apply`
# puts it there too, not in kubectl's own namespace.
set -euo pipefail

namespace=${1:?usage: check-namespaces.sh NAMESPACE < rendered.yaml}
# The kinds of the objects the chart renders that no namespace holds.
cluster_scoped='ClusterRole|ClusterRoleBinding|ValidatingWebhookConfiguration|ValidatingAdmissionPolicy|ValidatingAdmissionPolicyBinding|BackupStorageClass|Plugin'

out=$(cat)
others=$(yq -N '.. | select(tag == "!!map" and has("namespace")) | .namespace' <<<"$out" | grep -vxF "$namespace" || true)
if [[ -n $others ]]; then
  echo "The chart names namespaces other than the release's, $namespace: ${others//$'\n'/ }" >&2
  exit 1
fi
unscoped=$(yq -N 'select(.kind != null and .metadata.namespace == null) | .kind + "/" + .metadata.name' <<<"$out" |
  grep -vE "^($cluster_scoped)/" || true)
if [[ -n $unscoped ]]; then
  echo "These objects name no namespace, so kubectl apply puts them in its own: ${unscoped//$'\n'/ }" >&2
  exit 1
fi
