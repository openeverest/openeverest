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

// The tool reads and writes the fields of engine and OpenEverest custom
// resources by name, as strings: a wrong name reads nothing, and a test
// whose fixture repeats the wrong name passes (openeverest/openeverest#4049
// read status.completedAt of a PerconaPGBackup, whose field is
// status.completed). These tests check every such name against the CRDs
// that define it, rather than against fixtures.
package v1tov2_test

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	olmcrds "github.com/operator-framework/api/crds"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// The CRDs the tests check against, by name.
//
// Those of the engines and of v1 are in testdata/crds, as JSON: the CRD of
// each kind the tool reads, its storage version only, without
// descriptions, cut by
//
//	yq -o=json -I=0 'select(.kind == "CustomResourceDefinition" and (.spec.names.kind | test("^(KINDS)$"))) | .spec.versions |= map(select(.storage) | del(.additionalPrinterColumns)) | del(.metadata.annotations) | del(.metadata.labels) | del(.. | select(tag == "!!map" and (.description | tag) == "!!str") | .description)'
//
// from deploy/crd.yaml of the operators the providers run (pxc-1.20.0,
// psmdb-1.24.0, pg-3.1.1), and from config/crd/bases of everest-operator
// v1.17.0, the oldest v1 the tool migrates, whose CRDs v1.18.0 keeps.
// v2's are those of api/crds, and OLM's those of the
// operator-framework/api module.
const (
	pxcCRD          = "perconaxtradbclusters.pxc.percona.com"
	psmdbCRD        = "perconaservermongodbs.psmdb.percona.com"
	pgCRD           = "perconapgclusters.pgv2.percona.com"
	pgBackupCRD     = "perconapgbackups.pgv2.percona.com"
	psmdbBackupCRD  = "perconaservermongodbbackups.psmdb.percona.com"
	pxcBackupCRD    = "perconaxtradbclusterbackups.pxc.percona.com"
	dcCRD           = "databaseclusters.everest.percona.com"
	dcbCRD          = "databaseclusterbackups.everest.percona.com"
	dcrCRD          = "databaseclusterrestores.everest.percona.com"
	dijCRD          = "dataimportjobs.everest.percona.com"
	v1StorageCRD    = "backupstorages.everest.percona.com"
	v1MonitoringCRD = "monitoringconfigs.everest.percona.com"
	lbcCRD          = "loadbalancerconfigs.everest.percona.com"
	pspCRD          = "podschedulingpolicies.everest.percona.com"
	instanceCRD     = "instances.core.openeverest.io"
	backupCRD       = "backups.backup.openeverest.io"
	storageCRD      = "backupstorages.backup.openeverest.io"
	destinationCRD  = "monitoringdestinations.monitoring.openeverest.io"
	subscriptionCRD = "subscriptions.operators.coreos.com"
	installPlanCRD  = "installplans.operators.coreos.com"
	csvCRD          = "clusterserviceversions.operators.coreos.com"
)

// engineCRDs are the CRDs of the Percona custom resources.
//
//nolint:gochecknoglobals // a constant list
var engineCRDs = []string{pxcCRD, psmdbCRD, pgCRD}

