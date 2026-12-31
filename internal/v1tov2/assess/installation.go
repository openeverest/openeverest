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
	"strings"

	goversion "github.com/hashicorp/go-version"

	"github.com/openeverest/openeverest/v2/internal/gitops"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// releaseDeployed is the status of a Helm release revision that installed
// or upgraded fine.
const releaseDeployed = "deployed"

const (
	remedyRunAgain  = "then run assess again."
	remedyNoRelease = "Leave --release out, so that the tool finds the release of v1's chart, or pass the name of that " +
		"release with --release. If v1 is installed in another namespace, pass it with --namespace."
	remedyNoReleaseFound = "If v1 is installed in another namespace, pass it with --namespace. everestctl installs v1 in " +
		"everest-system."
	remedyReleaseCandidates  = "Pass the name of the release of v1 with --release."
	remedyReleaseNotDeployed = "Finish or roll back the v1 install or upgrade, so that the release is deployed, " + remedyRunAgain
	remedyV1VersionUnknown   = "Check that the release is of OpenEverest v1's chart, openeverest, and pass the name of that " +
		"release with --release."
	remedyV1TooOld    = "Upgrade v1 to " + providers.MinimumV1Version + " or later with everestctl upgrade, " + remedyRunAgain
	remedyNoDatabases = "Nothing to do: the upgrade replaces v1 with v2 all the same. If you expected databases, check that " +
		"their namespaces have the label " + inventory.DBNamespaceLabel + "=" + inventory.DBNamespaceLabelValue + "."
	remedyDatabaseOutsideDBNamespaces = "v1 manages these databases if its operator's DB_NAMESPACES lists %[1]s. Make %[1]s a DB " +
		"namespace, so that the tool upgrades them with the others: kubectl label namespace %[1]s " +
		inventory.DBNamespaceLabel + "=" + inventory.DBNamespaceLabelValue + ", " + remedyRunAgain
	remedyUnusedAzureBackupStorage = "Nothing to do. To keep backups in v2, use S3 storage there."
	remedyUnusedPMM2Monitoring     = "Nothing to do. To monitor databases in v2, upgrade the PMM server to PMM 3, or use another " +
		"PMM 3 server there."
	remedyGitOpsArgoCD = "Before the migration, pause Argo CD for them: turn automated sync off in the Applications that manage " +
		"them (and self-heal and auto-prune with it), or delete those Applications without cascading. Once the databases are " +
		"adopted, replace the v1 objects in Git with the v2 ones the plan writes, before syncing again."
	remedyGitOpsFlux = "Before the migration, suspend the Flux Kustomizations and HelmReleases that manage them (flux suspend " +
		"kustomization <name>, flux suspend helmrelease <name>). Once the databases are adopted, replace the v1 objects in Git " +
		"with the v2 ones the plan writes, before resuming them."
	remedyGitOpsFleet = "Before the migration, pause the Fleet GitRepos that deploy them (spec.paused: true), so that Fleet " +
		"neither applies Git again nor corrects drift. Once the databases are adopted, replace the v1 objects in Git with the v2 " +
		"ones the plan writes, before unpausing them."
)

// maxGitOpsListed is how many objects a GitOpsManaged finding names.
const maxGitOpsListed = 5

func checkRelease(in *Input) []Finding {
	inv := in.Inventory
	rel := inv.Release
	switch {
	case rel == nil && len(inv.ReleaseCandidates) > 0:
		msg := fmt.Sprintf("%s has %d Helm releases of OpenEverest v1's chart, %s, so the tool can't tell which is v1.",
			inv.Namespace, len(inv.ReleaseCandidates), strings.Join(inv.ReleaseCandidates, ", "),
		)
		return []Finding{blocker(NoRelease, msg, remedyReleaseCandidates)}
	case rel == nil && in.ReleaseName == "":
		msg := fmt.Sprintf("There is no Helm release of OpenEverest v1's chart, openeverest 1.x, in %s, so the tool can't tell whether "+
			"OpenEverest v1 is installed there, or which version.", inv.Namespace,
		)
		return []Finding{blocker(NoRelease, msg, remedyNoReleaseFound)}
	case rel == nil:
		msg := fmt.Sprintf("There is no Helm release %s in %s, so the tool can't tell whether OpenEverest v1 is installed there, or which version.",
			in.ReleaseName, inv.Namespace,
		)
		return []Finding{blocker(NoRelease, msg, remedyNoRelease)}
	}
	if rel.Status != releaseDeployed {
		msg := fmt.Sprintf("The latest revision of Helm release %s in %s, revision %d, of v1 %s, is %s, not deployed.",
			rel.Name, rel.Namespace, rel.Revision, rel.AppVersion, rel.Status,
		)
		return []Finding{blocker(ReleaseNotDeployed, msg, remedyReleaseNotDeployed)}
	}
	return nil
}

