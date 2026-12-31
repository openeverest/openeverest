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

// Package names is the one table of the names that change when
// openeverest-v1-to-v2 migrates an OpenEverest v1 installation to v2: one
// row per object v1 has and v2 replaces or keeps, with v1's name, v2's,
// what the migration does with it and why.
//
// A migrated install looks like a fresh install of v2 in every name but a
// closed list, which it keeps from v1 so that what points at them keeps
// working: the system namespace, the server's Service and its TLS Secret.
// The steps of the tool name these objects only through the table, assess
// prints it for the cluster at hand (For), and WriteMarkdown renders it
// for the documentation.
//
// The v2 names are core's own constants where core has one, so that a
// rename in core is a rename here; the tests check the others against the
// core chart.
package names

import (
	"fmt"
	"slices"
	"strings"

	"github.com/openeverest/openeverest/v2/internal/common"
)

// ID identifies a row of the table.
type ID string

// The rows of the table.
const (
	SystemNamespace      ID = "system-namespace"
	Release              ID = "release"
	ServerDeployment     ID = "server-deployment"
	OperatorDeployment   ID = "operator-deployment"
	ServerService        ID = "server-service"
	ServerTLSSecret      ID = "server-tls-secret" //nolint:gosec // a row's ID, no credential.
	Accounts             ID = "accounts"
	InitialAdminPassword ID = "initial-admin-password"
	JWT                  ID = "jwt"
	Blocklist            ID = "blocklist"
	RBAC                 ID = "rbac"
	Settings             ID = "settings"
	DBNamespaceMarker    ID = "db-namespace-marker"
	Credentials          ID = "credentials"
	PGCredentials        ID = "credentials-postgresql"
	Provider             ID = "provider"
	DatabaseCluster      ID = "kind-databasecluster"
	Backup               ID = "kind-databaseclusterbackup"
	Restore              ID = "kind-databaseclusterrestore"
	BackupStorage        ID = "kind-backupstorage"
	MonitoringConfig     ID = "kind-monitoringconfig"
	DatabaseEngine       ID = "kind-databaseengine"
	PodSchedulingPolicy  ID = "kind-podschedulingpolicy"
	LoadBalancerConfig   ID = "kind-loadbalancerconfig"
	DataImporter         ID = "kind-dataimporter"
	DataImportJob        ID = "kind-dataimportjob"
	SplitHorizonDNS      ID = "kind-splithorizondnsconfig"
)

// Fate is what the migration does with v1's object.
type Fate string

const (
	// Kept means v2 uses v1's object, under its v1 name.
	Kept Fate = "kept"
	// Copied means the migration writes v2's object from v1's, under the v2
	// name, and leaves v1's as it is.
	Copied Fate = "copied"
	// Converted means the migration converts v1's object to v2's kind, under
	// the same name.
	Converted Fate = "converted"
	// NotCarriedOver means v2 makes its own, or has none; nothing of v1's
	// object goes to v2.
	NotCarriedOver Fate = "not carried over"
)

// Phase is a phase of the migration.
type Phase string

// The phases the table names.
const (
	AtSwitch   Phase = "switch"
	AtAdopt    Phase = "adopt"
	AtFinalize Phase = "finalize"
)

// Kinds of the objects of the table that are no Kubernetes kind.
const (
	KindHelmRelease = "Helm release"
	KindLabel       = "Label"
)

// Placeholders, in the rows of Table, for the names that depend on the
// installation. For fills them in.
const (
	placeholderRelease     = "<release>"
	placeholderDatabase    = "<database>"
	placeholderDBNamespace = "<DB namespace>"
	placeholderEngine      = "<engine>"
)

// Row is a row of the table: an object of v1 and what becomes of it.
type Row struct {
	ID ID `json:"id"`
	// Kind is the kind of v1's object, e.g. Secret, KindHelmRelease, or
	// KindLabel for a label on a namespace.
	Kind string `json:"kind"`
	// Namespace is the namespace of v1's object, "" for one that is
	// cluster-scoped.
	Namespace string `json:"namespace,omitempty"`
	// V1 is v1's name: for a label, key=value.
	V1 string `json:"v1"`
	// V2Kind is the kind of v2's object, when it isn't Kind.
	V2Kind string `json:"v2Kind,omitempty"`
	// V2Namespace is the namespace of v2's object when it isn't
	// Namespace, "-" for one that is cluster-scoped.
	V2Namespace string `json:"v2Namespace,omitempty"`
	// V2 is v2's name, "" when v2 has none.
	V2 string `json:"v2,omitempty"`
	// Engine is, for a row of an engine, the engine: pxc, psmdb or
	// postgresql, as the inventory names them.
	Engine string `json:"engine,omitempty"`
	Fate   Fate   `json:"fate"`
	// At is the phase that writes v2's object, "" for one v2 keeps or that
	// v2's charts make.
	At Phase `json:"at,omitempty"`
	// V1Deleted is the phase that deletes v1's object, "" when v2 keeps it.
	V1Deleted Phase `json:"v1Deleted,omitempty"`
	// When says which installations have the object, "" for all; only
	// the rows of Table have it.
	When string `json:"when,omitempty"`
	// Reason says why, in a line.
	Reason string `json:"reason"`
}