// scopes are the CRDs of the custom resources each function or
// declaration of the tool names fields of, by directory and name (a
// method's after its receiver's type). Each field path a scope names must
// be a field of one of its CRDs: from the root of the object when it
// starts with spec or status, from within it otherwise.
//
//nolint:gochecknoglobals // the table the tests check
var scopes = map[string][]string{
	"adopt.Database.clusterSecrets":  engineCRDs,
	"adopt.Database.pmmOff":          {instanceCRD},
	"adopt.Database.usersSecret":     {pxcCRD, psmdbCRD},
	"adopt.adoption.backupTo":        {backupCRD},
	"adopt.adoption.checkConnection": {instanceCRD},
	"adopt.adoption.createConverted": {backupCRD},
	"adopt.adoption.createOrReplace": {backupCRD},
	"adopt.adoption.pgBackupAfter":   {pgBackupCRD},
	"adopt.adoption.sourceMetadata":  {instanceCRD, dcCRD},
	"adopt.adoption.v2Backup":        {pgBackupCRD},
	"adopt.adoption.waitPITRWindow":  {instanceCRD},
	"adopt.adoption.waitSucceeded":   {backupCRD},
	"adopt.backupClass":              {instanceCRD},
	"adopt.backupCluster":            {pxcBackupCRD, psmdbBackupCRD, pgBackupCRD},
	"adopt.backupStoragesPath":       {pxcCRD, psmdbCRD},
	"adopt.backupType":               {psmdbBackupCRD, pgBackupCRD},
	"adopt.clusterState":             engineCRDs,
	"adopt.instanceConditions":       {instanceCRD},
	"adopt.marksOf":                  {pxcBackupCRD},
	"adopt.pitrEnabledPath":          {pxcCRD},
	"adopt.pitrStoragePath":          {pxcCRD},
	"adopt.pitrStorages":             {instanceCRD},
	"adopt.pmmEnabledPath":           engineCRDs,
	"adopt.pmmPath":                  engineCRDs,
	"adopt.providerOf":               {instanceCRD},
	"adopt.repo1Storage":             {instanceCRD},
	"adopt.retargetPITR":             {pxcCRD},
	"adopt.storageLocation":          {storageCRD},
	"adopt.storagePITRStatus":        {instanceCRD},
	"adopt.v1BackupsOf":              {dcbCRD},
	"adopt.v1FieldOps":               engineCRDs,
	"assess.checkBufferPool":         {pxcCRD},
	"assess.pxcMemory":               {pxcCRD},
	"cli.instanceReady":              {instanceCRD},

	"convert/backup.ConvertInstanceBackup": {dcCRD},
	"convert/backup.convertPGPITR":         {dcCRD},
	"convert/backup.convertPITR":           {dcCRD},
	"convert/backup.convertPSMDBPITR":      {dcCRD},
	"convert/backup.convertPXCPITR":        {dcCRD},
	"convert/backup.enablePITR":            {dcCRD},
	"convert/backup.convertStorage":        {v1StorageCRD},
	"convert/backup.storageLocation":       {v1StorageCRD},
	"convert/backup.storageParameters":     {v1StorageCRD},
	"convert/backup.storageTLS":            {v1StorageCRD},

	"convert/instance.component.perconaAffinity":           {pxcCRD, psmdbCRD},
	"convert/instance.component.resources":                 engineCRDs,
	"convert/instance.converter.checkLoadBalancerConfig":   {dcCRD, lbcCRD},
	"convert/instance.converter.checkPodSchedulingPolicy":  {dcCRD, pspCRD},
	"convert/instance.converter.checkPostgresVersion":      {pgCRD},
	"convert/instance.converter.convertPSMDB":              {psmdbCRD},
	"convert/instance.converter.convertPXC":                {pxcCRD},
	"convert/instance.converter.convertPostgreSQL":         {pgCRD},
	"convert/instance.converter.operatorTopologyKey":       {psmdbCRD},
	"convert/instance.converter.patroniParameters":         {pgCRD},
	"convert/instance.converter.pgBouncer":                 {pgCRD},
	"convert/instance.converter.pgReplicasService":         {pgCRD},
	"convert/instance.converter.pgTLS":                     {pgCRD},
	"convert/instance.converter.pgUsers":                   {pgCRD},
	"convert/instance.converter.proxySQLStorage":           {pxcCRD},
	"convert/instance.converter.psmdbBackupAgentResources": {psmdbCRD},
	"convert/instance.converter.psmdbReplsets":             {psmdbCRD},
	"convert/instance.converter.psmdbSecrets":              {psmdbCRD},
	"convert/instance.converter.psmdbSharding":             {psmdbCRD},
	"convert/instance.converter.psmdbTLS":                  {psmdbCRD},
	"convert/instance.converter.pxcProxy":                  {pxcCRD},
	"convert/instance.converter.pxcTLS":                    {pxcCRD},
	"convert/instance.converter.topologyOf":                {psmdbCRD},
	"convert/instance.issuerOf":                            engineCRDs,
	"convert/instance.serviceOf":                           engineCRDs,

	"convert/monitoring.convertConfig":  {v1MonitoringCRD},
	"convert/monitoring.destinationTLS": {v1MonitoringCRD},
	"convert/monitoring.tokenCopy":      {v1MonitoringCRD},
	"convert/monitoring.drop":           {dcCRD},
	"convert/monitoring.instanceParams": {dcCRD},

	"finalize.Check":                   {dcCRD},
	"finalize.instanceReady":           {instanceCRD},
	"finalize.readsCredentials":        engineCRDs,
	"helmx.SetSubscriptionStartingCSV": {subscriptionCRD},
	"inventory.CollectorFailing":       {pxcCRD},
	"inventory.Database.setPercona":    engineCRDs,
	"inventory.Engine.pmmSecretPath":   engineCRDs,
	"inventory.databaseRefs":           {dcCRD},
	"inventory.newOperator":            {csvCRD},
	"inventory.pmmClient":              engineCRDs,
	"ledger.InitImageField":            {pxcCRD, psmdbCRD},
	"ledger.builder.olm":               {subscriptionCRD, csvCRD},
	"ledger.builder.olmOperator":       {subscriptionCRD},
	"plan.backupPaths":                 {pxcCRD, psmdbCRD},
	"plan.builder.storages":            {v1StorageCRD},
	"prepare.ensureBackup":             {dcbCRD},
	"prepare.readBackup":               {dcbCRD},

	"rollback.databasesNotReady":         append([]string{dcCRD}, engineCRDs...),
	"rollback.deleteConverted":           {backupCRD},
	"rollback.failedPlan":                {installPlanCRD},
	"rollback.marksMutation":             {pxcBackupCRD},
	"rollback.olmNamespace.approve":      {installPlanCRD},
	"rollback.pendingCSVs":               {csvCRD},
	"rollback.subscriptionsNotReady":     {subscriptionCRD},
	"rollback.subscriptionsStuck":        {subscriptionCRD},
	"switchover.crSettled":               engineCRDs,
	"switchover.crVersion":               engineCRDs,
	"switchover.switcher.createStorages": {storageCRD, destinationCRD},
}

