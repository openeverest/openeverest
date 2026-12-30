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

package instance

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/blang/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	structuraldefaulting "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/api/v2/crds"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller" //nolint:depguard // test oracle: the helpers the providers render images with
	"github.com/openeverest/openeverest/provider-runtime/v2/validation" //nolint:depguard // test oracle: the checks the providers' admission runs
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// This file checks a conversion against what adopting its Instance does.
//
// admit runs the checks the API server and a provider's admission webhook run
// on an Instance without the provider's own code or the cluster.
//
// rendersLive renders the Instance into the fields of the custom resource the
// conversion copies, as each provider's Sync does in the release the Provider
// fixture comes from (testdata/README.md), and asserts the cluster has them
// already, once the operator's defaults apply to both. Affinities are compared
// as the pods get them: the operator turns an anti-affinity topology key into
// a required anti-affinity among the component's pods. A change to one of the
// providers' Sync for these fields needs the same change here.

// percona-server-mongodb's default replica set configuration.
const psmdbDefaultConfiguration = `
      operationProfiling:
        mode: slowOp
`

// admit asserts the Instance passes the API server's validation of the
// Instance CRD and the checks provider-runtime's admission webhook runs
// before the provider's own Validate: the parameters against the schemas the
// Provider declares, each component against its topology's supportedFields,
// and the topology, components and versions against the catalog.
func admit(t *testing.T, in *oecorev1.Instance, p *oecorev1.Provider) {
	t.Helper()
	res := validation.Run(t.Context(), declaredOnly{}, controller.ValidationInput{Instance: in.DeepCopy(), Provider: p})
	assert.Empty(t, res.Errors, "provider admission: %s", validation.Summary(res.Errors))
	assert.Empty(t, res.Warnings, "provider admission")

	raw, err := crds.CRDs.ReadFile("core.openeverest.io_instances.yaml")
	require.NoError(t, err)
	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, yaml.Unmarshal(raw, crd))
	require.Len(t, crd.Spec.Versions, 1)
	schema := &apiextensions.JSONSchemaProps{}
	require.NoError(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(
		crd.Spec.Versions[0].Schema.OpenAPIV3Schema, schema, nil))
	structural, err := structuralschema.NewStructural(schema)
	require.NoError(t, err)
	validator, _, err := apiextensionsvalidation.NewSchemaValidator(schema)
	require.NoError(t, err)

	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(in)
	require.NoError(t, err)
	structuraldefaulting.Default(obj, structural)
	errs := apiextensionsvalidation.ValidateCustomResource(nil, obj, validator)
	celErrs, _ := cel.NewValidator(structural, true, celconfig.PerCallLimit).
		Validate(t.Context(), nil, structural, obj, nil, celconfig.RuntimeCELCostBudget)
	errs = append(errs, celErrs...)
	assert.Empty(t, errs, "Instance CRD: %s", validation.Summary(errs))
}

// declaredOnly stands in for a provider's own Validate, which needs its code.
type declaredOnly struct{}

func (declaredOnly) Validate(controller.ValidationInput) controller.ValidationResult {
	return controller.ValidationResult{}
}

// rendersLive asserts the provider renders what the cluster runs, but for the
// fields in skip, which the conversion reports as changed.
func rendersLive(t *testing.T, in Input, res *Result, skip ...string) {
	t.Helper()
	differences, compared := renderedDifferences(t, in, res, skip...)
	assert.Empty(t, differences, "the provider renders what the cluster doesn't run")
	assert.Positive(t, compared)
}

// renderedDifferences returns the fields the provider renders otherwise than
// the cluster runs them, but for those in skip, and how many it compared.
func renderedDifferences(t *testing.T, in Input, res *Result, skip ...string) ([]string, int) {
	t.Helper()
	live := object(in.Database.Percona.Object.Object, "spec")
	require.NotNil(t, live)
	inst := res.Instance
	var rendered map[string]any
	var fields, secrets []string
	var effective func(map[string]any, string)
	switch in.Database.Engine {
	case inventory.EnginePXC:
		rendered, fields = renderPXC(t, inst, in.Provider, live), pxcFields(inst)
		secrets, effective = []string{"secretsName"}, effectivePXC
	case inventory.EnginePSMDB:
		rendered, fields = renderPSMDB(t, inst, in.Provider), psmdbFields(inst)
		secrets = []string{"secrets.users", "secrets.encryptionKey", "secrets.keyFile"}
		effective = effectivePSMDB
	case inventory.EnginePostgreSQL:
		rendered, fields, effective = renderPG(t, inst, in.Provider, live), pgFields(inst), effectivePG
	default:
		t.Fatalf("engine %s", in.Database.Engine)
	}
	live, rendered = normalized(t, live), normalized(t, rendered)
	effective(live, inst.Name)
	effective(rendered, inst.Name)
	// A Secret may be copied to more names than the provider renders: v1's
	// users to v2's name and to v1's, for releases before v2's name.
	copies := make(map[string][]string)
	for _, c := range res.SecretCopies {
		copies[c.Source] = append(copies[c.Source], c.Target)
	}
	for _, path := range secrets {
		v, ok := lookup(live, path).(string)
		if r, _ := lookup(rendered, path).(string); ok && slices.Contains(copies[v], r) {
			set(live, path, r)
		}
	}

	var differences []string
	compared := 0
	for _, path := range fields {
		if isSkipped(path, skip) {
			continue
		}
		compared++
		if l, r := lookup(live, path), lookup(rendered, path); !assert.ObjectsAreEqual(l, r) {
			differences = append(differences, fmt.Sprintf("spec.%s: the cluster runs %v, the provider renders %v", path, l, r))
		}
	}
	return differences, compared
}