func checkV1Version(in *Input) []Finding {
	rel := in.Inventory.Release
	if rel == nil {
		return nil
	}
	if rel.AppVersion == "" {
		msg := fmt.Sprintf("The chart of Helm release %s, %s %s, has no appVersion, so the tool can't tell which version of v1 it is: "+
			"it goes by the appVersion, never the chart version.", rel.Name, rel.Chart, rel.ChartVersion,
		)
		return []Finding{blocker(V1VersionUnknown, msg, remedyV1VersionUnknown)}
	}
	v, err := goversion.NewVersion(rel.AppVersion)
	if err != nil {
		msg := fmt.Sprintf("The appVersion of the chart of Helm release %s, %q, isn't a version, so the tool can't tell which version of v1 it is.",
			rel.Name, rel.AppVersion,
		)
		return []Finding{blocker(V1VersionUnknown, msg, remedyV1VersionUnknown)}
	}
	if v.LessThan(goversion.Must(goversion.NewVersion(providers.MinimumV1Version))) {
		msg := fmt.Sprintf("OpenEverest v1 %s is older than %s, the oldest version the tool upgrades.", rel.AppVersion, providers.MinimumV1Version)
		return []Finding{blocker(V1TooOld, msg, remedyV1TooOld)}
	}
	return nil
}

func checkDatabasesExist(in *Input) []Finding {
	inv := in.Inventory
	if len(inv.Databases) > 0 {
		return nil
	}
	namespaces := "none"
	if len(inv.DBNamespaces) > 0 {
		namespaces = strings.Join(inv.DBNamespaces, ", ")
	}
	msg := fmt.Sprintf("v1 manages no databases. Its DB namespaces: %s.", namespaces)
	return []Finding{warning(NoDatabases, msg, remedyNoDatabases)}
}

// checkDatabasesOutsideDBNamespaces blocks on DatabaseClusters outside the
// DB namespaces, one finding per namespace.
func checkDatabasesOutsideDBNamespaces(in *Input) []Finding {
	byNamespace := make(map[string][]string)
	var namespaces []string
	for _, r := range in.Inventory.DatabasesOutsideDBNamespaces {
		if _, ok := byNamespace[r.Namespace]; !ok {
			namespaces = append(namespaces, r.Namespace)
		}
		byNamespace[r.Namespace] = append(byNamespace[r.Namespace], fmt.Sprintf("%s (%s)", r.Name, r.Engine))
	}
	out := make([]Finding, 0, len(namespaces))
	for _, ns := range namespaces {
		msg := fmt.Sprintf("Namespace %s has DatabaseClusters but isn't a DB namespace: it doesn't have the label %s=%s. "+
			"The tool upgrades only the databases of the DB namespaces, and removing v1 would remove these: %s.",
			ns, inventory.DBNamespaceLabel, inventory.DBNamespaceLabelValue, strings.Join(byNamespace[ns], ", "),
		)
		out = append(out, blocker(DatabaseOutsideDBNamespaces, msg, fmt.Sprintf(remedyDatabaseOutsideDBNamespaces, ns)))
	}
	return out
}

func checkUnusedAzureBackupStorages(in *Input) []Finding {
	inv := in.Inventory
	var out []Finding
	for _, bs := range inv.BackupStorages {
		if bs.Type != inventory.BackupStorageTypeAzure || backupStorageUsed(inv, bs.Namespace, bs.Name) {
			continue
		}
		msg := fmt.Sprintf("BackupStorage %s/%s is Azure Blob Storage, which v2 doesn't support. ", bs.Namespace, bs.Name) +
			"No database uses it, so it isn't carried over to v2."
		out = append(out, warning(UnusedAzureBackupStorage, msg, remedyUnusedAzureBackupStorage))
	}
	return out
}