// Default names of v1's that the table names, and that what reads v1's
// values falls back to.
const (
	// v1SystemNamespace is the namespace v1 runs in, which a migrated
	// install keeps.
	v1SystemNamespace = common.V1SystemNamespace
	// DefaultServerService is the name of v1's server Service when its
	// chart's server.service.name isn't set.
	DefaultServerService = "everest"
	// DefaultServerTLSSecret is the name of v1's server TLS Secret when its
	// chart's server.tls.secret.name isn't set.
	DefaultServerTLSSecret = "everest-server-tls"
)

// v2 names that core has no constant for: the core chart's, which the
// tests check.
const (
	v2ControllerDeployment = common.ControllerDeploymentName
	// V2ServerService is the name of the Service of v2's chart, from its
	// server.service.name: the one v2's server is reached at besides the
	// Service a migrated install keeps from v1.
	V2ServerService = "openeverest-server"
)

// Engine names, as the inventory has them.
const (
	EnginePXC        = "pxc"
	EnginePSMDB      = "psmdb"
	EnginePostgreSQL = "postgresql"
)

// engineNames maps an engine to v1's DatabaseEngine and v2's Provider
// for it. Their names are the same: v2 names a Provider after its bare
// engine, as v1 named its DatabaseEngines.
func engineNames() []struct{ engine, v1, v2 string } {
	return []struct{ engine, v1, v2 string }{
		{EnginePXC, "percona-xtradb-cluster", "percona-xtradb-cluster"},
		{EnginePSMDB, "percona-server-mongodb", "percona-server-mongodb"},
		{EnginePostgreSQL, "percona-postgresql", "percona-postgresql"},
	}
}

// v1Group is the API group of v1's kinds, and v1EngineFeaturesGroup
// that of its split-horizon DNS.
const (
	v1Group               = "everest.percona.com"
	v1EngineFeaturesGroup = "enginefeatures.everest.percona.com"
)

const (
	kindSecret    = "Secret"
	kindConfigMap = "ConfigMap"
	kindNamespace = "Namespace"
	kindService   = "Service"
	kindDeploy    = "Deployment"
	kindKind      = "Kind"
	clusterScoped = "-"
)

// Table returns the table, every row, with placeholders for the names
// that depend on the installation: <release>, <database>, <DB namespace>
// and <engine>.
func Table() []Row {
	rows := slices.Concat(serverRows(), platformRows())
	rows = append(rows,
		Row{
			ID: DBNamespaceMarker, Kind: KindLabel, Namespace: placeholderDBNamespace,
			V1: "app.kubernetes.io/managed-by=everest", V2: common.ManagedNamespaceLabel + "=" + common.ManagedNamespaceValue,
			Fate: Copied, At: AtSwitch, V1Deleted: AtFinalize, When: "on each DB namespace",
			Reason: "v2 finds the namespaces it manages by its own label",
		},
		Row{
			ID: Credentials, Kind: kindSecret, Namespace: placeholderDBNamespace, V1: V1CredentialsSecret(placeholderDatabase),
			V2: placeholderDatabase + credentialsSuffix, Fate: Copied, At: AtAdopt, V1Deleted: AtFinalize,
			When: "for each MySQL and MongoDB database",
			Reason: "the database users' credentials, which the provider has the operator read under v2's name; " +
				"finalize deletes v1's once the cluster no longer reads it",
		},
		Row{
			ID: PGCredentials, Kind: kindSecret, Namespace: placeholderDBNamespace, V1: V1CredentialsSecret(placeholderDatabase),
			V2: placeholderDatabase + pgUserSuffix, Engine: EnginePostgreSQL, Fate: Copied, At: AtAdopt, V1Deleted: AtFinalize,
			When: "for each PostgreSQL database",
			Reason: "the postgres user's credentials, which the operator carries over, password and all, when the provider " +
				"names the operator's default Secret; finalize deletes v1's once the cluster no longer reads it",
		},
		Row{
			ID: Provider, Kind: "DatabaseEngine", Namespace: placeholderDBNamespace, V1: placeholderEngine,
			V2Kind: "Provider", V2Namespace: clusterScoped, V2: placeholderEngine,
			Fate: NotCarriedOver, V1Deleted: AtFinalize, When: "for each engine in use",
			Reason: "the provider's chart installs a Provider for the engine, for the whole cluster",
		},
	)
	return append(rows, kindRows()...)
}