// notCustomResources are the scopes that name fields of objects that
// aren't custom resources the tests have the CRD of, and of what.
//
//nolint:gochecknoglobals // the table the tests check
var notCustomResources = map[string]string{
	"apihealth.availableCondition":     "APIService",
	"apihealth.unavailableAPIServices": "APIService",
	"finalize.crds":                    "CustomResourceDefinition",
	"finalize.servedVersion":           "CustomResourceDefinition",
	"helmx.clean":                      "any object of a Helm release",
	"ledger.ServerTLSSecret":           "the values of v1's Helm release",
	"ledger.builder.apiServices":       "APIService",
	"ledger.builder.v1Objects":         "CustomResourceDefinition",
	"ledger.builder.webhooks":          "admission webhook configuration",
	"ledger.storageVersion":            "CustomResourceDefinition",
	"rollback.cleanObject":             "any object v1 exported",
	"rollback.crdKind":                 "CustomResourceDefinition",
	"rollback.freezeCRD":               "CustomResourceDefinition",
	"rollback.freezeProbe":             "CustomResourceDefinition",
	"rollback.listVersion":             "CustomResourceDefinition",
	"rollback.restoreTargetPorts":      "Service",
	"rollback.rollback.reinstallV1":    "Deployment",
	"rollback.serviceMutation":         "Service",
	"rollback.unfreezeCRD":             "CustomResourceDefinition",
	"rollback.upsertPlatform":          "Secret",
	"rollback.v2CRDs":                  "CustomResourceDefinition",
	"switchover.apiServiceAvailable":   "APIService",
	"switchover.switcher.freeze":       "Deployment and StatefulSet",
	"switchover.v1APIService":          "APIService",
}

// freeForm are the field paths, by scope, that are read within a field
// whose CRD lets it hold any field, and that the tests can't check.
//
//nolint:gochecknoglobals // the table the tests check
var freeForm = map[string][]string{
	// spec.patroni.dynamicConfiguration is Patroni's configuration.
	"convert/instance.converter.patroniParameters": {"postgresql", "parameters"},
}

