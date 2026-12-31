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
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// psmdbDefaultUsersSecret is the users Secret of the Percona Operator for
// MongoDB when the custom resource names none.
const psmdbDefaultUsersSecret = "percona-server-mongodb-users" //nolint:gosec // a Secret's name

// convertPSMDB reads a PerconaServerMongoDB the way
// provider-percona-server-mongodb's SyncPSMDB renders one.
func (c *converter) convertPSMDB() error {
	sharded := c.topology == topologySharded
	rs0, err := c.psmdbReplsets(sharded)
	if err != nil {
		return err
	}

	const path = "spec.replsets[0]"
	engine := c.component(componentEngine).
		replicas(rs0, path, "size", 0).
		resources(rs0, path).
		onlyCPUAndMemory().
		storage(object(rs0, "volumeSpec", "persistentVolumeClaim"), path+".volumeSpec.persistentVolumeClaim").
		configuration(str(rs0, "configuration")).
		perconaAffinity(rs0, path, corev1.LabelHostname, nil).
		image(str(c.cr, "spec", "image"), "spec.image")
	if !sharded {
		engine.service(object(rs0, "expose"), path+".expose")
	} else if boolean(rs0, "expose", "enabled") {
		c.droppedf(c.crRef, "spec.replsets[*].expose",
			"provider %s doesn't expose the shards of a sharded cluster: clients reach them through mongos", c.provider.Name,
		)
	}
	if err := engine.done(); err != nil {
		return err
	}

	if sharded {
		if err := c.psmdbSharding(); err != nil {
			return err
		}
	}

	backup := object(c.cr, "spec", "backup")
	agent := c.component(componentBackupAgent).
		resources(backup, "spec.backup").
		onlyCPUAndMemory().
		image(str(backup, "image"), "spec.backup.image")
	c.psmdbBackupAgentResources(agent, backup)
	if err := agent.done(); err != nil {
		return err
	}

	if err := c.psmdbTLS(); err != nil {
		return err
	}
	c.psmdbSecrets()
	return c.checkPSMDBAdmission()
}

// psmdbBackupAgentResources gives a backup agent without CPU or memory
// limits the ones v1 renders for it. v1 always renders them for an agent
// that runs, so one without them has backups disabled, and runs no agent,
// or was edited by hand.
func (c *converter) psmdbBackupAgentResources(agent *component, backup map[string]any) {
	if rr := agent.spec.Resources; agent.err != nil || (rr != nil && (len(rr.Limits) > 0 || len(rr.Requests) > 0)) {
		return
	}
	agent.spec.Resources = v1BackupAgentResources()
	if boolean(backup, "enabled") {
		c.changedf(c.crRef, "spec.backup.resources",
			"the backup agent runs without CPU or memory limits, and the Instance gives it the %s of CPU and %s of memory v1 renders for it: adopting changes them%s. "+
				"An agent that needs more memory, for a large backup, is then killed: raise components[backupAgent].resources.limits.memory if it does",
			agent.spec.Resources.Limits.Cpu(), agent.spec.Resources.Limits.Memory(), restartedBy(componentBackupAgent),
		)
	}
}

// v1BackupAgentResources are the resources v1 gives the backup agent
// (everest-operator providers/psmdb/applier.go), limits only, which are also
// the constant the provider documents for an agent the Instance sets none
// for.
func v1BackupAgentResources() *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{Limits: corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("300m"),
		corev1.ResourceMemory: resource.MustParse("1G"),
	}}
}

// psmdbReplsets checks that the provider renders the cluster's replica sets
// as they are, and returns the first.
func (c *converter) psmdbReplsets(sharded bool) (map[string]any, error) {
	replsets := list(c.cr, "spec", "replsets")
	if len(replsets) == 0 || (!sharded && len(replsets) != 1) {
		return nil, fmt.Errorf("spec.replsets has %d replica sets, and provider %s renders one, rs0, unless the cluster is sharded",
			len(replsets), c.provider.Name,
		)
	}
	var rs0 map[string]any
	for i, item := range replsets {
		path := fmt.Sprintf("spec.replsets[%d]", i)
		rs, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s is not an object", path)
		}
		if name, want := str(rs, "name"), fmt.Sprintf("rs%d", i); name != want {
			return nil, fmt.Errorf("%s is named %q, and provider %s names it %s", path, name, c.provider.Name, want)
		}
		for _, member := range []string{"arbiter", "nonvoting", "hidden"} {
			if boolean(rs, member, "enabled") {
				return nil, fmt.Errorf("%s.%s is enabled, which v1 doesn't set and the conversion doesn't carry: adopting would remove those members",
					path, member,
				)
			}
		}
		if i == 0 {
			rs0 = rs
			continue
		}
		// The provider renders these the same for every shard.
		for _, field := range []string{"size", "resources", "volumeSpec", "configuration", "affinity"} {
			if !reflect.DeepEqual(rs[field], rs0[field]) {
				return nil, fmt.Errorf("%s.%s differs from spec.replsets[0].%s, and provider %s renders every shard the same",
					path, field, field, c.provider.Name,
				)
			}
		}
	}
	return rs0, nil
}