// serverRows are the rows of the system namespace, v1's release and the
// objects that run and serve v1's server.
func serverRows() []Row {
	sys := v1SystemNamespace
	return []Row{
		{
			ID: SystemNamespace, Kind: kindNamespace, V1: sys, V2: sys, Fate: Kept,
			Reason: "v2 runs where v1 ran: the server's Service and Ingresses are there, and keep their addresses",
		},
		{
			ID: Release, Kind: KindHelmRelease, Namespace: sys, V1: placeholderRelease, V2: sys,
			Fate: NotCarriedOver, V1Deleted: AtSwitch,
			Reason: "switch takes v1's release apart object by object, and installs v2's core chart as a release named after the namespace",
		},
		{
			ID: ServerDeployment, Kind: kindDeploy, Namespace: sys, V1: "everest-server", V2: common.PerconaEverestDeploymentName,
			Fate: NotCarriedOver, V1Deleted: AtSwitch,
			Reason: "v2's chart installs v2's server",
		},
		{
			ID: OperatorDeployment, Kind: kindDeploy, Namespace: sys, V1: common.PerconaEverestOperatorDeploymentName, V2: v2ControllerDeployment,
			Fate: NotCarriedOver, V1Deleted: AtSwitch,
			Reason: "v2's controller takes over from v1's operator",
		},
		{
			ID: ServerService, Kind: kindService, Namespace: sys, V1: DefaultServerService, V2: DefaultServerService, Fate: Kept,
			When: "under v1's server.service.name",
			Reason: "its cluster IP, node ports and load balancer stay, so clients and Ingresses keep reaching the server; " +
				"v2's controller points it at v2's server, which v2's chart also exposes as " + V2ServerService,
		},
		{
			ID: ServerTLSSecret, Kind: kindSecret, Namespace: sys, V1: DefaultServerTLSSecret, V2: DefaultServerTLSSecret, Fate: Kept,
			When:   "when v1 serves HTTPS, under v1's server.tls.secret.name",
			Reason: "the server keeps serving its certificate",
		},
	}
}

// platformRows are the rows of the Secrets and ConfigMaps v1's server
// keeps its state in.
func platformRows() []Row {
	sys := v1SystemNamespace
	return []Row{
		{
			ID: Accounts, Kind: kindSecret, Namespace: sys, V1: "everest-accounts", V2: common.EverestAccountsSecretName,
			Fate: Copied, At: AtSwitch, V1Deleted: AtFinalize,
			Reason: "the users and their passwords: each v1 hash keeps its salt, and is rehashed at the user's next login",
		},
		{
			ID: InitialAdminPassword, Kind: kindSecret, Namespace: sys, V1: "everest-accounts", V2: common.InitialAdminPasswordSecretName,
			Fate: Copied, At: AtSwitch, V1Deleted: AtFinalize,
			When:   "while admin's password is the generated one",
			Reason: "v1 keeps admin's generated password in plain text with the accounts; v2 keeps it apart until it is changed",
		},
		{
			ID: JWT, Kind: kindSecret, Namespace: sys, V1: "everest-jwt", V2: common.EverestJWTSecretName,
			Fate: NotCarriedOver, V1Deleted: AtFinalize,
			Reason: "v2 signs sessions with a new key: every user logs in once more after switch",
		},
		{
			ID: Blocklist, Kind: kindSecret, Namespace: sys, V1: "everest-blocklist", V2: common.EverestBlocklistSecretName,
			Fate: NotCarriedOver, V1Deleted: AtFinalize,
			Reason: "it lists sessions of v1's key, which v2 doesn't accept anyway",
		},
		{
			ID: RBAC, Kind: kindConfigMap, Namespace: sys, V1: "everest-rbac", V2: common.EverestRBACConfigMapName,
			Fate: Copied, At: AtSwitch, V1Deleted: AtFinalize,
			Reason: "the RBAC policy, translated to v2's resources",
		},
		{
			ID: Settings, Kind: kindConfigMap, Namespace: sys, V1: "everest-settings", V2: common.EverestSettingsConfigMapName,
			Fate: Copied, At: AtSwitch, V1Deleted: AtFinalize,
			Reason: "the settings: OIDC",
		},
	}
}

