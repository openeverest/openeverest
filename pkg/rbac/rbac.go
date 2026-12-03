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
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/openeverest/openeverest/v2/data"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes/informer"
	"github.com/openeverest/openeverest/v2/pkg/plugintoken"
	configmapadapter "github.com/openeverest/openeverest/v2/pkg/rbac/configmap-adapter"
	readeradapter "github.com/openeverest/openeverest/v2/pkg/rbac/io-reader-adapter"
	"github.com/openeverest/openeverest/v2/pkg/session"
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

	// ResourceInstalledExtensions are the installed plugins and providers. The
	// API serves only their lifecycle events.
	ResourceInstalledExtensions = "installed-extensions"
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
	ResourceInstalledExtensions,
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
	// Actor is set when the request carries a delegated user token: the
	// plugin acting for Subject (spec 005 §4.12). Such a request is allowed
	// only what Subject's policy and ActorPermissions both allow.
	Actor string
	// ActorUID is the UID of the acting Plugin.
	ActorUID string
	// ActorPermissions are the acting plugin's current delegated permissions.
	ActorPermissions []plugintoken.Permission
}

// Setup a new informer that watches our RBAC ConfigMap.
// This informer reloads the policy whenever the ConfigMap is updated.
func refreshEnforcerInBackground(
	ctx context.Context,
	kubeConnector kubernetes.KubernetesConnector,
	enforcer *casbin.Enforcer,
	l *zap.SugaredLogger,
) error {
	inf, err := informer.New(
		informer.WithConfig(kubeConnector.Config()),
		informer.WithLogger(l),
		informer.Watches(&corev1.ConfigMap{}, kubeConnector.Namespace()),
	)
	if err != nil {
		return errors.Join(err, errors.New("failed to create RBAC ConfigMap informer"))
	}

	inf.OnUpdate(func(_, newObj any) {
		cm, ok := newObj.(*corev1.ConfigMap)
		if !ok || cm.GetName() != common.EverestRBACConfigMapName {
			return
		}
		reloadEnforcerFromConfigMap(enforcer, cm, l)
	})

	if err := inf.Start(ctx, &corev1.ConfigMap{}); err != nil {
		return errors.Join(err, errors.New("failed to watch RBAC ConfigMap"))
	}

	return nil
}

// reloadEnforcerFromConfigMap reloads the enforcer's policy in response to
// an update of the RBAC ConfigMap.
func reloadEnforcerFromConfigMap(enforcer *casbin.Enforcer, cm *corev1.ConfigMap, l *zap.SugaredLogger) {
	policy, ok := cm.Data["policy.csv"]
	if !ok {
		l.Error("Invalid RBAC policy detected, keeping the previous policy: policy.csv not found in ConfigMap")
		return
	}
	// Validate the incoming policy in-memory using the ConfigMap already
	// delivered by the informer, so that an invalid update never reaches the
	// live enforcer. The live enforcer then loads this same policy rather
	// than fetching the ConfigMap again: a fresh copy may have changed since
	// and would skip validation, and the extra GetConfigMap() request caused
	// e2e test flakiness on CI due to policy not being loaded in time.
	adapter, err := readeradapter.New(strings.NewReader(policy))
	if err != nil {
		l.Errorf("Failed to read RBAC policy, keeping the previous policy: %s", err)
		return
	}
	_, dropped, err := newEnforcer(adapter)
	if err != nil {
		l.Errorf("Invalid RBAC policy detected, keeping the previous policy: %s", err)
		return
	}

	configMapAdapter := enforcer.GetAdapter()
	enforcer.SetAdapter(adapter)
	err = enforcer.LoadPolicy()
	enforcer.SetAdapter(configMapAdapter)
	if err != nil {
		l.Errorf("Failed to load RBAC policy: %s", err)
		return
	}

	// Calling LoadPolicy() re-writes the entire model, so we need to add back the admin role.
	if err := loadAdminPolicy(enforcer); err != nil {
		l.Errorf("Failed to load admin policy: %s", err)
		return
	}

	if err := dropRules(enforcer, dropped); err != nil {
		l.Errorf("Failed to drop RBAC policy lines that never match: %s", err)
		return
	}
	logDroppedRules(l, dropped)

	enforcer.EnableEnforce(IsEnabled(cm))
}

func getModel() (model.Model, error) {
	modelData, err := fs.ReadFile(data.RBAC, "rbac/model.conf")
	if err != nil {
		return nil, errors.Join(err, errors.New("could not read casbin model"))
	}
	return model.NewModelFromString(string(modelData))
}

// newEnforcer creates an enforcer for the adapter's policy and the admin
// policy. It rejects an invalid policy, and drops the lines that can never
// match, returning them.
func newEnforcer(adapter persist.Adapter) (*casbin.Enforcer, []DroppedRule, error) {
	model, err := getModel()
	if err != nil {
		return nil, nil, err
	}
	enf, err := casbin.NewEnforcer(model, adapter, false)
	if err != nil {
		return nil, nil, err
	}
	if err := loadAdminPolicy(enf); err != nil {
		return nil, nil, errors.Join(err, errors.New("failed to load admin policy"))
	}
	dropped, err := validatePolicy(enf)
	if err != nil {
		return nil, nil, err
	}
	if err := dropRules(enf, dropped); err != nil {
		return nil, nil, err
	}
	return enf, dropped, nil
}