func checkUnusedPMM2Monitoring(in *Input) []Finding {
	inv := in.Inventory
	var out []Finding
	for _, mc := range inv.MonitoringConfigs {
		if major, ok := pmmMajor(mc.PMMServerVersion); !ok || major >= minPMMMajor || monitoringConfigUsed(inv, mc.Namespace, mc.Name) {
			continue
		}
		msg := fmt.Sprintf("MonitoringConfig %s/%s is of PMM server %s, version %s; v2 supports PMM 3 only. ",
			mc.Namespace, mc.Name, mc.URL, mc.PMMServerVersion,
		) + "No database uses it, so it isn't carried over to v2."
		out = append(out, warning(UnusedPMM2Monitoring, msg, remedyUnusedPMM2Monitoring))
	}
	return out
}

// checkOrphanOperations blocks on backups, restores and data imports in
// progress whose database doesn't exist: v1 still has to finish them.
func checkOrphanOperations(in *Input) []Finding {
	inv := in.Inventory
	databases := make(map[string]bool, len(inv.Databases))
	for i := range inv.Databases {
		databases[inv.Databases[i].Key()] = true
	}
	var out []Finding
	for _, o := range operations(inv) {
		if !o.inProgress || databases[o.DatabaseKey()] {
			continue
		}
		msg := fmt.Sprintf("%s %s of database %s, which doesn't exist, is in progress (%s).", o.kind, o.Key(), o.Database, o.state())
		out = append(out, blocker(o.code, msg, remedyOperationInProgress))
	}
	return out
}

// checkGitOps warns, once per GitOps controller, about the v1 objects it
// applies that the migration removes or changes: the controller would put
// them back.
func checkGitOps(in *Input) []Finding {
	inv := in.Inventory
	byManager := make(map[string][]string)
	add := func(g *gitops.Controller, what string) {
		if g == nil {
			return
		}
		mark := g.Mark
		if g.Object != "" {
			mark += " on its " + g.Object
		}
		byManager[g.Manager] = append(byManager[g.Manager], fmt.Sprintf("%s (%s)", what, mark))
	}
	if inv.Release != nil {
		add(inv.Release.GitOps, fmt.Sprintf("the Helm release %s/%s of OpenEverest v1", inv.Release.Namespace, inv.Release.Name))
	}
	for i := range inv.DBNamespaceReleases {
		r := &inv.DBNamespaceReleases[i]
		add(r.GitOps, fmt.Sprintf("the Helm release %s/%s", r.Namespace, r.Name))
	}
	add(inv.NamespaceGitOps, "Namespace "+inv.Namespace)
	for _, ns := range inv.DBNamespaces {
		if g, ok := inv.DBNamespacesGitOps[ns]; ok {
			add(&g, "Namespace "+ns)
		}
	}
	for i := range inv.Databases {
		add(inv.Databases[i].GitOps, "DatabaseCluster "+inv.Databases[i].Key())
	}
	for i := range inv.BackupStorages {
		bs := &inv.BackupStorages[i]
		add(bs.GitOps, fmt.Sprintf("BackupStorage %s/%s", bs.Namespace, bs.Name))
	}
	for i := range inv.MonitoringConfigs {
		add(inv.MonitoringConfigs[i].GitOps, "MonitoringConfig "+inv.MonitoringConfigs[i].Key())
	}

	var out []Finding
	for _, m := range []struct{ manager, remedy string }{
		{gitops.ArgoCD, remedyGitOpsArgoCD},
		{gitops.Flux, remedyGitOpsFlux},
		{gitops.Fleet, remedyGitOpsFleet},
	} {
		manager := m.manager
		objs := byManager[manager]
		if len(objs) == 0 {
			continue
		}
		listed := strings.Join(objs, ", ")
		if len(objs) > maxGitOpsListed {
			listed = fmt.Sprintf("%s and %d more", strings.Join(objs[:maxGitOpsListed], ", "), len(objs)-maxGitOpsListed)
		}
		msg := fmt.Sprintf("%s manages v1 objects that the migration removes or changes: %s. While it runs, it will fight the "+
			"migration: it puts back what the migration removes, and reverts what it changes.", manager, listed,
		)
		out = append(out, warning(GitOpsManaged, msg, m.remedy))
	}
	return out
}
