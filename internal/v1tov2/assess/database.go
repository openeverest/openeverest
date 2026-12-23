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

package assess

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

const (
	// perconaReady is the status.state of a ready Percona custom resource.
	perconaReady = "ready"
	// backupFailed is the state of a DatabaseClusterBackup that failed,
	// which has nothing to keep.
	backupFailed = "Failed"
	// minPMMMajor is the oldest major version of PMM v2 supports.
	minPMMMajor = 3
	// maxListed is how many backups a message names.
	maxListed = 3
)

// No remedy suggests what deletes data. In v1, deleting a backup deletes
// its data, and deleting a database deletes its backups.
const (
	remedyUnknownEngine         = "None: v1's engines are pxc, psmdb and postgresql. Check the DatabaseCluster's spec.engine.type."
	remedyPaused                = "Resume it in v1 and wait until it is ready, " + remedyRunAgain
	remedyNotReady              = "Wait until it is ready, or fix it in v1, " + remedyRunAgain
	remedyPMMVersionUnknown     = "Make sure that the PMM server is PMM 3, which v2 requires, and that v1 can reach it."
	remedyPerconaClusterMissing = "Find out in v1 why it is missing: v1 recreates it while the database's operator runs. " +
		"Then run assess again."
	remedySplitHorizonDNS = "None: v1 can't turn split-horizon DNS off for an existing database, so the installation stays on v1 " +
		"while this database uses it. To have the data in a database without split-horizon DNS, restore a backup of it into a new " +
		"database in v1."
	remedyAzureBackupStorage = "In v1, point the backup schedules and point-in-time recovery that write to it at S3 storage, or remove " +
		"those schedules and turn point-in-time recovery off, then run assess again."
	remedyAzureBackups = "To have a backup that v2 can restore, take a new backup of the database to S3 storage in v1 before upgrading."
	remedyGCSBackups   = "To have a backup that v2 can restore, take a new backup of the database to Amazon S3 or another " +
		"S3-compatible storage in v1 before upgrading."
	remedyGCSStorage = "In v1, point the backup schedules and point-in-time recovery that write to it at Amazon S3 or " +
		"another S3-compatible storage, or remove those schedules and turn point-in-time recovery off, then run assess " +
		"again. Backups already in Google Cloud Storage stay there."
	remedyPMM2Monitoring = "Upgrade the PMM server to PMM 3 and wait until v1 reports its new version in the MonitoringConfig's " +
		"status.pmmServerVersion, or turn monitoring off for the database in v1. Then run assess again."
	remedyPMM2Server     = "Upgrade the PMM server to PMM 3, or turn monitoring off for the database in v1. Then run assess again."
	remedyPMMUnreachable = "Run assess where it can reach the PMM server, so that it checks that the server is PMM 3, which v2 " +
		"requires, or check it yourself: a PMM 2 server's monitoring would be lost in v2. If it is PMM 2, upgrade it to PMM 3 or " +
		"turn monitoring off for the database in v1 first."
	remedyPMM2Client = "Upgrade the PMM server to PMM 3 and, in v1, monitor the database with a MonitoringConfig of it that " +
		"sets no PMM image, or a PMM 3 one (percona/pmm-client:3): v1 then gives the database a PMM 3 client and token. Or turn " +
		"monitoring off for the database in v1. Then run assess again."
	remedyOperationInProgress = "Wait until v1 is done with it, " + remedyRunAgain + " If it seems stuck, look into it in v1, " +
		"from its status and the operator's logs."
)

func checkEngine(_ *Input, db *inventory.Database) []Finding {
	gvk, ok := db.Engine.PerconaGVK()
	if !ok {
		msg := fmt.Sprintf("The database's engine, %q, isn't one of v1's, so no v2 provider can take it over.", db.Engine)
		return []Finding{blocker(UnknownEngine, msg, remedyUnknownEngine)}
	}
	if db.Percona == nil {
		msg := fmt.Sprintf("The %s v1 renders the database into doesn't exist, so there is no cluster for v2 to take over.", gvk.Kind)
		return []Finding{blocker(PerconaClusterMissing, msg, remedyPerconaClusterMissing)}
	}
	return nil
}