// keyedPaths are field paths the tool reads with a key it holds in a
// variable, or by indexing a map, which the tests can't find in its code,
// by the CRD of the objects it reads them of.
//
//nolint:gochecknoglobals // the table the tests check
var keyedPaths = map[string][]string{
	pxcCRD: slices.Concat(
		[]string{"spec.haproxy.exposePrimary", "spec.proxysql.expose"},
		serviceAnnotations("spec.pxc.expose", "spec.haproxy.exposePrimary", "spec.proxysql.expose"),
	),
	psmdbCRD: slices.Concat(
		[]string{
			"spec.replsets[].arbiter.enabled", "spec.replsets[].nonvoting.enabled", "spec.replsets[].hidden.enabled",
			"spec.replsets[].size", "spec.replsets[].resources", "spec.replsets[].volumeSpec",
			"spec.replsets[].configuration", "spec.replsets[].affinity",
			"spec.replsets[].expose.serviceAnnotations", "spec.sharding.mongos.expose.serviceAnnotations",
		},
		serviceAnnotations("spec.replsets[].expose", "spec.sharding.mongos.expose"),
	),
	pgCRD: slices.Concat(
		[]string{
			"spec.secrets.customTLSSecret.name", "spec.secrets.customReplicationTLSSecret.name",
			"spec.secrets.customRootCATLSSecret.name", "spec.users[].secretName",
		},
		serviceAnnotations("spec.expose", "spec.proxy.pgBouncer.expose"),
	),
	pspCRD: {
		"spec.affinityConfig.pxc.engine", "spec.affinityConfig.pxc.proxy",
		"spec.affinityConfig.psmdb.engine", "spec.affinityConfig.psmdb.proxy", "spec.affinityConfig.psmdb.configServer",
		"spec.affinityConfig.postgresql.engine", "spec.affinityConfig.postgresql.proxy",
	},
	instanceCRD: {
		"status.backup.storages[].name", "status.backup.storages[].location", "status.conditions[].type",
	},
	storageCRD:     {"status.conditions[].type"},
	destinationCRD: {"status.conditions[].type"},
}

// serviceAnnotations returns the annotations of the Service specs at paths.
func serviceAnnotations(paths ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, p+".annotations")
	}
	return out
}

// decodeStructs are the tool's structs that decode a part of a v1 custom
// resource, by directory and name, and the CRD of that custom resource.
//
//nolint:gochecknoglobals // the table the tests check
var decodeStructs = map[string]string{
	"inventory.v1DatabaseCluster":           dcCRD,
	"inventory.v1DatabaseClusterBackup":     dcbCRD,
	"inventory.v1DatabaseClusterRestore":    dcrCRD,
	"inventory.v1DataImportJob":             dijCRD,
	"inventory.v1BackupStorage":             v1StorageCRD,
	"inventory.v1MonitoringConfig":          v1MonitoringCRD,
	"convert/backup.v1Backup":               dcCRD,
	"convert/backup.v1BackupStorage":        v1StorageCRD,
	"convert/monitoring.v1Monitoring":       dcCRD,
	"convert/monitoring.v1MonitoringConfig": v1MonitoringCRD,
}

// TestSourcePathsExistInCRDs checks that every field path the tool's code
// names is a field of the CRDs of its scope, and that every scope that
// names one is in scopes or notCustomResources, so that a new one is
// checked too.
func TestSourcePathsExistInCRDs(t *testing.T) {
	t.Parallel()
	crds := loadCRDs(t)
	used := make(map[string]bool)
	for _, sp := range sourcePaths(t) {
		used[sp.scope] = true
		if _, ok := notCustomResources[sp.scope]; ok {
			continue
		}
		names, ok := scopes[sp.scope]
		if !assert.Truef(t, ok,
			"%s: %s names %s: add it to scopes, with the CRDs of the objects it names it of, or to notCustomResources",
			sp.at, sp.scope, sp.path,
		) {
			continue
		}
		if slices.Contains(freeForm[sp.scope], sp.path) {
			continue
		}
		var errs []error
		for _, name := range names {
			schema, ok := crds[name]
			require.Truef(t, ok, "no CRD %s", name)
			errs = append(errs, resolveIn(schema, sp.path))
		}
		if !slices.Contains(errs, nil) {
			assert.Failf(t, "not a field of its CRDs", "%s: %s names %s: %v", sp.at, sp.scope, sp.path, errors.Join(errs...))
		}
	}
	for scope := range scopes {
		assert.Truef(t, used[scope], "scopes names %s, which names no field", scope)
	}
	for scope := range notCustomResources {
		assert.Truef(t, used[scope], "notCustomResources names %s, which names no field", scope)
	}
}

// TestKeyedPathsExistInCRDs checks that every field path of keyedPaths is
// a field of its CRD.
func TestKeyedPathsExistInCRDs(t *testing.T) {
	t.Parallel()
	crds := loadCRDs(t)
	for _, name := range slices.Sorted(maps.Keys(keyedPaths)) {
		schema, ok := crds[name]
		if !assert.Truef(t, ok, "no CRD %s", name) {
			continue
		}
		var missing []string
		for _, p := range keyedPaths[name] {
			if err := resolve(schema, p); err != nil {
				missing = append(missing, err.Error())
			}
		}
		assert.Emptyf(t, missing, "keyedPaths names fields %s doesn't have", name)
	}
}