// isSkipped reports whether path is one of skip, or holds or is held by one.
func isSkipped(path string, skip []string) bool {
	for _, s := range skip {
		if path == s || strings.HasPrefix(path, s+".") || strings.HasPrefix(s, path+".") {
			return true
		}
	}
	return false
}

func pxcFields(in *oecorev1.Instance) []string {
	proxy := in.Spec.Components[componentProxy].Type
	expose := map[string]string{pxcHAProxy: "exposePrimary", pxcProxySQL: "expose"}[proxy]
	fields := []string{
		"pxc.size", "pxc.resources", "pxc.volumeSpec.persistentVolumeClaim.resources.requests.storage",
		"pxc.volumeSpec.persistentVolumeClaim.storageClassName", "pxc.configuration", "pxc.image",
		"pxc.expose.type", "pxc.expose.annotations", "pxc.expose.loadBalancerSourceRanges", "pxc.affinity",
		proxy + ".enabled", proxy + ".size", proxy + ".resources", proxy + ".image", proxy + ".configuration",
		proxy + "." + expose + ".type", proxy + "." + expose + ".annotations",
		proxy + "." + expose + ".loadBalancerSourceRanges", proxy + ".affinity",
		"secretsName", "sslSecretName", "sslInternalSecretName", "tls.enabled", "tls.issuerConf", "tls.SANs",
	}
	if proxy == pxcProxySQL {
		fields = append(fields,
			"proxysql.volumeSpec.persistentVolumeClaim.resources.requests.storage",
			"proxysql.volumeSpec.persistentVolumeClaim.storageClassName",
		)
	}
	return fields
}

// renderPXC renders what provider-percona-xtradb-cluster's SyncPXC
// (provider.go, proxy_resources.go, scheduling.go, tls.go) renders of the
// fields pxcFields lists, for the cluster whose spec is live.
func renderPXC(t *testing.T, in *oecorev1.Instance, p *oecorev1.Provider, live map[string]any) map[string]any {
	t.Helper()
	engine, proxy := in.Spec.Components[componentEngine], in.Spec.Components[componentProxy]
	tls := tlsOf(t, in)
	expose := map[string]string{pxcHAProxy: "exposePrimary", pxcProxySQL: "expose"}[proxy.Type]
	require.NotEmpty(t, expose, "proxy type %q", proxy.Type)

	pvc := map[string]any{"resources": map[string]any{"requests": map[string]any{"storage": "6Gi"}}}
	if s := engine.Storage; s != nil {
		if !s.Size.IsZero() {
			pvc["resources"] = map[string]any{"requests": map[string]any{"storage": s.Size.String()}}
		}
		if s.StorageClass != nil && *s.StorageClass != "" {
			pvc["storageClassName"] = *s.StorageClass
		}
	}
	// Without a configuration, SyncPXC generates one from the resources,
	// which no v1 cluster has: the conversion must copy the cluster's.
	configuration := configurationOf(t, engine)
	require.NotEmpty(t, configuration, "components[engine].parameters.configuration")

	bundle := versionBundle(t, in, p)
	image := cmp.Or(engine.Image,
		controller.GetImageForVersion(&p.Spec, componentEngine, bundle[componentEngine]),
		controller.GetDefaultImageForComponent(&p.Spec, componentEngine),
	)
	proxyImage := cmp.Or(proxy.Image, imageOfType(p, proxy.Type, bundle[componentProxy]), controller.GetDefaultImage(&p.Spec, proxy.Type))

	issuer := map[string]any(nil)
	if tls.Issuer != nil {
		issuer = map[string]any{"name": tls.Issuer.Name, "kind": tls.Issuer.Kind, "group": cmp.Or(tls.Issuer.Group, "cert-manager.io")}
	}
	enabled := tls.Mode != tlsModeDisabled
	var names []string
	if enabled {
		names = tls.AdditionalNames
	}
	rendered := map[string]any{
		"pxc": map[string]any{
			"size":          replicasOr(engine.Replicas, 3),
			"resources":     engine.Resources,
			"volumeSpec":    map[string]any{"persistentVolumeClaim": pvc},
			"configuration": configuration,
			"expose":        exposeOf(engine.Service),
			"affinity":      pxcAffinityOf(t, p, engine.SchedulingPolicy, corev1.LabelHostname, pxcLabels(in.Name, "pxc")),
			"image":         image,
		},
		proxy.Type: map[string]any{
			"enabled":       true,
			"size":          replicasOr(proxy.Replicas, 2),
			"resources":     cmp.Or(proxy.Resources, pxcDefaultProxyResources()),
			"image":         proxyImage,
			"configuration": configurationOf(t, proxy),
			expose:          exposeOf(proxy.Service),
			"affinity":      pxcAffinityOf(t, p, proxy.SchedulingPolicy, affinityOff, pxcLabels(in.Name, proxy.Type)),
		},
		"secretsName":           usersSecretName(string(inventory.EnginePXC), in.Name),
		"sslSecretName":         tls.CertificateSecretName,
		"sslInternalSecretName": cmp.Or(tls.InternalCertificateSecretName, in.Name+"-ssl-internal"),
		"tls":                   map[string]any{"enabled": enabled, "issuerConf": issuer, "SANs": names},
	}
	if proxy.Type == pxcProxySQL {
		set(rendered, "proxysql.volumeSpec", proxySQLVolume(t, proxy.Storage, engine.Storage, object(live, "proxysql", "volumeSpec")))
	}
	return rendered
}