// checkRunning blocks on databases that are paused or not ready: v2 takes
// over running databases only.
func checkRunning(_ *Input, db *inventory.Database) []Finding {
	if db.Paused {
		return []Finding{blocker(Paused, "The database is paused.", remedyPaused)}
	}
	var problems []string
	if !db.Ready() {
		if db.Status == "" {
			problems = append(problems, "v1 reports no status for it")
		} else {
			problems = append(problems, "v1 reports it as "+db.Status)
		}
	}
	if p := db.Percona; p != nil && p.State != perconaReady {
		if p.State == "" {
			problems = append(problems, "its "+p.Kind+" has no state")
		} else {
			problems = append(problems, "its "+p.Kind+" is "+p.State)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	msg := "The database isn't ready: " + strings.Join(problems, ", and ") + "."
	if p := db.Percona; p != nil && inventory.CollectorFailing(p.Object) {
		hint := inventory.CollectorHint(db.Name)
		return []Finding{blocker(NotReady, msg, strings.ToUpper(hint[:1])+hint[1:]+". "+remedyNotReady)}
	}
	return []Finding{blocker(NotReady, msg, remedyNotReady)}
}

func checkSplitHorizonDNS(_ *Input, db *inventory.Database) []Finding {
	if db.SplitHorizonDNSConfigName == "" {
		return nil
	}
	msg := fmt.Sprintf("The database uses split-horizon DNS, with SplitHorizonDNSConfig %s, which v2 doesn't support.", db.SplitHorizonDNSConfigName)
	return []Finding{blocker(SplitHorizonDNS, msg, remedySplitHorizonDNS)}
}

// checkAzureBackupStorage blocks on the Azure storages the database writes
// to: those its backup schedules, enabled or not, and its point-in-time
// recovery, when enabled, use. The upgrade would carry them over.
func checkAzureBackupStorage(in *Input, db *inventory.Database) []Finding {
	var out []Finding
	for _, name := range db.BackupStorageNames() {
		if !isAzure(in.Inventory, db.Namespace, name) {
			continue
		}
		uses := strings.Join(storageUses(db, name), " and ")
		msg := fmt.Sprintf("The database writes to BackupStorage %s, which is Azure Blob Storage, with its %s. ", name, uses) +
			"v2 doesn't support Azure Blob Storage."
		out = append(out, blocker(AzureBackupStorage, msg, remedyAzureBackupStorage))
	}
	return out
}

// checkGCSStorage blocks on the Google Cloud Storage storages a MongoDB or
// PostgreSQL database writes to, as checkAzureBackupStorage does: v2's
// backup classes of those engines don't accept Google Cloud Storage yet,
// and v1's path to it, its S3 interoperability API, hasn't been verified
// with v2's backup tools.
func checkGCSStorage(in *Input, db *inventory.Database) []Finding {
	if db.Engine != inventory.EnginePSMDB && db.Engine != inventory.EnginePostgreSQL {
		return nil
	}
	var out []Finding
	for _, name := range db.BackupStorageNames() {
		bs := backupStorage(in.Inventory, db.Namespace, name)
		if bs == nil || !bs.GCS() {
			continue
		}
		uses := strings.Join(storageUses(db, name), " and ")
		msg := fmt.Sprintf("The database writes to BackupStorage %s, which is Google Cloud Storage (%s), with its %s. ", name, bs.EndpointURL, uses) +
			fmt.Sprintf("v2 doesn't back %s databases up to Google Cloud Storage yet.", engineName(db.Engine))
		out = append(out, blocker(GCSStorage, msg, remedyGCSStorage))
	}
	return out
}

// engineName names the engine e as people know it.
func engineName(e inventory.Engine) string {
	switch e {
	case inventory.EnginePSMDB:
		return "MongoDB"
	case inventory.EnginePostgreSQL:
		return "PostgreSQL"
	case inventory.EnginePXC:
		return "MySQL"
	default:
		return string(e)
	}
}

// checkGCSBackups warns about the backups of a MongoDB or PostgreSQL
// database kept in Google Cloud Storage: v2 lists them, but can't restore
// those engines from there yet.
func checkGCSBackups(in *Input, db *inventory.Database) []Finding {
	if db.Engine != inventory.EnginePSMDB && db.Engine != inventory.EnginePostgreSQL {
		return nil
	}
	byStorage := keptBackups(in.Inventory, db)
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(byStorage)) {
		bs := backupStorage(in.Inventory, db.Namespace, name)
		if bs == nil || !bs.GCS() {
			continue
		}
		backups := byStorage[name]
		are, them, their := "are", "them", "Their"
		if len(backups) == 1 {
			are, them, their = "is", "it", "Its"
		}
		msg := fmt.Sprintf("%s of the database (%s) %s kept in BackupStorage %s, which is Google Cloud Storage. v2 lists %s, "+
			"but can't restore a %s database from Google Cloud Storage yet. %s data stays in the bucket %s: the upgrade "+
			"doesn't touch it.",
			plural(len(backups), "backup"), listNames(backups), are, name, them, engineName(db.Engine), their, bs.Bucket,
		)
		out = append(out, warning(GCSBackups, msg, remedyGCSBackups))
	}
	return out
}

// checkAzureBackups warns about the database's backups kept in Azure
// storage: the upgrade leaves them where they are, but v2 can't use them.
func checkAzureBackups(in *Input, db *inventory.Database) []Finding {
	byStorage := keptBackups(in.Inventory, db)
	storages := make([]string, 0, len(byStorage))
	for name := range byStorage {
		storages = append(storages, name)
	}
	slices.Sort(storages)

	var out []Finding
	for _, name := range storages {
		if !isAzure(in.Inventory, db.Namespace, name) {
			continue
		}
		bs := backupStorage(in.Inventory, db.Namespace, name)
		backups := byStorage[name]
		are, them, their := "are", "them", "Their"
		if len(backups) == 1 {
			are, them, their = "is", "it", "Its"
		}
		kept := fmt.Sprintf("%s of the database (%s) %s kept in BackupStorage %s, which is Azure Blob Storage.",
			plural(len(backups), "backup"), listNames(backups), are, name,
		)
		unused := fmt.Sprintf("v2 won't list %s or restore from %s.", them, them)
		stays := fmt.Sprintf("%s data stays in the Azure container %s: the upgrade doesn't touch it.", their, bs.Bucket)
		out = append(out, warning(AzureBackups, kept+" "+unused+" "+stays, remedyAzureBackups))
	}
	return out
}

// PMM2Monitored reports whether db, of the installation inv, is monitored
// by a PMM 2 server: the blocker PMM2Monitoring, which, ignored, has the
// database migrated without monitoring.
func PMM2Monitored(inv *inventory.Inventory, db *inventory.Database) bool {
	return slices.ContainsFunc(checkMonitoring(&Input{Inventory: inv}, db), func(f Finding) bool { return f.Code == PMM2Monitoring })
}

func checkMonitoring(in *Input, db *inventory.Database) []Finding {
	if db.MonitoringConfigName == "" {
		return nil
	}
	// v1 keeps a MonitoringConfig that a database uses from being deleted.
	mc := monitoringConfig(in.Inventory, db.Namespace, db.MonitoringConfigName)
	if mc == nil {
		return nil
	}
	monitored := fmt.Sprintf("The database is monitored with MonitoringConfig %s, of PMM server %s", mc.Name, mc.URL)
	server, asked := in.PMMServers[mc.Key()]
	answered, answeredOK := pmmMajor(server.Version)
	switch {
	case asked && answeredOK && answered < minPMMMajor:
		msg := fmt.Sprintf("%s, which answers that it is version %s. v2 supports PMM 3 only.", monitored, server.Version)
		return []Finding{blocker(PMM2Monitoring, msg, remedyPMM2Server)}
	case asked && answeredOK:
		// v1 1.17 and 1.18 write PMM 3 credentials whatever the server, so
		// the server's answer is what tells; the client can still be set
		// up for PMM 2.
		return pmmClientFindings(monitored, db, true)
	}
	if major, ok := pmmMajor(mc.PMMServerVersion); ok {
		if major >= minPMMMajor {
			return nil
		}
		msg := fmt.Sprintf("%s, version %s. v2 supports PMM 3 only.", monitored, mc.PMMServerVersion)
		return []Finding{blocker(PMM2Monitoring, msg, remedyPMM2Monitoring)}
	}
	if !asked {
		return pmmClientFindings(monitored, db, false)
	}
	// assess asked, and the server didn't answer: v1's PMM 3 credentials
	// don't tell that it is PMM 3.
	why := server.Error
	if server.Version != "" {
		why = fmt.Sprintf("it answered the version %q, which isn't a version", server.Version)
	}
	msg := fmt.Sprintf("%s, but v1 didn't record the version of the PMM server, and assess couldn't learn it from the server: %s.",
		monitored, why,
	)
	return append(pmmClientFindings(monitored, db, true), warning(PMMVersionUnknown, msg, remedyPMMUnreachable))
}

// pmmClientFindings checks the PMM client v1 set up for db: a PMM 2 client
// image, or a PMM 2 API key without a PMM 3 token, blocks. When serverKnown
// is false, a client that tells nothing gets the warning PMMVersionUnknown.
func pmmClientFindings(monitored string, db *inventory.Database, serverKnown bool) []Finding {
	pmm := db.PMM
	if pmm == nil {
		pmm = &inventory.PMMClient{}
	}
	major, imageKnown := pmmClientMajor(pmm.Image)
	switch {
	case imageKnown && major < minPMMMajor:
		msg := fmt.Sprintf("%s, and v1 runs the PMM 2 client %s for it. v2 supports PMM 3 only.", monitored, pmm.Image)
		return []Finding{blocker(PMM2Monitoring, msg, remedyPMM2Client)}
	case pmm.TokenKey == "" && pmm.APIKeyKey != "":
		msg := fmt.Sprintf("%s, and v1 gave its PMM client a PMM 2 API key (%s, in Secret %s), not a PMM 3 token. "+
			"v2 supports PMM 3 only.", monitored, pmm.APIKeyKey, pmm.Secret,
		)
		return []Finding{blocker(PMM2Monitoring, msg, remedyPMM2Client)}
	case pmm.TokenKey != "", serverKnown:
		return nil
	}
	msg := fmt.Sprintf("%s, but v1 didn't record the version of the PMM server, and the database's PMM client doesn't tell "+
		"whether it is PMM 3: %s.", monitored, pmmUnknown(db, pmm),
	)
	return []Finding{warning(PMMVersionUnknown, msg, remedyPMMVersionUnknown)}
}

// pmmUnknown says why the PMM client of db, pmm, doesn't tell the PMM it
// is set up for.
func pmmUnknown(db *inventory.Database, pmm *inventory.PMMClient) string {
	keys, _ := db.Engine.PMMKeys()
	switch {
	case db.Percona == nil:
		return "its Percona custom resource is missing"
	case pmm.Secret == "":
		return "its Percona custom resource names no Secret for the client's credentials"
	case !pmm.SecretFound:
		return fmt.Sprintf("Secret %s, of the client's credentials, doesn't exist", pmm.Secret)
	default:
		return fmt.Sprintf("Secret %s has neither a PMM 3 token (%s) nor a PMM 2 API key (%s)", pmm.Secret, keys.Token, keys.APIKey)
	}
}

func checkOperationsInProgress(in *Input, db *inventory.Database) []Finding {
	var out []Finding
	for _, o := range operations(in.Inventory) {
		if !o.inProgress || o.DatabaseKey() != db.Key() {
			continue
		}
		msg := fmt.Sprintf("%s %s is in progress (%s).", o.kind, o.Name, o.state())
		out = append(out, blocker(o.code, msg, remedyOperationInProgress))
	}
	return out
}

// storageUses returns what of db writes to the BackupStorage name: which
// backup schedules, enabled or not, and point-in-time recovery, if enabled.
func storageUses(db *inventory.Database, name string) []string {
	var uses []string
	for _, s := range db.Backup.Schedules {
		if s.BackupStorageName != name {
			continue
		}
		use := "backup schedule " + s.Name
		if !s.Enabled {
			use += " (disabled)"
		}
		uses = append(uses, use)
	}
	if pitr := db.Backup.PITR; pitr.Enabled && pitr.BackupStorageName == name {
		uses = append(uses, "point-in-time recovery")
	}
	return uses
}

// keptBackups returns the names of the backups of db that v1 finished
// without failing, by the BackupStorage they are kept in.
func keptBackups(inv *inventory.Inventory, db *inventory.Database) map[string][]string {
	byStorage := make(map[string][]string)
	for i := range inv.Backups {
		b := &inv.Backups[i]
		if b.DatabaseKey() == db.Key() && !b.InProgress() && b.State != backupFailed && b.BackupStorageName != "" {
			byStorage[b.BackupStorageName] = append(byStorage[b.BackupStorageName], b.Name)
		}
	}
	return byStorage
}

// listNames lists names, or the first few of them.
func listNames(names []string) string {
	if len(names) <= maxListed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxListed], ", "), len(names)-maxListed)
}

