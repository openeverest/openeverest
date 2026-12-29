// everest
// Copyright (C) 2023 Percona LLC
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

// Package rbac provides RBAC middleware utilies for the Everest API server.
package rbac

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	"github.com/openeverest/openeverest/v2/internal/plugintoken"
	"github.com/openeverest/openeverest/v2/internal/session"
)

// Everest API resource names.
const (
	ResourceBackupStorages             = "backup-storages"
	ResourceDatabaseClusters           = "database-clusters"
	ResourceDatabaseClusterBackups     = "database-cluster-backups"
	ResourceDatabaseClusterCredentials = "database-cluster-credentials"
	ResourceDatabaseClusterRestores    = "database-cluster-restores"
	ResourceDatabaseEngines            = "database-engines"
	ResourceLoadBalancerConfigs        = "load-balancer-configs"
	ResourceMonitoringInstances        = "monitoring-instances"
	ResourceNamespaces                 = "namespaces"
	ResourcePodSchedulingPolicies      = "pod-scheduling-policies"
	ResourceDataImporters              = "data-importers"
	ResourceDataImportJobs             = "data-import-jobs"
	ResourcePlugins                    = "plugins"

	// Engine Features resources.

	ResourceEngineFeaturesSplitHorizonDNSConfigs = "enginefeatures/split-horizon-dns-configs"

	// v2 multi-cluster resource names.

	ResourceClusters               = "clusters"
	ResourceProviders              = "providers"
	ResourceInstances              = "instances"
	ResourceClusterInstancePresets = "cluster-instance-presets"
	ResourceInstancePresets        = "instance-presets"
	ResourceBackupClasses          = "backup-classes"
	ResourceBackupStorageClasses   = "backup-storage-classes"
	ResourceBackups                = "backups"
	ResourceBackupImports          = "backup-imports"
	ResourceRestores               = "restores"
	ResourceConfigMaps             = "config-maps"
	ResourceSecrets                = "secrets"
	ResourceStorageClasses         = "storage-classes"

	// v2 monitoring resource names.

	ResourceMonitoringClasses      = "monitoring-classes"
	ResourceMonitoringDestinations = "monitoring-destinations"
	ResourceMonitoringBindings     = "monitoring-bindings"

	// ResourcePlatformEvents are the login and logout events. They are about
	// users, which have no resource of their own.
	ResourcePlatformEvents = "platform-events"
)

// GlobalResources is a list of all Everest API resources that are considered global.
//
//nolint:gochecknoglobals // immutable lookup table
var GlobalResources = []string{
	ResourcePodSchedulingPolicies,
	ResourceLoadBalancerConfigs,
	ResourceDataImporters,
	ResourceClusters,
	ResourcePlatformEvents,
}

// ClusterScopedResources is a list of v2 resources scoped to a cluster (but not a namespace).
var ClusterScopedResources = []string{
	ResourceNamespaces,
	ResourceProviders,
	ResourceBackupClasses,
	ResourceBackupStorageClasses,
	ResourcePlugins,
	ResourceClusterInstancePresets,
	ResourceMonitoringClasses,
	ResourceStorageClasses,
}

// ClusterNamespacedResources is a list of v2 resources scoped to cluster + namespace.
// These use the 3-segment object format: cluster/namespace/name.
var ClusterNamespacedResources = []string{
	ResourceInstances,
	ResourceInstancePresets,
	ResourceBackups,
	ResourceBackupImports,
	ResourceRestores,
	ResourceBackupStorages,
	ResourceConfigMaps,
	ResourceSecrets,
	ResourceMonitoringDestinations,
	ResourceMonitoringBindings,
}

// isReadOnlyResource returns true if the API serves no writes for the
// resource, so the admin role is granted only read on it.
func isReadOnlyResource(resource string) bool {
	return resource == ResourceMonitoringClasses || resource == ResourceMonitoringBindings ||
		resource == ResourceBackupStorageClasses || resource == ResourcePlatformEvents ||
		resource == ResourceStorageClasses
}