// psmdbSharding reads the config server replica set and mongos of a sharded
// cluster.
func (c *converter) psmdbSharding() error {
	c.topologyParams["numShards"] = len(list(c.cr, "spec", "replsets"))

	const cfgPath = "spec.sharding.configsvrReplSet"
	cfg := object(c.cr, "spec", "sharding", "configsvrReplSet")
	if cfg == nil {
		return errors.New(cfgPath + " is not set")
	}
	err := c.component(componentConfigServer).
		replicas(cfg, cfgPath, "size", 0).
		resources(cfg, cfgPath).
		onlyCPUAndMemory().
		storage(object(cfg, "volumeSpec", "persistentVolumeClaim"), cfgPath+".volumeSpec.persistentVolumeClaim").
		configuration(str(cfg, "configuration")).
		perconaAffinity(cfg, cfgPath, corev1.LabelHostname, nil).
		done()
	if err != nil {
		return err
	}
	if strings.TrimSpace(str(cfg, "configuration")) == "" {
		c.changedf(c.crRef, cfgPath+".configuration",
			"the config server has no mongod configuration of its own, and provider %s gives it the default one it gives every replica set",
			c.provider.Name,
		)
	}

	const mongosPath = "spec.sharding.mongos"
	mongos := object(c.cr, "spec", "sharding", "mongos")
	if mongos == nil {
		return errors.New(mongosPath + " is not set")
	}
	return c.component(componentProxy).
		replicas(mongos, mongosPath, "size", 0).
		resources(mongos, mongosPath).
		onlyCPUAndMemory().
		configuration(str(mongos, "configuration")).
		service(object(mongos, "expose"), mongosPath+".expose").
		perconaAffinity(mongos, mongosPath, affinityOff, nil).
		done()
}

// onlyCPUAndMemory drops the resources other than CPU and memory, which the
// MongoDB provider doesn't render.
func (b *component) onlyCPUAndMemory() *component {
	rr := b.spec.Resources
	if b.err != nil || rr == nil {
		return b
	}
	path := b.c.sources[b.name]["resources"]
	for _, list := range []struct {
		name   string
		values corev1.ResourceList
	}{{"limits", rr.Limits}, {"requests", rr.Requests}} {
		for _, name := range slices.Sorted(maps.Keys(list.values)) {
			if name == corev1.ResourceCPU || name == corev1.ResourceMemory {
				continue
			}
			delete(list.values, name)
			b.c.droppedf(b.c.crRef, path+"."+list.name+"."+string(name),
				"provider %s sets only the CPU and memory of the %s", b.c.provider.Name, b.name,
			)
		}
	}
	if len(rr.Limits) == 0 && len(rr.Requests) == 0 {
		b.unlimited()
	}
	return b
}

// psmdbTLS reads the cluster's TLS settings into the TLS parameters of the
// provider. It takes the certificate Secret as the cluster's own only when
// the operator leaves it alone; otherwise the operator manages the
// certificate under its default name.
func (c *converter) psmdbTLS() error {
	spec := object(c.cr, "spec")
	tls := make(map[string]any)
	switch mode := str(spec, "tls", "mode"); mode {
	case "", "preferTLS":
	case tlsModeRequire, tlsModeDisabled:
		tls[tlsMode] = mode
	case "allowTLS":
		c.changedf(c.crRef, "spec.tls.mode",
			"provider %s has no allowTLS mode: the members connect to each other with TLS (preferTLS), still accepting clients without it",
			c.provider.Name,
		)
	default:
		return fmt.Errorf("spec.tls.mode %q is not a mode provider %s knows", mode, c.provider.Name)
	}

	certificate := str(spec, "secrets", "ssl")
	switch {
	case str(spec, "tls", "certManagementPolicy") == "userProvidedOnly":
		if certificate != "" {
			tls[tlsCertificate] = certificate
		}
	case certificate != "" && certificate != c.db.Name+"-ssl":
		return fmt.Errorf("spec.secrets.ssl names %s while the operator manages the certificates, and provider %s would have the operator manage %s-ssl instead",
			certificate, c.provider.Name, c.db.Name,
		)
	}
	if name := str(spec, "secrets", "sslInternal"); name != "" && name != c.db.Name+"-ssl-internal" {
		tls[tlsInternalCertificate] = name
	}
	if issuer := issuerOf(object(spec, "tls", "issuerConf")); issuer != nil {
		tls[tlsIssuer] = issuer
	}
	return c.setTLS(tls)
}

// psmdbSecrets records the Secrets to copy to the names the provider gives
// them: the users' credentials, the encryption key the data is encrypted
// with, and the key file the members authenticate each other with.
func (c *converter) psmdbSecrets() {
	secrets := object(c.cr, "spec", "secrets")
	name := c.db.Name
	c.copyUsers(names.EnginePSMDB, cmp.Or(str(secrets, "users"), psmdbDefaultUsersSecret))
	if key := str(secrets, "encryptionKey"); key != "" {
		c.copySecret(key, name+"-mongodb-encryption-key", "the key the data is encrypted with")
	}
	if keyFile := str(secrets, "keyFile"); keyFile != "" {
		c.copySecret(keyFile, name+"-mongodb-keyfile", "the key file the members authenticate each other with")
	}
}