// pxcDefaultProxyResources are the resources the PXC provider gives a proxy
// whose component sets none.
func pxcDefaultProxyResources() *corev1.ResourceRequirements {
	list := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("256Mi")}
	return &corev1.ResourceRequirements{Limits: list, Requests: list.DeepCopy()}
}

// proxySQLVolume renders ProxySQL's volume as the PXC provider's
// proxySQLVolumeSpec does over the cluster's volume, existing: it keeps an
// emptyDir, and keeps the claim but for its size, which only grows to the
// component's or the 2Gi default, and its class, which it sets only when the
// claim has none.
func proxySQLVolume(t *testing.T, storage, engineStorage *oecorev1.Storage, existing map[string]any) map[string]any {
	t.Helper()
	if existing["emptyDir"] != nil {
		return map[string]any{"emptyDir": make(map[string]any)}
	}
	claim := &corev1.PersistentVolumeClaimSpec{}
	if raw := object(existing, "persistentVolumeClaim"); raw != nil {
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(raw, claim))
	}
	if claim.Resources.Requests == nil {
		claim.Resources.Requests = corev1.ResourceList{}
	}
	size := resource.MustParse("2Gi")
	if storage != nil && !storage.Size.IsZero() {
		size = storage.Size
	}
	if current, ok := claim.Resources.Requests[corev1.ResourceStorage]; ok && current.Cmp(size) > 0 {
		size = current
	}
	claim.Resources.Requests[corev1.ResourceStorage] = size
	if claim.StorageClassName == nil || *claim.StorageClassName == "" {
		switch {
		case storage != nil && storage.StorageClass != nil && *storage.StorageClass != "":
			claim.StorageClassName = storage.StorageClass
		case engineStorage != nil && engineStorage.StorageClass != nil && *engineStorage.StorageClass != "":
			claim.StorageClassName = engineStorage.StorageClass
		}
	}
	out, err := runtime.DefaultUnstructuredConverter.ToUnstructured(claim)
	require.NoError(t, err)
	return map[string]any{"persistentVolumeClaim": out}
}

// effectivePXC applies the defaults the Percona Operator for MySQL applies
// to the fields pxcFields lists.
func effectivePXC(spec map[string]any, name string) {
	defaults(spec, map[string]any{
		"sslSecretName":         name + "-ssl",
		"sslInternalSecretName": name + "-ssl-internal",
		"tls.enabled":           true,
	})
	defaultIssuerGroup(spec, "tls.issuerConf")
	for _, component := range []string{"pxc", pxcHAProxy, pxcProxySQL} {
		podAffinity(spec, component+".affinity", pxcLabels(name, component))
	}
}

func psmdbFields(in *oecorev1.Instance) []string {
	fields := []string{
		"image", "sharding.enabled", "backup.image", "backup.resources",
		"secrets.users", "secrets.encryptionKey", "secrets.keyFile", "secrets.ssl", "secrets.sslInternal",
		"tls.mode", "tls.issuerConf",
	}
	shards := 1
	if in.GetTopologyType() == topologySharded {
		shards = int(numShardsOf(in))
		fields = append(fields,
			"sharding.configsvrReplSet.size", "sharding.configsvrReplSet.resources",
			"sharding.configsvrReplSet.configuration", "sharding.configsvrReplSet.affinity",
			"sharding.configsvrReplSet.volumeSpec.persistentVolumeClaim.resources.requests.storage",
			"sharding.configsvrReplSet.volumeSpec.persistentVolumeClaim.storageClassName",
			"sharding.mongos.size", "sharding.mongos.resources", "sharding.mongos.configuration",
			"sharding.mongos.expose.type", "sharding.mongos.expose.annotations",
			"sharding.mongos.expose.loadBalancerSourceRanges", "sharding.mongos.affinity",
		)
	}
	for i := range shards {
		rs := fmt.Sprintf("replsets[%d].", i)
		fields = append(fields, rs+"name", rs+"size", rs+"configuration", rs+"resources", rs+"affinity",
			rs+"volumeSpec.persistentVolumeClaim.resources.requests.storage",
			rs+"volumeSpec.persistentVolumeClaim.storageClassName",
			rs+"expose.enabled", rs+"expose.type", rs+"expose.annotations", rs+"expose.loadBalancerSourceRanges",
		)
	}
	return fields
}