// TestDecodeStructsMatchCRDs checks that every field of the structs that
// decode a v1 custom resource is a field of its CRD, and that every such
// struct is in decodeStructs.
func TestDecodeStructsMatchCRDs(t *testing.T) {
	t.Parallel()
	crds := loadCRDs(t)
	structs := sourceStructs(t)
	for _, key := range slices.Sorted(maps.Keys(structs)) {
		name, ok := decodeStructs[key]
		if !assert.Truef(t, ok, "%s decodes a spec or a status: add it to decodeStructs, with the CRD it decodes", key) {
			continue
		}
		schema, ok := crds[name]
		if !assert.Truef(t, ok, "no CRD %s", name) {
			continue
		}
		var missing []string
		for _, p := range structs[key] {
			if err := resolve(schema, p); err != nil {
				missing = append(missing, err.Error())
			}
		}
		assert.Emptyf(t, missing, "%s decodes fields %s doesn't have", key, name)
	}
	for key := range decodeStructs {
		assert.Containsf(t, structs, key, "decodeStructs names %s, which the tool doesn't declare", key)
	}
}

// TestResolve checks that resolve tells the fields of a CRD from the
// fields it doesn't have.
func TestResolve(t *testing.T) {
	t.Parallel()
	crds := loadCRDs(t)
	for _, tc := range []struct {
		crd, path string
		ok        bool
	}{
		{pgBackupCRD, "status.completed", true},
		{pgBackupCRD, "status.completedAt", false}, // openeverest/openeverest#4049
		{backupCRD, "status.completedAt", true},
		{instanceCRD, "spec.backup.storages[].pitr.enabled", true},
		{instanceCRD, "spec.backup.storages.pitr.enabled", false},
		{instanceCRD, "spec.backup.storage", false},
		{pgCRD, "spec.patroni.dynamicConfiguration.postgresql.parameters", true},
		{pgCRD, "spec.patroni.dynamicConfigurations", false},
		{dcCRD, "spec.engine.resources.limits.cpu", true},
	} {
		err := resolve(crds[tc.crd], tc.path)
		assert.Equalf(t, tc.ok, err == nil, "%s %s: %v", tc.crd, tc.path, err)
	}
	for _, tc := range []struct {
		crd, path string
		ok        bool
	}{
		{instanceCRD, "pitr.earliestRestorableTime", true},
		{instanceCRD, "pitr.earliestRestorable", false},
		{pgCRD, "dataVolumeClaimSpec", true},
		{pgCRD, "postgresql.parameters", false}, // within Patroni's free-form configuration only
	} {
		err := resolveIn(crds[tc.crd], tc.path)
		assert.Equalf(t, tc.ok, err == nil, "%s %s: %v", tc.crd, tc.path, err)
	}
}

// resolveIn returns an error when path isn't a field of schema: from its
// root when path starts with spec or status, else from within any of its
// objects that declares the first field of path.
func resolveIn(schema *apiextensionsv1.JSONSchemaProps, path string) error {
	if first, _, _ := strings.Cut(path, "."); first == "spec" || first == "status" {
		return resolveItems(schema, path, true)
	}
	first, _, _ := strings.Cut(path, ".")
	var found bool
	var last error
	walkSchema(schema, func(node *apiextensionsv1.JSONSchemaProps) bool {
		if _, ok := node.Properties[first]; !ok {
			return true
		}
		found = true
		last = resolveItems(node, path, true)
		return last != nil
	})
	switch {
	case !found:
		return fmt.Errorf("no object has a field %s", first)
	case last != nil:
		return last
	}
	return nil
}

// walkSchema calls fn with schema and every schema within it, until fn
// returns false.
func walkSchema(schema *apiextensionsv1.JSONSchemaProps, fn func(*apiextensionsv1.JSONSchemaProps) bool) bool {
	if !fn(schema) {
		return false
	}
	for _, k := range slices.Sorted(maps.Keys(schema.Properties)) {
		p := schema.Properties[k]
		if !walkSchema(&p, fn) {
			return false
		}
	}
	if schema.Items != nil && schema.Items.Schema != nil && !walkSchema(schema.Items.Schema, fn) {
		return false
	}
	if schema.AdditionalProperties != nil && schema.AdditionalProperties.Schema != nil {
		return walkSchema(schema.AdditionalProperties.Schema, fn)
	}
	return true
}