// IsGlobalResource returns true if the given resource is a global (non-namespaced) Everest API resource.
func IsGlobalResource(resource string) bool {
	return slices.Contains(GlobalResources, resource)
}

// IsClusterScopedResource returns true if the resource is scoped to a cluster
// but not to a namespace (e.g., providers, backup-classes).
func IsClusterScopedResource(resource string) bool {
	for _, r := range ClusterScopedResources {
		if resource == r {
			return true
		}
	}
	return false
}

// IsClusterNamespacedResource returns true if the resource uses the v2
// cluster/namespace/name object format.
func IsClusterNamespacedResource(resource string) bool {
	for _, r := range ClusterNamespacedResources {
		if resource == r {
			return true
		}
	}
	return false
}

// RBAC actions.
const (
	ActionCreate = "create"
	ActionRead   = "read"
	ActionUpdate = "update"
	ActionDelete = "delete"
	// ActionUse grants consuming something rather than managing it. It has
	// two meanings:
	//   - on plugins, consuming a plugin via the
	//     /v1/clusters/{cluster}/plugins/{name}/* proxy, every method.
	//     It is separate from CRUD so admins can install plugins (create)
	//     without automatically granting broad read access to every user.
	//   - on secrets, using a Secret's contents through an object that
	//     references it: creating an object that names the Secret, such as a
	//     MonitoringDestination or a BackupStorage, or changing the spec of
	//     one that does, since the object sends the contents to, or trusts
	//     them for, the endpoint its spec names. ActionRead does not imply
	//     it: read only shows a Secret's metadata.
	ActionUse = "use"
	// ActionCreateFromPreset, on instances, allows creating an instance only as
	// an exact copy of the preset it names: the preset's spec, and no metadata
	// besides its name, namespace and the annotation naming the preset.
	// ActionCreate is strictly stronger: it allows any instance, presets with
	// changes included.
	ActionCreateFromPreset = "create-from-preset"
	// ActionReadConnection gates reading an instance's connection credentials.
	// ActionRead does not imply it; only an explicit grant or ActionAll does.
	ActionReadConnection = "read-connection"
	// ActionReadEvents gates reading the lifecycle events about an object.
	// ActionRead does not imply it; only an explicit grant or ActionAll does.
	ActionReadEvents = "read-events"
	ActionAll        = "*"
)

const (
	rbacEnabledValueTrue = "true"
)

// SupportedActions is the list of all RBAC actions supported by Everest.
//
//nolint:gochecknoglobals // immutable lookup table
var SupportedActions = []string{
	ActionCreate, ActionRead, ActionUpdate, ActionDelete, ActionUse, ActionCreateFromPreset, ActionReadConnection, ActionReadEvents, ActionAll,
}

// User represents an authenticated subject and its groups for RBAC checks.
type User struct {
	Subject string
	Groups  []string
	Kind    PrincipalKind
	// Issuer is who vouches for the user's identity: the identity
	// provider's issuer for a user who signed in with SSO, and
	// session.SessionManagerClaimsIssuer for an OpenEverest account.
	Issuer string
	// Actor is set when the request carries a delegated user token: the
	// plugin acting for Subject (spec 005 §4.12). Such a request is allowed
	// only what Subject's policy and ActorPermissions both allow.
	Actor string
	// ActorUID is the UID of the acting Plugin.
	ActorUID string
	// ActorPermissions are the acting plugin's current delegated permissions.
	ActorPermissions []plugintoken.Permission
	// Workload is set when the request carries a plugin workload token
	// (Kind PrincipalWorkload): the Plugin and its current workload
	// declaration. Such a request is allowed only what the workload
	// ceiling allows (spec 003 §10.4).
	Workload *Workload
}

// IsSSO reports whether the user signed in with SSO, rather than with an
// OpenEverest account.
func (u User) IsSSO() bool {
	return u.Issuer != session.SessionManagerClaimsIssuer
}

