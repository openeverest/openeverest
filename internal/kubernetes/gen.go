// everest
// Copyright (C) 2025 Percona LLC
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kubernetes

//go:generate go tool -modfile=../../hack/tools/go.mod ifacemaker -f accounts.go -f backup_storage.go -f backup.go -f backup_class.go -f backup_storage_class.go -f backup_import.go -f configmap.go -f crd.go -f deployment.go -f instance_backup.go -f instance_restores.go -f restore.go -f kubernetes.go -f monitoring_config.go -f monitoring_class.go -f monitoring_destination.go -f monitoring_binding.go -f namespace.go -f object.go -f operator.go -f jwt.go -f oidc.go -f plugin.go -f resources.go -f secret.go -f service.go -f storage.go -f pod.go -f provider.go -f instance.go -f cluster_instance_preset.go -f instance_preset.go -f lifecycle_events.go -f workload_identity.go -s Kubernetes -i KubernetesConnector -p kubernetes -o kubernetes_interface.gen.go
