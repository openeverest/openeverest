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

package namespaces

import (
	"context"
	"fmt"
	"slices"
	"strings"

	olmv1alpha1 "github.com/operator-framework/api/pkg/operators/v1alpha1"
	operatorUtils "github.com/percona/everest-operator/utils"
	"github.com/spf13/cobra"
	v1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/cli"
	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
)

// ShouldAskOperators reports whether the user should be prompted to choose
// database operators: true only if none of the --operator.* flags were
// explicitly set and the wizard isn't skipped.
func ShouldAskOperators(cmd *cobra.Command, skipWizard bool) bool {
	return !cmd.Flags().Lookup(cli.FlagOperatorMongoDB).Changed &&
		!cmd.Flags().Lookup(cli.FlagOperatorPostgresql).Changed &&
		!cmd.Flags().Lookup(cli.FlagOperatorXtraDBCluster).Changed &&
		!cmd.Flags().Lookup(cli.FlagOperatorMySQL).Changed &&
		!skipWizard
}

// ParseNamespaceNames parses a comma-separated namespaces string.
// It returns a list of namespaces.
// Note: namespace names are not validated.
// Use validateNamespaceNames to validate them.
func ParseNamespaceNames(namespaces string) []string {
	result := []string{}
	for ns := range strings.SplitSeq(namespaces, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}

		if !slices.Contains(result, ns) {
			result = append(result, ns)
		}
	}

	return result
}

// validateNamespaceNames validates a list of namespaces parsed by ParseNamespaceNames.
// It validates the names to be:
// - RFC-1035 compatible
// - not reserved by Everest core.
func validateNamespaceNames(nsList []string, systemNamespace string) error {
	if len(nsList) == 0 {
		return ErrNamespaceListEmpty
	}

	for _, ns := range nsList {
		if ns == systemNamespace ||
			ns == common.MonitoringNamespace ||
			ns == kubernetes.OLMNamespace {
			return ErrNamespaceReserved(ns)
		}

		if err := operatorUtils.ValidateRFC1035(ns, "namespace name"); err != nil {
			return err
		}
	}
	return nil
}

// isManagedByEverest checks if the namespace is managed by Everest.
func isManagedByEverest(ns *v1.Namespace) bool {
	val, ok := ns.GetLabels()[common.ManagedNamespaceLabel]
	return ok && val == common.ManagedNamespaceValue
}

// Returns: [exists, managedByEverest, error].
func namespaceExists(
	ctx context.Context,
	k kubernetes.KubernetesConnector,
	namespace string,
) (bool, bool, error) {
	ns, err := k.GetNamespace(ctx, types.NamespacedName{Name: namespace})
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("cannot check if namespace exists: %w", err)
	}
	return true, isManagedByEverest(ns), nil
}

func ensureNoOperatorsRemoved(
	subscriptions []olmv1alpha1.Subscription,
	installPG, installPXC, installPSMDB bool,
) bool {
	for _, subscription := range subscriptions {
		switch subscription.GetName() {
		case common.PostgreSQLOperatorName:
			if !installPG {
				return false
			}
		case common.MongoDBOperatorName:
			if !installPSMDB {
				return false
			}
		case common.MySQLOperatorName:
			if !installPXC {
				return false
			}
		default:
			continue
		}
	}
	return true
}