// NewEnforcerFromFilePath creates a new Casbin enforcer with the policy stored at the given filePath.
func NewEnforcerFromFilePath(filePath string) (*casbin.Enforcer, error) {
	enf, _, err := newFileEnforcer(filePath)
	return enf, err
}

func newFileEnforcer(filePath string) (*casbin.Enforcer, []DroppedRule, error) {
	f, err := os.Open(filePath) //nolint:gosec
	if err != nil {
		return nil, nil, err
	}
	defer f.Close() //nolint:errcheck
	return newIOReaderEnforcer(f)
}

// NewIOReaderEnforcer creates a new Casbin enforcer with the policy stored in the given io.Reader.
func NewIOReaderEnforcer(r io.Reader) (*casbin.Enforcer, error) {
	enf, _, err := newIOReaderEnforcer(r)
	return enf, err
}

func newIOReaderEnforcer(r io.Reader) (*casbin.Enforcer, []DroppedRule, error) {
	adapter, err := readeradapter.New(r)
	if err != nil {
		return nil, nil, err
	}
	return newEnforcer(adapter)
}

// NewEnforcerWithRefresh creates a new enforcer that refreshes the policy whenever the ConfigMap is updated.
func NewEnforcerWithRefresh(ctx context.Context, kubeConnector kubernetes.KubernetesConnector, l *zap.SugaredLogger) (*casbin.Enforcer, error) {
	enf, err := NewEnforcer(ctx, kubeConnector, l)
	if err != nil {
		return nil, err
	}
	return enf, refreshEnforcerInBackground(ctx, kubeConnector, enf, l)
}

// NewEnforcer creates a new Casbin enforcer with the RBAC model and ConfigMap adapter.
// It logs the policy lines it drops because they can never match.
func NewEnforcer(ctx context.Context, kubeConnector kubernetes.KubernetesConnector, l *zap.SugaredLogger) (*casbin.Enforcer, error) {
	enforcer, dropped, err := newConfigMapEnforcer(ctx, kubeConnector, l)
	if err != nil {
		return nil, err
	}
	logDroppedRules(l, dropped)
	return enforcer, nil
}

func newConfigMapEnforcer(
	ctx context.Context,
	kubeConnector kubernetes.KubernetesConnector,
	l *zap.SugaredLogger,
) (*casbin.Enforcer, []DroppedRule, error) {
	cmReq := types.NamespacedName{
		Namespace: kubeConnector.Namespace(),
		Name:      common.EverestRBACConfigMapName,
	}
	adapter := configmapadapter.New(l, kubeConnector, cmReq)
	enforcer, dropped, err := newEnforcer(adapter)
	if err != nil {
		return nil, nil, err
	}
	cm, err := adapter.ConfigMap(ctx)
	if err != nil {
		return nil, nil, errors.Join(err, errors.New("failed to get RBAC ConfigMap"))
	}
	enforcer.EnableEnforce(IsEnabled(cm))
	return enforcer, dropped, nil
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

	// Built-in tokens carry sub="<user>:<capability>". SSO tokens carry the raw OIDC subject,
	// which may itself contain colons and must not be truncated into another identity.
	if issuer == session.SessionManagerClaimsIssuer {
		if _, isSSO := claims[session.OIDCIssuerClaim].(string); !isSSO {
			subject = strings.Split(subject, ":")[0]
		}
	}

	kind, err := plugintoken.PrincipalType(claims)
	if err != nil {
		return User{}, err
	}
	user := User{Subject: subject, Kind: PrincipalUser}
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

func loadAdminPolicy(enf casbin.IEnforcer) error {
	resources := make(map[string]struct{})
	for _, resource := range AllResources {
		resources[resource] = struct{}{}
	}

	for resource := range resources {
		action := ActionAll
		if isReadOnlyResource(resource) {
			action = ActionRead
		}
		switch {
		case IsGlobalResource(resource):
			if _, err := enf.AddPolicy(common.EverestAdminRole, resource, action, "*"); err != nil {
				return err
			}
		case IsClusterScopedResource(resource):
			if _, err := enf.AddPolicy(common.EverestAdminRole, resource, action, "*/*"); err != nil {
				return err
			}
		case IsClusterNamespacedResource(resource):
			// v2 cluster+namespace-scoped resources use cluster/namespace/name.
			if _, err := enf.AddPolicy(common.EverestAdminRole, resource, action, "*/*/*"); err != nil {
				return err
			}
		default:
			// v1 namespaced resources use namespace/name.
			if _, err := enf.AddPolicy(common.EverestAdminRole, resource, action, "*/*"); err != nil {
				return err
			}
		}
	}
	return nil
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
		object = "/"
		if IsGlobalResource(resource) {
			object = ""
		}
	}
	enforcer, _, err := newKubeOrFileEnforcer(ctx, k, filePath)
	if err != nil {
		return false, err
	}
	return enforcer.Enforce(user, resource, action, object)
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