// configMapTimeout bounds reading the RBAC ConfigMap for the CLI.
const configMapTimeout = 10 * time.Second

// loadKubeOrFileSnapshot loads the policy in the file at filePath or, if
// filePath is empty, the policy in the RBAC ConfigMap. A file may hold the
// policy, or a ConfigMap whose policy.csv holds it; its policy is
// enforced.
func loadKubeOrFileSnapshot(
	ctx context.Context,
	k kubernetes.KubernetesConnector,
	filePath string,
) (*policySnapshot, []DroppedRule, error) {
	if filePath != "" {
		content, err := os.ReadFile(filePath) //nolint:gosec // the path is the CLI user's
		if err != nil {
			return nil, nil, err
		}
		return newSnapshotFromText(policyFromFile(content), true)
	}
	ctx, cancel := context.WithTimeout(ctx, configMapTimeout)
	defer cancel()
	nn := types.NamespacedName{Namespace: k.Namespace(), Name: common.EverestRBACConfigMapName}
	cm, err := k.GetConfigMap(ctx, nn)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load RBAC policy configmap %s: %w", nn, err)
	}
	return newSnapshot(cm)
}

// PolicyText returns the text of the policy ValidatePolicy validates: the
// one in the file at filePath when it is set, or else the one in the RBAC
// ConfigMap of k's namespace.
func PolicyText(ctx context.Context, k kubernetes.KubernetesConnector, filePath string) (string, error) {
	if filePath != "" {
		content, err := os.ReadFile(filePath) //nolint:gosec // the path is the CLI user's
		if err != nil {
			return "", err
		}
		return policyFromFile(content), nil
	}
	cm, err := k.GetConfigMap(ctx, types.NamespacedName{Namespace: k.Namespace(), Name: common.EverestRBACConfigMapName})
	if err != nil {
		return "", err
	}
	return cm.Data["policy.csv"], nil
}

// policyFromFile returns the policy in a policy file: the policy.csv of
// the ConfigMap it holds, or else its whole content.
func policyFromFile(content []byte) string {
	cm := corev1.ConfigMap{}
	if err := yaml.Unmarshal(content, &cm); err == nil {
		if policy, ok := cm.Data["policy.csv"]; ok {
			return policy
		}
	}
	return string(content)
}

// GetUser extracts the user from the JWT token in the context.
func GetUser(ctx context.Context) (User, error) {
	token, ok := ctx.Value(common.UserCtxKey).(*jwt.Token)
	if !ok {
		return User{}, errors.New("failed to get token from context")
	}

	claims, ok := token.Claims.(jwt.MapClaims) // by default claims is of type `jwt.MapClaims`
	if !ok {
		return User{}, errors.New("failed to get claims from token")
	}

	subject, err := claims.GetSubject()
	if err != nil {
		return User{}, errors.Join(err, errors.New("failed to get subject from claims"))
	}

	issuer, err := claims.GetIssuer()
	if err != nil {
		return User{}, errors.Join(err, errors.New("failed to get issuer from claims"))
	}

	// The token's kind says whose identity it carries. A password session
	// carries sub="<user>:<capability>"; an SSO session carries the raw OIDC
	// subject, which may itself contain colons and must not be truncated into
	// another identity, and names the OIDC provider that vouches for it. A
	// delegated token carries the identity of the session it was minted from.
	tokenKind, err := session.KindOf(token)
	if err != nil {
		return User{}, err
	}
	kind, err := plugintoken.PrincipalTypeOf(token)
	if err != nil {
		return User{}, err
	}
	user := User{Subject: subject, Kind: PrincipalUser, Issuer: issuer}
	oidcIssuer, delegatedFromSSO := claims[session.OIDCIssuerClaim].(string)
	if tokenKind == session.KindSSO || (tokenKind == session.KindDelegated && delegatedFromSSO) {
		user.Issuer = oidcIssuer
	} else {
		user.Subject = strings.Split(subject, ":")[0]
	}
	switch kind {
	case "":
		user.Groups = getScopeValues(claims, []string{"groups"})
	case plugintoken.PrincipalTypeDelegated:
		actor, ok := plugintoken.DelegatedActor(claims)
		if !ok {
			return User{}, plugintoken.ErrInvalidPrincipal
		}
		delegation, ok := delegationFromContext(ctx)
		if !ok {
			return User{}, errors.New("delegated user token was not admitted")
		}
		user.Kind = PrincipalDelegated
		user.Groups = delegation.Groups
		user.Actor = actor.Subject()
		user.ActorUID = actor.UID
		user.ActorPermissions = delegation.Permissions
	case plugintoken.PrincipalTypePlugin:
		// The workload's subject is its plugin's, so it is not checked
		// against the reserved subjects below.
		return workloadUser(ctx, claims)
	default:
		return User{}, plugintoken.ErrInvalidPrincipal
	}
	if isReservedSubject(user.Subject) {
		return User{}, ErrReservedSubject
	}
	if slices.ContainsFunc(user.Groups, isReservedSubject) {
		return User{}, ErrReservedSubject
	}
	return user, nil
}