// renderPSMDB renders what provider-percona-server-mongodb's SyncPSMDB
// (provider.go, replsets.go, mongos.go, scheduling.go, backup.go, tls.go)
// renders of the fields psmdbFields lists. It leaves out the
// allowConnectionsWithoutCertificates TLS option, which waits for
// maintenance approval on a running cluster.
func renderPSMDB(t *testing.T, in *oecorev1.Instance, p *oecorev1.Provider) map[string]any {
	t.Helper()
	components := in.Spec.Components
	engine := components[componentEngine]
	sharded := in.GetTopologyType() == topologySharded
	bundle := versionBundle(t, in, p)
	tls := tlsOf(t, in)

	replset := func(name string, component oecorev1.ComponentSpec, expose bool, svc *oecorev1.Service) map[string]any {
		labels := psmdbLabels(in.Name, name, "mongod")
		if name == "cfg" {
			labels = psmdbLabels(in.Name, name, "cfg")
		}
		return map[string]any{
			"name":          name,
			"size":          replicasOr(component.Replicas, 3),
			"configuration": cmp.Or(configurationOf(t, component), psmdbDefaultConfiguration),
			"resources":     onlyCPUAndMemory(component.Resources),
			"volumeSpec":    map[string]any{"persistentVolumeClaim": mongodVolume(component.Storage)},
			"expose":        withEnabled(mongoExpose(svc), expose),
			"affinity":      psmdbAffinityOf(t, p, component.SchedulingPolicy, corev1.LabelHostname, labels),
		}
	}
	shards := int32(1)
	var engineService *oecorev1.Service
	if sharded {
		shards = numShardsOf(in)
	} else {
		engineService = engine.Service
	}
	replsets := make([]any, 0, shards)
	for i := range shards {
		replsets = append(replsets, replset(fmt.Sprintf("rs%d", i), engine, !sharded, engineService))
	}
	sharding := map[string]any{"enabled": sharded}
	if sharded {
		proxy := components[componentProxy]
		mongos := map[string]any{
			"size":      replicasOr(proxy.Replicas, 3),
			"resources": onlyCPUAndMemory(proxy.Resources),
			"expose":    mongoExpose(proxy.Service),
			"affinity":  psmdbAffinityOf(t, p, proxy.SchedulingPolicy, affinityOff, psmdbLabels(in.Name, "", "mongos")),
		}
		if c := configurationOf(t, proxy); c != "" {
			mongos["configuration"] = c
		}
		sharding["configsvrReplSet"] = replset("cfg", components[componentConfigServer], false, nil)
		sharding["mongos"] = mongos
	}

	// The backup agent's resources are atomic: unset gets 300m and 1G of
	// limits, and a set group is never completed from them.
	backupResources := onlyCPUAndMemory(components[componentBackupAgent].Resources)
	if backupResources == nil {
		backupResources = &corev1.ResourceRequirements{Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("1G"),
			corev1.ResourceCPU:    resource.MustParse("300m"),
		}}
	}

	tlsSpec := map[string]any{"mode": cmp.Or(tls.Mode, "preferTLS")}
	if tls.Issuer != nil {
		tlsSpec["issuerConf"] = map[string]any{"name": tls.Issuer.Name, "kind": cmp.Or(tls.Issuer.Kind, "Issuer"), "group": cmp.Or(tls.Issuer.Group, "cert-manager.io")}
	}
	return map[string]any{
		"image": cmp.Or(engine.Image,
			controller.GetImageForVersion(&p.Spec, componentEngine, bundle[componentEngine]),
			controller.GetDefaultImageForComponent(&p.Spec, componentEngine),
		),
		"replsets": replsets,
		"sharding": sharding,
		"backup": map[string]any{
			"image": cmp.Or(controller.GetImageForVersion(&p.Spec, componentBackupAgent, bundle[componentBackupAgent]),
				controller.GetDefaultImageForComponent(&p.Spec, componentBackupAgent),
			),
			"resources": backupResources,
		},
		"secrets": map[string]any{
			"users":         usersSecretName(string(inventory.EnginePSMDB), in.Name),
			"encryptionKey": in.Name + "-mongodb-encryption-key",
			"ssl":           tls.CertificateSecretName,
			"sslInternal":   cmp.Or(tls.InternalCertificateSecretName, in.Name+"-ssl-internal"),
		},
		"tls": tlsSpec,
	}
}

// effectivePSMDB applies the defaults the Percona Operator for MongoDB
// applies to the fields psmdbFields lists.
func effectivePSMDB(spec map[string]any, name string) {
	defaults(spec, map[string]any{
		"secrets.users":         psmdbDefaultUsersSecret,
		"secrets.encryptionKey": name + "-mongodb-encryption-key",
		"secrets.keyFile":       name + "-mongodb-keyfile",
		"secrets.ssl":           name + "-ssl",
		"secrets.sslInternal":   name + "-ssl-internal",
		"tls.mode":              "preferTLS",
		"sharding.enabled":      false,
	})
	defaultIssuerGroup(spec, "tls.issuerConf")
	if replsets, ok := lookup(spec, "replsets").([]any); ok {
		for i := range replsets {
			rs, _ := lookup(spec, fmt.Sprintf("replsets[%d].name", i)).(string)
			podAffinity(spec, fmt.Sprintf("replsets[%d].affinity", i), psmdbLabels(name, rs, "mongod"))
			defaults(spec, map[string]any{fmt.Sprintf("replsets[%d].expose.type", i): string(corev1.ServiceTypeClusterIP)})
		}
	}
	podAffinity(spec, "sharding.configsvrReplSet.affinity", psmdbLabels(name, "cfg", "cfg"))
	podAffinity(spec, "sharding.mongos.affinity", psmdbLabels(name, "", "mongos"))
}