// resolve returns an error when path isn't a field of schema. A path is
// dotted, and [] stands for the items of a list. Within a field that
// preserves unknown fields, every path is.
func resolve(schema *apiextensionsv1.JSONSchemaProps, path string) error {
	return resolveItems(schema, path, false)
}

// resolveItems is resolve, which, with items, also takes a field of a list
// for a field of its items, as the tool's code names them.
func resolveItems(schema *apiextensionsv1.JSONSchemaProps, path string, items bool) error {
	node := schema
	var at []string
	for tok := range strings.SplitSeq(strings.ReplaceAll(path, "[]", ".[]"), ".") {
		if tok == "" {
			continue
		}
		preserves := node.XPreserveUnknownFields != nil && *node.XPreserveUnknownFields
		if items && tok != "[]" && node.Type == "array" && node.Items != nil && node.Items.Schema != nil {
			node = node.Items.Schema
			preserves = node.XPreserveUnknownFields != nil && *node.XPreserveUnknownFields
		}
		switch p, ok := node.Properties[tok]; {
		case tok == "[]":
			if node.Type != "array" || node.Items == nil || node.Items.Schema == nil {
				return fmt.Errorf("%s is of type %q, not a list", strings.Join(at, "."), node.Type)
			}
			node = node.Items.Schema
		case ok:
			node = &p
		case node.AdditionalProperties != nil && node.AdditionalProperties.Schema != nil:
			node = node.AdditionalProperties.Schema
		case preserves:
			return nil
		case node.Type == "array":
			return fmt.Errorf("%s is a list: name its items with []", strings.Join(at, "."))
		default:
			where := strings.Join(at, ".")
			if where == "" {
				where = "the object"
			}
			fields := strings.Join(slices.Sorted(maps.Keys(node.Properties)), ", ")
			return fmt.Errorf("%s has no field %s; it has %s", where, tok, fields)
		}
		at = append(at, tok)
	}
	return nil
}

func loadCRDs(t *testing.T) map[string]*apiextensionsv1.JSONSchemaProps {
	t.Helper()
	crds := make(map[string]*apiextensionsv1.JSONSchemaProps)
	add := func(crd *apiextensionsv1.CustomResourceDefinition) {
		for _, v := range crd.Spec.Versions {
			if v.Storage && v.Schema != nil && v.Schema.OpenAPIV3Schema != nil {
				crds[crd.Name] = v.Schema.OpenAPIV3Schema
			}
		}
	}
	for _, crd := range []*apiextensionsv1.CustomResourceDefinition{
		olmcrds.Subscription(), olmcrds.InstallPlan(), olmcrds.ClusterServiceVersion(),
	} {
		add(crd)
	}
	for _, glob := range []string{"testdata/crds/*.json", "../../api/crds/*.openeverest.io_*.yaml"} {
		files, err := filepath.Glob(glob)
		require.NoError(t, err)
		require.NotEmptyf(t, files, "no CRDs at %s", glob)
		for _, file := range files {
			data, err := os.ReadFile(file) //nolint:gosec // the test's own files
			require.NoError(t, err)
			d := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
			for {
				var crd apiextensionsv1.CustomResourceDefinition
				err := d.Decode(&crd)
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err, file)
				if crd.Kind == "CustomResourceDefinition" {
					add(&crd)
				}
			}
		}
	}
	return crds
}

// sourcePath is a field path the tool's code names, where, and in which
// function or declaration of which package: its scope.
type sourcePath struct {
	path  string
	at    string
	scope string
}

var (
	pointerPath = regexp.MustCompile(`^/(spec|status)(/[A-Za-z0-9_-]+)+$`)
	dottedPath  = regexp.MustCompile(`^(spec|status)((\.[A-Za-z0-9_-]+)|(\[[0-9*]*\]))+$`)
	indexToken  = regexp.MustCompile(`\[[0-9*]*\]`)
)