// backupStorageUsed reports whether a database of namespace writes to the
// BackupStorage name, or keeps backups in it.
func backupStorageUsed(inv *inventory.Inventory, namespace, name string) bool {
	for i := range inv.Databases {
		db := &inv.Databases[i]
		if db.Namespace != namespace {
			continue
		}
		if slices.Contains(db.BackupStorageNames(), name) {
			return true
		}
		if _, ok := keptBackups(inv, db)[name]; ok {
			return true
		}
	}
	return false
}

func isAzure(inv *inventory.Inventory, namespace, name string) bool {
	bs := backupStorage(inv, namespace, name)
	return bs != nil && bs.Type == inventory.BackupStorageTypeAzure
}

// monitoringConfigUsed reports whether a database uses the MonitoringConfig
// name of namespace.
func monitoringConfigUsed(inv *inventory.Inventory, namespace, name string) bool {
	return slices.ContainsFunc(inv.Databases, func(db inventory.Database) bool {
		return db.Namespace == namespace && db.MonitoringConfigName == name
	})
}

func backupStorage(inv *inventory.Inventory, namespace, name string) *inventory.BackupStorage {
	for i := range inv.BackupStorages {
		if bs := &inv.BackupStorages[i]; bs.Namespace == namespace && bs.Name == name {
			return bs
		}
	}
	return nil
}