func pgFields(*oecorev1.Instance) []string {
	return []string{
		"users[0].name", "users[0].secretName", "users[1]", "backups.pgbackrest.image",
		"image", "postgresVersion", "instances[0].name", "instances[0].replicas",
		"instances[0].resources.limits", "instances[0].resources.requests",
		"instances[0].dataVolumeClaimSpec.resources.requests.storage", "instances[0].dataVolumeClaimSpec.storageClassName",
		"instances[0].affinity", "patroni.dynamicConfiguration.postgresql.parameters",
		"proxy.pgBouncer.replicas", "proxy.pgBouncer.image",
		"proxy.pgBouncer.resources.limits", "proxy.pgBouncer.resources.requests",
		"proxy.pgBouncer.expose.type", "proxy.pgBouncer.expose.annotations",
		"proxy.pgBouncer.expose.loadBalancerSourceRanges", "proxy.pgBouncer.affinity", "proxy.pgBouncer.config.global",
		"secrets.customTLSSecret.name", "secrets.customReplicationTLSSecret.name", "secrets.customRootCATLSSecret.name",
		"tlsOnly", "tls.issuerConf", "expose.type", "expose.annotations", "expose.loadBalancerSourceRanges",
	}
}

// renderPG renders what provider-percona-postgresql's Sync (provider.go,
// engine_config.go, gis.go, proxy_config.go, scheduling.go, tls.go) renders
// of the fields pgFields lists, for the cluster whose spec is live. It leaves
// out the databases of the postgres user, which v1 doesn't set: they only
// grant it the postgres database, which it owns already.
func renderPG(t *testing.T, in *oecorev1.Instance, p *oecorev1.Provider, live map[string]any) map[string]any {
	t.Helper()
	engine, proxy := in.Spec.Components[componentEngine], in.Spec.Components[componentProxy]
	bundle := versionBundle(t, in, p)
	tls := tlsOf(t, in)
	require.NotNil(t, engine.Replicas, "the provider requires components[engine].replicas")
	require.NotNil(t, proxy.Replicas, "the provider requires components[proxy].replicas")

	claim := map[string]any{"resources": map[string]any{"requests": map[string]any{"storage": "1Gi"}}}
	if s := engine.Storage; s != nil {
		if !s.Size.IsZero() {
			claim["resources"] = map[string]any{"requests": map[string]any{"storage": s.Size.String()}}
		}
		if s.StorageClass != nil && *s.StorageClass != "" {
			claim["storageClassName"] = *s.StorageClass
		}
	}
	set := map[string]any{
		"name":                pgInstanceSet,
		"replicas":            *engine.Replicas,
		"resources":           requestsFromLimits(engine.Resources),
		"dataVolumeClaimSpec": claim,
	}
	if sp := engine.SchedulingPolicy; sp != nil && sp.Affinity != nil {
		set["affinity"] = sp.Affinity
	}
	bouncer := map[string]any{
		"replicas":  *proxy.Replicas,
		"resources": requestsFromLimits(proxy.Resources),
		"image": cmp.Or(proxy.Image, controller.GetImageForVersion(&p.Spec, componentProxy, bundle[componentProxy]),
			controller.GetDefaultImage(&p.Spec, "pgbouncer"),
		),
		"expose": exposeOf(proxy.Service),
	}
	if sp := proxy.SchedulingPolicy; sp != nil {
		bouncer["affinity"] = sp.Affinity
	}
	if global := parsedYAML(t, configurationOf(t, proxy)); global != nil {
		values := make(map[string]any)
		for key, value := range global {
			if s, ok := value.(string); ok {
				values[key] = s
				continue
			}
			b, err := json.Marshal(value)
			require.NoError(t, err)
			values[key] = string(b)
		}
		bouncer["config"] = map[string]any{"global": values}
	}

	engineVersion := bundle[componentEngine]
	major, err := strconv.Atoi(regexp.MustCompile(`^\d+`).FindString(engineVersion))
	require.NoError(t, err)
	spec := map[string]any{
		"image": cmp.Or(engine.Image, controller.GetImageForVersion(&p.Spec, componentEngine, engineVersion),
			controller.GetDefaultImage(&p.Spec, "postgresql"),
		),
		"postgresVersion": major,
		"instances":       []any{set},
		"proxy":           map[string]any{"pgBouncer": bouncer},
		"tlsOnly":         tls.Mode == tlsModeRequire,
		"expose":          exposeOf(engine.Service),
		"exposeReplicas":  exposeOf(engine.Service),
		"backups":         map[string]any{"pgbackrest": map[string]any{"image": controller.GetDefaultImage(&p.Spec, pgBackRestType)}},
		"users":           []any{map[string]any{"name": pgUser, "secretName": postgresSecretName(live)}},
	}
	if parameters := parsedYAML(t, configurationOf(t, engine)); parameters != nil {
		spec["patroni"] = map[string]any{"dynamicConfiguration": map[string]any{"postgresql": map[string]any{"parameters": parameters}}}
	}
	switch {
	case tls.CertificateSecretName != "":
		spec["secrets"] = map[string]any{
			"customTLSSecret":            map[string]any{"name": tls.CertificateSecretName},
			"customReplicationTLSSecret": map[string]any{"name": tls.InternalCertificateSecretName},
		}
	case tls.Issuer != nil:
		spec["tls"] = map[string]any{"issuerConf": map[string]any{"name": tls.Issuer.Name, "kind": tls.Issuer.Kind, "group": tls.Issuer.Group}}
	case tls.RootCASecretName != "":
		spec["secrets"] = map[string]any{"customRootCATLSSecret": map[string]any{"name": tls.RootCASecretName}}
	}
	return spec
}

// requestsFromLimits sets the requests resources leaves unset to the limits,
// as the PostgreSQL provider's defaultRequestsToLimits does.
func requestsFromLimits(resources *corev1.ResourceRequirements) *corev1.ResourceRequirements {
	if resources == nil {
		return nil
	}
	out := resources.DeepCopy()
	for name, limit := range out.Limits {
		if _, ok := out.Requests[name]; !ok {
			if out.Requests == nil {
				out.Requests = corev1.ResourceList{}
			}
			out.Requests[name] = limit
		}
	}
	return out
}