// pathCalls are the functions whose string arguments are a field path: those
// of unstructured, and the tool's own that wrap them.
//
//nolint:gochecknoglobals // a lookup table
var pathCalls = map[string]bool{
	"NestedString": true, "NestedBool": true, "NestedInt64": true, "NestedFloat64": true,
	"NestedMap": true, "NestedSlice": true, "NestedStringMap": true, "NestedStringSlice": true,
	"NestedFieldNoCopy": true, "NestedFieldCopy": true, "RemoveNestedField": true,
	"SetNestedField": true, "SetNestedMap": true, "SetNestedSlice": true,
	"SetNestedStringMap": true, "SetNestedStringSlice": true,
	// adopt
	"timeField": true,
	// convert/instance
	"object": true, "str": true, "boolean": true, "list": true,
	"stringMap": true, "stringSlice": true, "int32At": true, "replicas": true,
}

// sourcePaths returns the field paths the tool's code names: the string
// arguments of the calls that read or write a field, which firstString
// takes one each of, and the JSON pointers and dotted paths it spells out.
func sourcePaths(t *testing.T) []sourcePath {
	t.Helper()
	var paths []sourcePath
	fset := token.NewFileSet()
	var scope string
	add := func(n ast.Node, tokens ...string) {
		parts := make([]string, 0, len(tokens))
		for _, tok := range tokens {
			parts = append(parts, strings.Split(indexToken.ReplaceAllString(tok, ""), ".")...)
		}
		paths = append(paths, sourcePath{path: strings.Join(parts, "."), at: fset.Position(n.Pos()).String(), scope: scope})
	}
	walkSources(t, fset, func(f *ast.File) {
		fileConsts := stringConsts(f.Decls)
		dir := filepath.ToSlash(filepath.Dir(fset.Position(f.Pos()).Filename))
		for _, decl := range f.Decls {
			scope = dir + "." + declName(decl)
			consts := fileConsts
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				// The constants a function declares hide the file's.
				consts = maps.Clone(fileConsts)
				var local []ast.Decl
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if d, ok := n.(*ast.DeclStmt); ok {
						local = append(local, d.Decl)
					}
					return true
				})
				maps.Copy(consts, stringConsts(local))
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					name := calledName(n)
					if name == "firstString" && len(n.Args) > 1 {
						for _, arg := range n.Args[1:] {
							if s, ok := stringValue(arg, consts); ok {
								add(n, s)
							}
						}
					}
					if !pathCalls[name] || n.Ellipsis.IsValid() {
						return true
					}
					if tokens, ok := pathArgs(n, consts); ok {
						add(n, tokens...)
					}
				case *ast.BasicLit:
					s, ok := stringValue(n, nil)
					switch {
					case !ok:
					case pointerPath.MatchString(s):
						add(n, strings.Split(s[1:], "/")...)
					case dottedPath.MatchString(s):
						add(n, s)
					}
				}
				return true
			})
		}
	})
	return paths
}

// declName returns the name of decl: that of its function, after the type
// of a method's receiver, or the first a declaration of types, constants
// or variables declares.
func declName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil || len(d.Recv.List) == 0 {
			return d.Name.Name
		}
		typ := d.Recv.List[0].Type
		if star, ok := typ.(*ast.StarExpr); ok {
			typ = star.X
		}
		if g, ok := typ.(*ast.IndexExpr); ok {
			typ = g.X
		}
		if id, ok := typ.(*ast.Ident); ok {
			return id.Name + "." + d.Name.Name
		}
		return d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.ValueSpec:
				return s.Names[0].Name
			case *ast.TypeSpec:
				return s.Name.Name
			}
		}
	}
	return ""
}

// calledName returns the name of the function or method n calls.
func calledName(n *ast.CallExpr) string {
	switch fun := n.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	}
	return ""
}

// pathArgs returns the field path the arguments of n spell: its string
// arguments after the object, and after the value SetNestedField and the
// like set, up to one that isn't a string, as the default replicas takes.
// It returns false when a field of the path is a variable, which the
// tables name instead.
func pathArgs(n *ast.CallExpr, consts map[string]string) ([]string, bool) {
	args := n.Args
	if strings.HasPrefix(calledName(n), "Set") && len(args) > 2 {
		args = args[2:]
	}
	var tokens []string
	for _, arg := range args {
		s, ok := stringValue(arg, consts)
		switch {
		case ok:
			tokens = append(tokens, s)
		case len(tokens) == 0:
		case isLiteral(arg):
			return tokens, true
		default:
			return nil, false
		}
	}
	return tokens, len(tokens) > 0
}

// isLiteral reports whether e is a literal that isn't a string.
func isLiteral(e ast.Expr) bool {
	l, ok := e.(*ast.BasicLit)
	return ok && l.Kind != token.STRING
}