func monitoringConfig(inv *inventory.Inventory, namespace, name string) *inventory.MonitoringConfig {
	for i := range inv.MonitoringConfigs {
		if mc := &inv.MonitoringConfigs[i]; mc.Namespace == namespace && mc.Name == name {
			return mc
		}
	}
	return nil
}

// pmmMajor returns the major version of a PMM server's version v. It returns
// false if v isn't a version, e.g. because v1 couldn't read it.
func pmmMajor(v string) (int, bool) {
	parsed, err := goversion.NewVersion(v)
	if err != nil {
		return 0, false
	}
	return parsed.Segments()[0], true
}

// pmmClientMajor returns the major version of the PMM client image, from
// its tag: 2 for percona/pmm-client:2.44.1. It returns false if the tag
// isn't a version, or the image has none.
func pmmClientMajor(image string) (int, bool) {
	image, _, _ = strings.Cut(image, "@")
	i := strings.LastIndex(image, ":")
	if i < 0 || strings.Contains(image[i:], "/") {
		return 0, false
	}
	return pmmMajor(image[i+1:])
}

// operation is a backup, restore or data import, whichever kind it is.
type operation struct {
	*inventory.Operation

	kind string
	// code is the code of a finding that the operation is in progress.
	code       Code
	inProgress bool
}

func (o operation) state() string {
	switch {
	case o.Deleting:
		return "being deleted"
	case o.State == "":
		return "not started yet"
	default:
		return o.State
	}
}

// operations returns the backups, restores and data imports of inv.
func operations(inv *inventory.Inventory) []operation {
	out := make([]operation, 0, len(inv.Backups)+len(inv.Restores)+len(inv.DataImports))
	for i := range inv.Backups {
		b := &inv.Backups[i]
		out = append(out, operation{Operation: &b.Operation, kind: "DatabaseClusterBackup", code: BackupInProgress, inProgress: b.InProgress()})
	}
	for i := range inv.Restores {
		r := &inv.Restores[i]
		out = append(out, operation{Operation: &r.Operation, kind: "DatabaseClusterRestore", code: RestoreInProgress, inProgress: r.InProgress()})
	}
	for i := range inv.DataImports {
		j := &inv.DataImports[i]
		out = append(out, operation{Operation: &j.Operation, kind: "DataImportJob", code: DataImportInProgress, inProgress: j.InProgress()})
	}
	return out
}