// kindRows are the rows of v1's kinds, cluster-scoped or in each DB
// namespace, and the v2 kinds that replace them.
func kindRows() []Row {
	kind := func(id ID, v1, v2, group string, fate Fate, at Phase, when, reason string) Row {
		return Row{
			ID: id, Kind: kindKind, V1: v1 + "." + group, V2: v2, Fate: fate, At: at, V1Deleted: AtFinalize, When: when, Reason: reason,
		}
	}
	const (
		backupGroup     = "backup.openeverest.io"
		coreGroup       = "core.openeverest.io"
		monitoringGroup = "monitoring.openeverest.io"
	)
	return []Row{
		kind(DatabaseCluster, "DatabaseCluster", "Instance."+coreGroup, v1Group, Converted, AtAdopt,
			"for the databases", "adopt makes an Instance of each database, under its name"),
		kind(Backup, "DatabaseClusterBackup", "Backup."+backupGroup, v1Group, Converted, AtAdopt,
			"for the backups", "adopt makes a Backup of each of the database's backups, under its name"),
		kind(Restore, "DatabaseClusterRestore", "", v1Group, NotCarriedOver, "",
			"for the restores", "a restore is history; v2's Restores record those made in v2"),
		kind(BackupStorage, "BackupStorage", "BackupStorage."+backupGroup, v1Group, Converted, AtSwitch,
			"for the backup storages", "switch makes a v2 BackupStorage of each one in use, under its name"),
		kind(MonitoringConfig, "MonitoringConfig", "MonitoringDestination."+monitoringGroup, v1Group, Converted, AtSwitch,
			"for the monitoring configurations", "switch makes a MonitoringDestination of each one in use, under its name"),
		kind(DatabaseEngine, "DatabaseEngine", "Provider."+coreGroup, v1Group, NotCarriedOver, "",
			"", "the providers' charts install the Providers"),
		kind(PodSchedulingPolicy, "PodSchedulingPolicy", "", v1Group, Converted, AtAdopt,
			"", "adopt carries the policy of each database into its Instance"),
		kind(LoadBalancerConfig, "LoadBalancerConfig", "", v1Group, Converted, AtAdopt,
			"", "adopt carries the annotations of each database's load balancer into its Instance"),
		kind(DataImporter, "DataImporter", "", v1Group, NotCarriedOver, "", "", "v2 has no data importers"),
		kind(DataImportJob, "DataImportJob", "", v1Group, NotCarriedOver, "",
			"for the data imports", "v2 has no data import jobs; the data they imported is in the databases"),
		kind(SplitHorizonDNS, "SplitHorizonDNSConfig", "", v1EngineFeaturesGroup, NotCarriedOver, "",
			"for the databases that use one", "v2 has no split-horizon DNS"),
	}
}

// Get returns the row id of Table.
func Get(id ID) Row {
	for _, r := range Table() {
		if r.ID == id {
			return r
		}
	}
	panic(fmt.Sprintf("names: no row %q", id))
}

// V1 returns v1's name of the row id.
func V1(id ID) string { return Get(id).V1 }

// V2 returns v2's name of the row id.
func V2(id ID) string { return Get(id).V2 }

// Suffixes of the credentials Secrets of v2's providers, after the
// Instance's name.
const (
	// credentialsSuffix is the MySQL and MongoDB providers': their
	// operator reads the system users from <instance>-credentials.
	credentialsSuffix = "-credentials"
	// pgUserSuffix is the PostgreSQL operator's default name of the
	// postgres user's Secret, which its provider keeps.
	pgUserSuffix = "-pguser-postgres"
)

// V1CredentialsSecret returns the name of the Secret v1 keeps the
// credentials of database in, whatever its engine.
func V1CredentialsSecret(database string) string {
	return "everest-secrets-" + database
}

// CredentialsSecret returns the name of the Secret the provider of engine,
// as the inventory names engines, has the operator read the credentials of
// database from, "" for an engine the table doesn't know.
func CredentialsSecret(engine, database string) string {
	switch engine {
	case EnginePXC, EnginePSMDB:
		return database + credentialsSuffix
	case EnginePostgreSQL:
		return database + pgUserSuffix
	}
	return ""
}