func getScopeValues(claims jwt.MapClaims, scopes []string) []string {
	groups := []string{}
	for i := range scopes {
		scopeIf, ok := claims[scopes[i]]
		if !ok {
			continue
		}

		switch val := scopeIf.(type) {
		case []any:
			for _, groupIf := range val {
				group, ok := groupIf.(string)
				if ok {
					groups = append(groups, group)
				}
			}
		case []string:
			groups = append(groups, val...)
		case string:
			groups = append(groups, val)
		}
	}

	return groups
}

// NewSkipper returns a new function that checks if a given request should be skipped
// from RBAC checks.
func NewSkipper(basePath string) (func(echo.Context) bool, error) {
	skipPathsList := GetSkipPaths(basePath)
	return func(c echo.Context) bool {
		return slices.Contains(skipPathsList, c.Request().URL.Path)
	}, nil
}

// Can checks if a user is allowed to perform an action on a resource.
// Input request should be of the form [user action resource object].
func Can(ctx context.Context, filePath string, k kubernetes.KubernetesConnector, req ...string) (bool, error) {
	if len(req) != 4 { //nolint:mnd
		return false, errors.New("expected input of the form [user action resource object]")
	}
	user, action, resource, object := req[0], req[1], req[2], req[3]
	if object == "*" || object == "all" {
		// Every object of the resource: a `*` for each of its segments,
		// such as */*/* for a resource in a namespace.
		if arity, ok := objectArity(resource); ok {
			object = strings.TrimSuffix(strings.Repeat("*/", arity), "/")
		}
	}
	snapshot, _, err := loadKubeOrFileSnapshot(ctx, k, filePath)
	if err != nil {
		return false, err
	}
	d, err := snapshot.decide(User{Subject: user}, Request{Resource: resource, Action: action, Object: object})
	return d.Allowed, err
}

// IsEnabled returns true if enabled == 'true' in the given ConfigMap.
func IsEnabled(cm *corev1.ConfigMap) bool {
	return cm.Data["enabled"] == rbacEnabledValueTrue
}

// ObjectName returns the a string that represents the name of an object in RBAC format.
func ObjectName(args ...string) string {
	return strings.Join(args, "/")
}

// ClusterObjectName formats the RBAC object for cluster-scoped resources.
// Example: ClusterObjectName("prod", "percona-mongodb") → "prod/percona-mongodb"
func ClusterObjectName(cluster, name string) string {
	return cluster + "/" + name
}

// ClusterNamespacedObjectName formats the RBAC object for cluster+namespace-scoped resources.
// Example: ClusterNamespacedObjectName("prod", "default", "my-db") → "prod/default/my-db"
func ClusterNamespacedObjectName(cluster, namespace, name string) string {
	return cluster + "/" + namespace + "/" + name
}

// ValidateAction validates the action is supported.
func ValidateAction(action string) bool {
	return slices.Contains(SupportedActions, action)
}