// postgresSecretName returns the Secret the cluster names for the postgres
// user, which the PostgreSQL provider keeps.
func postgresSecretName(live map[string]any) string {
	for _, item := range list(live, "users") {
		if user, _ := item.(map[string]any); str(user, "name") == pgUser {
			return str(user, "secretName")
		}
	}
	return ""
}

// effectivePG applies the defaults the Percona Operator for PostgreSQL
// applies to the fields pgFields lists.
func effectivePG(spec map[string]any, _ string) {
	defaults(spec, map[string]any{"tlsOnly": false})
}

// tlsParameters is the TLS parameters of the three providers.
type tlsParameters struct {
	Mode                          string   `json:"mode"`
	CertificateSecretName         string   `json:"certificateSecretName"`
	InternalCertificateSecretName string   `json:"internalCertificateSecretName"`
	RootCASecretName              string   `json:"rootCASecretName"` //nolint:tagliatelle // the providers' name
	AdditionalNames               []string `json:"additionalNames"`
	Issuer                        *struct {
		Name  string `json:"name"`
		Kind  string `json:"kind"`
		Group string `json:"group"`
	} `json:"issuer"`
}

func tlsOf(t *testing.T, in *oecorev1.Instance) tlsParameters {
	t.Helper()
	var params struct {
		TLS tlsParameters `json:"tls"`
	}
	if in.Spec.Parameters != nil {
		require.NoError(t, json.Unmarshal(in.Spec.Parameters.Raw, &params))
	}
	return params.TLS
}

// configurationOf returns the configuration parameter of a component.
func configurationOf(t *testing.T, component oecorev1.ComponentSpec) string {
	t.Helper()
	if component.Parameters == nil {
		return ""
	}
	params := make(map[string]any)
	require.NoError(t, json.Unmarshal(component.Parameters.Raw, &params))
	s, _ := params[parameterConfiguration].(string)
	return s
}

// parsedYAML parses a configuration as the PostgreSQL provider does.
func parsedYAML(t *testing.T, text string) map[string]any {
	t.Helper()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(text), &out))
	return out
}

// versionBundle returns the component versions of the Instance's bundle,
// which the runtime resolves into the components before Sync.
func versionBundle(t *testing.T, in *oecorev1.Instance, p *oecorev1.Provider) map[string]string {
	t.Helper()
	bundle, err := controller.ResolveVersionBundle(&p.Spec, controller.EffectiveVersionBundleName(&p.Spec, in))
	require.NoError(t, err)
	return bundle.Components
}

// imageOfType returns the image of a version of a component type.
func imageOfType(p *oecorev1.Provider, componentType, version string) string {
	for _, v := range p.Spec.ComponentTypes[componentType].Versions {
		if v.Version == version {
			return v.Image
		}
	}
	return ""
}

func numShardsOf(in *oecorev1.Instance) int32 {
	var params struct {
		NumShards int32 `json:"numShards"`
	}
	if raw := in.GetTopologyParameters(); raw != nil {
		_ = json.Unmarshal(raw.Raw, &params)
	}
	return cmp.Or(params.NumShards, 2)
}

func replicasOr(replicas *int32, def int32) int32 {
	if replicas == nil {
		return def
	}
	return *replicas
}

// exposeOf renders a Service as the PXC and PostgreSQL providers do.
func exposeOf(svc *oecorev1.Service) map[string]any {
	if svc == nil {
		return nil
	}
	expose := map[string]any{"type": string(svc.Type), "annotations": svc.Annotations}
	if len(svc.LoadBalancerSourceRanges) > 0 {
		expose["loadBalancerSourceRanges"] = []string(svc.LoadBalancerSourceRanges.NormalizedSourceRanges())
	}
	return expose
}

// mongoExpose renders a Service as the MongoDB provider's configureExpose
// does.
func mongoExpose(svc *oecorev1.Service) map[string]any {
	expose := map[string]any{"type": string(corev1.ServiceTypeClusterIP)}
	if svc == nil {
		return expose
	}
	expose["type"] = string(svc.Type)
	expose["annotations"] = svc.Annotations
	if svc.Type == corev1.ServiceTypeLoadBalancer && len(svc.LoadBalancerSourceRanges) > 0 {
		expose["loadBalancerSourceRanges"] = []string(svc.LoadBalancerSourceRanges.NormalizedSourceRanges())
	}
	return expose
}

func withEnabled(expose map[string]any, enabled bool) map[string]any {
	expose["enabled"] = enabled
	return expose
}

// mongodVolume renders the MongoDB provider's data volume claim.
func mongodVolume(storage *oecorev1.Storage) map[string]any {
	claim := map[string]any{"resources": map[string]any{"requests": map[string]any{"storage": "10Gi"}}}
	if storage == nil {
		return claim
	}
	if !storage.Size.IsZero() {
		claim["resources"] = map[string]any{"requests": map[string]any{"storage": storage.Size.String()}}
	}
	if storage.StorageClass != nil {
		claim["storageClassName"] = *storage.StorageClass
	}
	return claim
}