// SystemNamespaceName is the namespace v1 runs in and a migrated v2 too.
const SystemNamespaceName = v1SystemNamespace

// Platform returns the rows of the Secrets and ConfigMaps that v1's server
// keeps in the system namespace, and that v2 has under its own names:
// the accounts, the initial admin password, the JWT key, the revoked
// sessions, the RBAC policy and the settings. The server's TLS Secret,
// which v2 keeps under its v1 name, isn't among them.
func Platform() []Row {
	var out []Row
	for _, r := range Table() {
		if (r.Kind == kindSecret || r.Kind == kindConfigMap) && r.Namespace == v1SystemNamespace && r.Fate != Kept {
			out = append(out, r)
		}
	}
	return out
}

// V1Platform returns the names of v1's platform objects of kind, Secret
// or ConfigMap, once each: those v2 doesn't keep, which finalize deletes.
func V1Platform(kind string) []string {
	var out []string
	for _, r := range Platform() {
		if r.Kind == kind && !slices.Contains(out, r.V1) {
			out = append(out, r.V1)
		}
	}
	return out
}

// V2Platform returns the names of v2's platform objects of kind, Secret
// or ConfigMap.
func V2Platform(kind string) []string {
	var out []string
	for _, r := range Platform() {
		if r.Kind == kind && r.V2 != "" {
			out = append(out, r.V2)
		}
	}
	return out
}

// ProviderName returns the name of v2's Provider for engine, as the
// inventory names engines, and false for an engine the table doesn't
// know.
func ProviderName(engine string) (string, bool) {
	for _, e := range engineNames() {
		if e.engine == engine {
			return e.v2, true
		}
	}
	return "", false
}

// Installation is what For filters and fills the table with: what of the
// table an installation of v1 has.
type Installation struct {
	// Namespace is the system namespace.
	Namespace string
	// Release is the name of v1's main Helm release, "" when none was
	// found.
	Release string
	// ServerService is the name of v1's server Service, its chart's
	// server.service.name; "" for the default.
	ServerService string
	// ServerTLSSecret is the name of the Secret v1's server serves HTTPS
	// with, "" when it serves plain HTTP.
	ServerTLSSecret string
	// Secrets and ConfigMaps are the names of the platform Secrets and
	// ConfigMaps of the system namespace that exist.
	Secrets    []string
	ConfigMaps []string
	// InitialAdminPassword reports whether admin's password is still the
	// generated one, which v1 keeps in plain text.
	InitialAdminPassword bool
	// DBNamespaces are the DB namespaces.
	DBNamespaces []string
	// Engines are the engines in use.
	Engines []string
	// Databases are the databases.
	Databases []Database
	// Kinds are the rows of the kinds the installation has objects of,
	// among those whose When isn't "": DatabaseCluster, Backup and so on.
	Kinds []ID
}

// Database is a database of an Installation.
type Database struct {
	Namespace string
	Name      string
	// Engine is the engine, as the inventory names engines.
	Engine string
}

// For returns the rows of Table that apply to in, with its names: the
// server's Service under its name, its TLS Secret only when it serves
// HTTPS, the initial admin password while admin's is the generated one,
// a row of the DB namespace marker for each DB namespace, a row of the
// credentials for each database and of the Provider for each engine, and
// the kinds in has objects of.
func For(in Installation) []Row {
	table := Table()
	out := make([]Row, 0, len(table))
	for _, r := range table {
		out = append(out, rowsFor(in, r)...)
	}
	return out
}

// rowsFor returns the rows of r for in: none, r with in's names, or one
// for each DB namespace, database or engine.
func rowsFor(in Installation, r Row) []Row {
	r = inNamespace(r, in.Namespace)
	when := r.When
	r.When = ""
	if fill, ok := fillers()[r.ID]; ok {
		return fill(in, r)
	}
	if when != "" && !slices.Contains(in.Kinds, r.ID) {
		return nil
	}
	return []Row{r}
}

// inNamespace returns r with the system namespace ns, v1's when "".
func inNamespace(r Row, ns string) Row {
	if ns == "" {
		ns = v1SystemNamespace
	}
	if r.Namespace == v1SystemNamespace {
		r.Namespace = ns
	}
	if r.V1 == v1SystemNamespace {
		r.V1 = ns
	}
	if r.V2 == v1SystemNamespace {
		r.V2 = ns
	}
	return r
}