// sourceStructs returns the field paths of the struct types of the tool
// that decode a spec or a status of v1: its top-level types named v1...
// with a field tagged spec or status, by package and name.
func sourceStructs(t *testing.T) map[string][]string {
	t.Helper()
	types := make(map[string]map[string]*ast.StructType) // by directory, by name
	fset := token.NewFileSet()
	walkSources(t, fset, func(f *ast.File) {
		pkg := filepath.ToSlash(filepath.Dir(fset.Position(f.Pos()).Filename))
		if types[pkg] == nil {
			types[pkg] = make(map[string]*ast.StructType)
		}
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				ts := spec.(*ast.TypeSpec) //nolint:forcetypeassert // a type declaration holds type specs.
				if st, ok := ts.Type.(*ast.StructType); ok {
					types[pkg][ts.Name.Name] = st
				}
			}
		}
	})
	out := make(map[string][]string)
	for pkg, byName := range types {
		for name, st := range byName {
			if !strings.HasPrefix(name, "v1") {
				continue
			}
			if tags := topTags(st); slices.Contains(tags, "spec") || slices.Contains(tags, "status") {
				out[pkg+"."+name] = structPaths(byName, st, "", 0)
			}
		}
	}
	return out
}

// topTags returns the JSON names of the fields of st.
func topTags(st *ast.StructType) []string {
	var tags []string
	for _, f := range st.Fields.List {
		if name, _ := jsonName(f); name != "" {
			tags = append(tags, name)
		}
	}
	return tags
}

// structPaths returns the field paths of st, under prefix: those of its
// fields, and of the fields of the structs of the same package they hold.
func structPaths(types map[string]*ast.StructType, st *ast.StructType, prefix string, depth int) []string {
	if depth > 10 {
		return nil
	}
	var paths []string
	for _, f := range st.Fields.List {
		name, inline := jsonName(f)
		if name == "" && !inline {
			continue
		}
		p := prefix
		if !inline {
			p = strings.TrimPrefix(prefix+"."+name, ".")
			paths = append(paths, p)
		}
		typ := f.Type
		for {
			switch e := typ.(type) {
			case *ast.StarExpr:
				typ = e.X
				continue
			case *ast.ArrayType:
				typ = e.Elt
				p += "[]"
				continue
			}
			break
		}
		switch e := typ.(type) {
		case *ast.StructType:
			paths = append(paths, structPaths(types, e, p, depth+1)...)
		case *ast.Ident:
			if inner, ok := types[e.Name]; ok {
				paths = append(paths, structPaths(types, inner, p, depth+1)...)
			}
		}
	}
	return paths
}

// jsonName returns the name f has in JSON, and whether its fields are
// inlined in its parent's: an embedded struct without a name.
func jsonName(f *ast.Field) (string, bool) {
	tag := ""
	if f.Tag != nil {
		s, _ := strconv.Unquote(f.Tag.Value)
		tag = reflect.StructTag(s).Get("json")
	}
	name, _, _ := strings.Cut(tag, ",")
	switch {
	case name == "-":
		return "", false
	case name != "":
		return name, false
	case len(f.Names) == 0:
		return "", tag == "" || strings.HasPrefix(tag, ",")
	case tag == "" && f.Names[0].IsExported():
		return f.Names[0].Name, false
	}
	return "", false
}

// walkSources calls fn with every Go file of the tool but its tests and
// test helpers.
func walkSources(t *testing.T, fset *token.FileSet, fn func(*ast.File)) {
	t.Helper()
	err := filepath.WalkDir(".", func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && slices.Contains([]string{"testdata", "kubetest", "v1test"}, d.Name()):
			return filepath.SkipDir
		case d.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go"):
			return nil
		}
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		fn(f)
		return nil
	})
	require.NoError(t, err)
}

// stringConsts returns the string constants decls declare.
func stringConsts(decls []ast.Decl) map[string]string {
	consts := make(map[string]string)
	for _, decl := range decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			v := spec.(*ast.ValueSpec) //nolint:forcetypeassert // a const declaration holds value specs.
			for i, name := range v.Names {
				if i < len(v.Values) {
					if s, ok := stringValue(v.Values[i], nil); ok {
						consts[name.Name] = s
					}
				}
			}
		}
	}
	return consts
}

// stringValue returns the string e is: a literal, or a constant of consts.
func stringValue(e ast.Expr, consts map[string]string) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[e.Name]
		return s, ok
	}
	return "", false
}