// onlyCPUAndMemory keeps the CPU and memory of resources, as the MongoDB
// provider does.
func onlyCPUAndMemory(resources *corev1.ResourceRequirements) *corev1.ResourceRequirements {
	if resources == nil {
		return nil
	}
	keep := func(in corev1.ResourceList) corev1.ResourceList {
		out := corev1.ResourceList{}
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
			if q, ok := in[name]; ok && !q.IsZero() {
				out[name] = q
			}
		}
		return out
	}
	return &corev1.ResourceRequirements{Limits: keep(resources.Limits), Requests: keep(resources.Requests)}
}

// perconaAffinityOf renders a scheduling policy's affinity as the PXC and
// MongoDB providers do before their GA releases: the advanced affinity, else
// the anti-affinity topology key def.
func perconaAffinityOf(policy *commonv1.SchedulingPolicy, def string) map[string]any {
	if policy != nil && policy.Affinity != nil {
		return map[string]any{"advanced": policy.Affinity}
	}
	return map[string]any{"antiAffinityTopologyKey": def}
}

// pxcAffinityOf renders a scheduling policy's affinity as the PXC provider's
// applyScheduling (scheduling.go) does. From 0.7.0
// (provider-percona-xtradb-cluster#114): unset, a preferred anti-affinity
// among the component's pods, podLabels; set, its affinity as it is, or none.
func pxcAffinityOf(t *testing.T, p *oecorev1.Provider, policy *commonv1.SchedulingPolicy, def string, podLabels map[string]string) map[string]any {
	t.Helper()
	if !releasedFrom(t, p, "0.7.0") {
		return perconaAffinityOf(policy, def)
	}
	switch {
	case policy == nil:
		return map[string]any{"advanced": preferredAntiAffinity(podLabels)}
	case policy.Affinity != nil:
		return map[string]any{"advanced": policy.Affinity}
	default:
		return map[string]any{"antiAffinityTopologyKey": affinityOff}
	}
}

// psmdbAffinityOf renders a scheduling policy's affinity as the MongoDB
// provider's scheduleMultiAZ (scheduling.go) does. From 0.8.0
// (provider-percona-server-mongodb#222): unset is a preferred anti-affinity,
// a policy without an affinity is none, and every term without a label
// selector selects the component's pods, podLabels.
func psmdbAffinityOf(t *testing.T, p *oecorev1.Provider, policy *commonv1.SchedulingPolicy, def string, podLabels map[string]string) map[string]any {
	t.Helper()
	if !releasedFrom(t, p, "0.8.0") {
		return perconaAffinityOf(policy, def)
	}
	if policy == nil {
		policy = &commonv1.SchedulingPolicy{Affinity: preferredAntiAffinity(nil)}
	}
	if policy.Affinity == nil {
		return map[string]any{"antiAffinityTopologyKey": affinityOff}
	}
	out := policy.Affinity.DeepCopy()
	fill := func(term *corev1.PodAffinityTerm) {
		if term.LabelSelector == nil {
			term.LabelSelector = &metav1.LabelSelector{MatchLabels: podLabels}
		}
	}
	for _, a := range []*corev1.PodAntiAffinity{out.PodAntiAffinity} {
		if a == nil {
			continue
		}
		for i := range a.RequiredDuringSchedulingIgnoredDuringExecution {
			fill(&a.RequiredDuringSchedulingIgnoredDuringExecution[i])
		}
		for i := range a.PreferredDuringSchedulingIgnoredDuringExecution {
			fill(&a.PreferredDuringSchedulingIgnoredDuringExecution[i].PodAffinityTerm)
		}
	}
	if a := out.PodAffinity; a != nil {
		for i := range a.RequiredDuringSchedulingIgnoredDuringExecution {
			fill(&a.RequiredDuringSchedulingIgnoredDuringExecution[i])
		}
		for i := range a.PreferredDuringSchedulingIgnoredDuringExecution {
			fill(&a.PreferredDuringSchedulingIgnoredDuringExecution[i].PodAffinityTerm)
		}
	}
	return map[string]any{"advanced": out}
}

// preferredAntiAffinity is the GA providers' default affinity: v1's default
// PodSchedulingPolicy, preferring one pod of the component per node.
func preferredAntiAffinity(podLabels map[string]string) *corev1.Affinity {
	term := corev1.PodAffinityTerm{TopologyKey: corev1.LabelHostname}
	if podLabels != nil {
		term.LabelSelector = &metav1.LabelSelector{MatchLabels: podLabels}
	}
	return &corev1.Affinity{PodAntiAffinity: &corev1.PodAntiAffinity{
		PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{Weight: 1, PodAffinityTerm: term}},
	}}
}

// releasedFrom reports whether the Provider is of release since or later.
func releasedFrom(t *testing.T, p *oecorev1.Provider, since string) bool {
	t.Helper()
	require.NotNil(t, p.Spec.Release, "the Provider fixture names its release")
	v, err := semver.ParseTolerant(p.Spec.Release.Version)
	require.NoError(t, err)
	return v.GTE(semver.MustParse(since))
}

// pxcLabels are the labels the Percona Operator for MySQL gives the pods of
// a component of cluster name (naming.LabelsPXC and the like).
func pxcLabels(name, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "percona-xtradb-cluster",
		"app.kubernetes.io/part-of":    "percona-xtradb-cluster",
		"app.kubernetes.io/instance":   name,
		"app.kubernetes.io/managed-by": "percona-xtradb-cluster-operator",
		"app.kubernetes.io/component":  component,
	}
}