// fillers return, by row, the rows of the row for an installation, when
// they depend on more than the kinds it has objects of.
func fillers() map[ID]func(Installation, Row) []Row {
	ifSecret := func(in Installation, r Row) []Row { return only(slices.Contains(in.Secrets, r.V1), r) }
	ifConfigMap := func(in Installation, r Row) []Row { return only(slices.Contains(in.ConfigMaps, r.V1), r) }
	return map[ID]func(Installation, Row) []Row{
		Release: func(in Installation, r Row) []Row {
			r.V1 = in.Release
			return only(in.Release != "", r)
		},
		ServerService: func(in Installation, r Row) []Row {
			if in.ServerService != "" {
				r.V1, r.V2 = in.ServerService, in.ServerService
			}
			return []Row{r}
		},
		ServerTLSSecret: func(in Installation, r Row) []Row {
			r.V1, r.V2 = in.ServerTLSSecret, in.ServerTLSSecret
			return only(in.ServerTLSSecret != "", r)
		},
		InitialAdminPassword: func(in Installation, r Row) []Row {
			return only(in.InitialAdminPassword && slices.Contains(in.Secrets, r.V1), r)
		},
		Accounts:  ifSecret,
		JWT:       ifSecret,
		Blocklist: ifSecret,
		RBAC:      ifConfigMap,
		Settings:  ifConfigMap,
		DBNamespaceMarker: func(in Installation, r Row) []Row {
			return each(in.DBNamespaces, func(ns string) Row {
				r.Namespace = ns
				return r
			})
		},
		Credentials:   credentialsOf(EnginePXC, EnginePSMDB),
		PGCredentials: credentialsOf(EnginePostgreSQL),
		Provider: func(in Installation, r Row) []Row {
			var out []Row
			for _, e := range engineNames() {
				if slices.Contains(in.Engines, e.engine) {
					c := r
					c.Namespace, c.V2Namespace, c.V1, c.V2, c.Engine = "", "", e.v1, e.v2, e.engine
					out = append(out, c)
				}
			}
			return out
		},
	}
}

// credentialsOf returns the filler of a row of the credentials: a row for
// each database of engines.
func credentialsOf(engines ...string) func(Installation, Row) []Row {
	return func(in Installation, r Row) []Row {
		var out []Row
		for _, db := range in.Databases {
			if !slices.Contains(engines, db.Engine) {
				continue
			}
			c := r
			c.Namespace, c.Engine = db.Namespace, db.Engine
			c.V1 = strings.ReplaceAll(r.V1, placeholderDatabase, db.Name)
			c.V2 = strings.ReplaceAll(r.V2, placeholderDatabase, db.Name)
			out = append(out, c)
		}
		return out
	}
}

// only returns r when ok, and no row otherwise.
func only(ok bool, r Row) []Row {
	if !ok {
		return nil
	}
	return []Row{r}
}

func each(items []string, row func(string) Row) []Row {
	out := make([]Row, 0, len(items))
	for _, it := range items {
		out = append(out, row(it))
	}
	return out
}

// Object returns v1's object of r as people read it: its kind and
// namespace/name.
func (r Row) Object() string {
	return r.object(plain)
}

// V2Object returns v2's object of r as people read it, "-" when v2 has
// none.
func (r Row) V2Object() string {
	return r.v2Object(plain)
}

// objectOf names an object of kind, with name formatting its names.
func objectOf(name func(string) string, kind, namespace, object string) string {
	switch {
	case kind == KindLabel:
		return "Label " + name(object) + " on Namespace " + name(namespace)
	case namespace == "":
		return kind + " " + name(object)
	default:
		return kind + " " + name(namespace+"/"+object)
	}
}

// Change says, in a few words, what the migration does with the object:
// what v2 gets, and when v1's goes.
func (r Row) Change() string {
	s := string(r.Fate)
	if r.At != "" {
		s += " at " + string(r.At)
	}
	if r.V1Deleted != "" {
		s += "; v1's deleted at " + string(r.V1Deleted)
	}
	return s
}

func (r Row) object(name func(string) string) string {
	return objectOf(name, r.Kind, r.Namespace, r.V1)
}

func (r Row) v2Object(name func(string) string) string {
	if r.V2 == "" {
		return "-"
	}
	kind := r.Kind
	if r.V2Kind != "" {
		kind = r.V2Kind
	}
	ns := r.Namespace
	switch r.V2Namespace {
	case "":
	case clusterScoped:
		ns = ""
	default:
		ns = r.V2Namespace
	}
	return objectOf(name, kind, ns, r.V2)
}

func plain(s string) string { return s }