// psmdbLabels are the labels the Percona Operator for MongoDB gives the pods
// of a component of cluster name, in replica set replset unless it is empty
// (naming.MongodLabels, MongosLabels).
func psmdbLabels(name, replset, component string) map[string]string {
	out := map[string]string{
		"app.kubernetes.io/name":       "percona-server-mongodb",
		"app.kubernetes.io/part-of":    "percona-server-mongodb",
		"app.kubernetes.io/instance":   name,
		"app.kubernetes.io/managed-by": "percona-server-mongodb-operator",
		"app.kubernetes.io/component":  component,
	}
	if replset != "" {
		out["app.kubernetes.io/replset"] = replset
	}
	return out
}

// podAffinity replaces the affinity at path with the one the PXC and MongoDB
// operators give the pods (PodAffinity), labelled podLabels: the advanced
// affinity; else for the anti-affinity topology key, kubernetes.io/hostname
// unless set to one they take, a required anti-affinity among the pods, or
// none for "none".
func podAffinity(spec map[string]any, path string, podLabels map[string]string) {
	if lookup(spec, path[:strings.LastIndex(path, ".")]) == nil {
		return
	}
	affinity, _ := lookup(spec, path).(map[string]any)
	if advanced := affinity["advanced"]; advanced != nil {
		set(spec, path, advanced)
		return
	}
	key, _ := affinity["antiAffinityTopologyKey"].(string)
	switch key {
	case affinityOff:
		set(spec, path, nil)
		return
	case corev1.LabelHostname, corev1.LabelTopologyZone, corev1.LabelTopologyRegion:
	default:
		key = corev1.LabelHostname
	}
	// As normalized decodes a corev1.Affinity.
	labels := make(map[string]any, len(podLabels))
	for k, v := range podLabels {
		labels[k] = v
	}
	set(spec, path, map[string]any{"podAntiAffinity": map[string]any{
		"requiredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{
			"labelSelector": map[string]any{"matchLabels": labels},
			"topologyKey":   key,
		}},
	}})
}

func defaultIssuerGroup(spec map[string]any, path string) {
	if issuer, ok := lookup(spec, path).(map[string]any); ok && issuer["group"] == nil {
		issuer["group"] = "cert-manager.io"
	}
}

// defaults sets each path that is unset.
func defaults(spec map[string]any, values map[string]any) {
	for path, value := range values {
		if v := lookup(spec, path); v == nil || v == "" {
			set(spec, path, value)
		}
	}
}

// normalized returns v as JSON decodes it, with the resources and storage
// sizes in canonical form and empty values left out. The resources are
// compared as they are, not as a pod defaults them: a pod template whose
// requests change restarts the pods.
func normalized(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(b, &out))
	canonicalized, ok := canonical(t, "", out).(map[string]any)
	require.True(t, ok)
	return canonicalized
}

func canonical(t *testing.T, key string, v any) any {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		if key == "resources" && (x["limits"] != nil || x["requests"] != nil || len(x) == 0) {
			return canonicalResources(t, x)
		}
		out := make(map[string]any)
		for k, child := range x {
			if c := canonical(t, k, child); c != nil {
				out[k] = c
			}
		}
		if len(out) == 0 && key != "" {
			return nil
		}
		return out
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, 0, len(x))
		for _, child := range x {
			out = append(out, canonical(t, "", child))
		}
		return out
	case string:
		if x == "" {
			return nil
		}
		if q, err := resource.ParseQuantity(x); err == nil && key == "storage" {
			return q.String()
		}
		return x
	default:
		return v
	}
}

func canonicalResources(t *testing.T, raw map[string]any) any {
	t.Helper()
	rr := &corev1.ResourceRequirements{}
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(raw, rr))
	out := make(map[string]any)
	for kind, list := range map[string]corev1.ResourceList{"limits": rr.Limits, "requests": rr.Requests} {
		values := make(map[string]any)
		for name, q := range list {
			values[string(name)] = q.String()
		}
		if len(values) > 0 {
			out[kind] = values
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// pathSegment matches one segment of a path such as replsets[1].size.
var pathSegment = regexp.MustCompile(`^([^\[]+)(?:\[(\d+)\])?$`)

// lookup returns the value at a dotted path, nil when it is unset.
func lookup(v any, path string) any {
	for segment := range strings.SplitSeq(path, ".") {
		m := pathSegment.FindStringSubmatch(segment)
		obj, ok := v.(map[string]any)
		if m == nil || !ok {
			return nil
		}
		v = obj[m[1]]
		if m[2] != "" {
			items, _ := v.([]any)
			i, _ := strconv.Atoi(m[2])
			if i >= len(items) {
				return nil
			}
			v = items[i]
		}
	}
	return v
}

// set sets the value at a dotted path without indexes, creating the maps on
// the way.
func set(spec map[string]any, path string, value any) {
	segments := strings.Split(path, ".")
	m := spec
	for _, segment := range segments[:len(segments)-1] {
		if pm := pathSegment.FindStringSubmatch(segment); pm != nil && pm[2] != "" {
			items, _ := m[pm[1]].([]any)
			i, _ := strconv.Atoi(pm[2])
			if i >= len(items) {
				return
			}
			next, _ := items[i].(map[string]any)
			if next == nil {
				return
			}
			m = next
			continue
		}
		next, _ := m[segment].(map[string]any)
		if next == nil {
			next = make(map[string]any)
			m[segment] = next
		}
		m = next
	}
	m[segments[len(segments)-1]] = value
}
