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
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// pgInstanceSet is the one instance set the provider renders.
	pgInstanceSet = "instance1"
	// pgUser is the one user the provider renders.
	pgUser = "postgres"
	// pgBackRestType is the component type of pgBackRest's image.
	pgBackRestType = "pgbackrest"
)

// convertPostgreSQL reads a PerconaPGCluster the way
// provider-percona-postgresql's Sync renders one.
func (c *converter) convertPostgreSQL() error {
	sets := list(c.cr, "spec", "instances")
	if len(sets) != 1 {
		return fmt.Errorf("spec.instances has %d instance sets, and provider %s renders one, %s",
			len(sets), c.provider.Name, pgInstanceSet,
		)
	}
	set, _ := sets[0].(map[string]any)
	if name := str(set, "name"); name != pgInstanceSet {
		return fmt.Errorf("spec.instances[0] is named %q, and provider %s names it %s", name, c.provider.Name, pgInstanceSet)
	}
	if err := c.checkPostgresVersion(); err != nil {
		return err
	}

	const path = "spec.instances[0]"
	affinity, err := decodeAffinity(object(set, "affinity"))
	if err != nil {
		return fmt.Errorf("%s.affinity: %w", path, err)
	}
	configuration, err := c.patroniParameters()
	if err != nil {
		return err
	}
	err = c.component(componentEngine).
		replicas(set, path, "replicas", 1).
		resources(set, path).
		storage(object(set, "dataVolumeClaimSpec"), path+".dataVolumeClaimSpec").
		configuration(configuration).
		service(object(c.cr, "spec", "expose"), "spec.expose").
		affinity(affinity, path+".affinity").
		image(str(c.cr, "spec", "image"), "spec.image").
		done()
	if err != nil {
		return err
	}
	c.pgReplicasService()
	c.pgRequestsFromLimits(componentEngine, path, "every PostgreSQL pod")
	c.pgDropRequestsEqualToLimits(componentEngine)

	if err := c.pgBouncer(); err != nil {
		return err
	}
	c.pgRequestsFromLimits(componentProxy, "spec.proxy.pgBouncer", "the PgBouncer pods")
	c.pgDropRequestsEqualToLimits(componentProxy)
	if err := c.pgTLS(); err != nil {
		return err
	}
	c.pgUsers()

	if live, want := str(c.cr, "spec", "backups", "pgbackrest", "image"), c.defaultImage(pgBackRestType); live != "" && want != "" && live != want {
		c.changedf(c.crRef, "spec.backups.pgbackrest.image",
			"provider %s runs pgBackRest from %s, its catalog's default, instead of %s, and the Instance can't keep it: pgBackRest runs in every PostgreSQL pod, so adopting restarts them all, one at a time",
			c.provider.Name, want, live,
		)
	}
	return nil
}

// pgRequestsFromLimits reports the requests the provider sets from the
// limits, where the cluster leaves them unset: the pod template changes, so
// the operator restarts the pods.
func (c *converter) pgRequestsFromLimits(component, path, pods string) {
	rr := c.spec.Components[component].Resources
	if rr == nil {
		return
	}
	var defaulted []string
	for _, name := range slices.Sorted(maps.Keys(rr.Limits)) {
		if _, ok := rr.Requests[name]; !ok {
			limit := rr.Limits[name]
			defaulted = append(defaulted, fmt.Sprintf("%s to %s", name, limit.String()))
		}
	}
	if len(defaulted) == 0 {
		return
	}
	c.changedf(c.crRef, path+".resources.requests",
		"provider %s sets the requests the cluster leaves unset to the limits (%s), which changes the pod template: adopting restarts %s, one at a time",
		c.provider.Name, strings.Join(defaulted, ", "), pods,
	)
}

// pgDropRequestsEqualToLimits leaves out the requests equal to their limits,
// so the Instance sets limits only, as the providers' defaults do. The
// provider sets a request the Instance leaves unset to its limit, so the
// cluster runs as it did. The other providers render a request the Instance
// leaves unset as none, which changes the pod template, so their requests
// are kept as the cluster runs them.
func (c *converter) pgDropRequestsEqualToLimits(name string) {
	component := c.spec.Components[name]
	rr := component.Resources
	if rr == nil || len(rr.Requests) == 0 {
		return
	}
	requests := rr.Requests.DeepCopy()
	for resourceName, request := range requests {
		if limit, ok := rr.Limits[resourceName]; ok && limit.Cmp(request) == 0 {
			delete(requests, resourceName)
		}
	}
	if len(requests) == 0 {
		requests = nil
	}
	rr = rr.DeepCopy()
	rr.Requests = requests
	component.Resources = rr
	c.spec.Components[name] = component
}

// pgReplicasService reports where the Service of the replicas differs from
// the primary's: the provider renders both from components[engine].service.
func (c *converter) pgReplicasService() {
	expose, replicas := object(c.cr, "spec", "expose"), object(c.cr, "spec", "exposeReplicas")
	switch {
	case replicas != nil && !reflect.DeepEqual(replicas, expose):
		c.droppedf(c.crRef, "spec.exposeReplicas",
			"provider %s exposes the replicas as it exposes the primary, so the Instance can't carry another Service for them", c.provider.Name,
		)
	case replicas == nil && str(expose, "type") != "":
		c.changedf(c.crRef, "spec.expose",
			"provider %s exposes the replicas as it exposes the primary, with a Service the cluster doesn't have yet", c.provider.Name,
		)
	}
}

// checkPostgresVersion checks that the bundle's engine has the major version
// the cluster runs: the provider derives spec.postgresVersion from it.
func (c *converter) checkPostgresVersion() error {
	live, ok, err := int32At(object(c.cr, "spec"), "postgresVersion")
	if err != nil {
		return fmt.Errorf("spec.postgresVersion: %w", err)
	}
	engine := c.bundle.Components[componentEngine]
	major, convErr := strconv.ParseInt(strings.SplitN(engine, ".", 2)[0], 10, 32)
	if !ok || convErr != nil || major != int64(live) {
		return fmt.Errorf("spec.postgresVersion is %d, and provider %s derives %q from engine %s of version bundle %s",
			live, c.provider.Name, strings.SplitN(engine, ".", 2)[0], engine, c.bundle.Name,
		)
	}
	return nil
}

// patroniParameters renders the PostgreSQL parameters of Patroni's dynamic
// configuration as the YAML the provider parses back into them. Strings YAML
// would read as another type, such as on, stay quoted: Patroni would
// otherwise see a changed parameter.
func (c *converter) patroniParameters() (string, error) {
	const path = "spec.patroni.dynamicConfiguration"
	dynamic := object(c.cr, "spec", "patroni", "dynamicConfiguration")
	for _, key := range slices.Sorted(maps.Keys(dynamic)) {
		if key != "postgresql" {
			c.droppedf(c.crRef, path+"."+key,
				"provider %s renders only postgresql.parameters of Patroni's dynamic configuration", c.provider.Name,
			)
		}
	}
	postgresql := object(dynamic, "postgresql")
	for _, key := range slices.Sorted(maps.Keys(postgresql)) {
		if key != "parameters" {
			c.droppedf(c.crRef, path+".postgresql."+key,
				"provider %s renders only postgresql.parameters of Patroni's dynamic configuration", c.provider.Name,
			)
		}
	}
	parameters := object(postgresql, "parameters")
	if len(parameters) == 0 {
		return "", nil
	}
	out, err := yaml.Marshal(parameters)
	if err != nil {
		return "", fmt.Errorf("%s.postgresql.parameters: %w", path, err)
	}
	return string(out), nil
}

// pgBouncer reads the cluster's PgBouncer.
func (c *converter) pgBouncer() error {
	const path = "spec.proxy.pgBouncer"
	bouncer := object(c.cr, "spec", "proxy", "pgBouncer")
	if bouncer == nil {
		return errors.New(path + " is not set: the provider always runs PgBouncer")
	}
	affinity, err := decodeAffinity(object(bouncer, "affinity"))
	if err != nil {
		return fmt.Errorf("%s.affinity: %w", path, err)
	}
	config := object(bouncer, "config")
	for _, key := range slices.Sorted(maps.Keys(config)) {
		if key != "global" {
			c.droppedf(c.crRef, path+".config."+key, "provider %s renders only PgBouncer's global settings", c.provider.Name)
		}
	}
	var configuration string
	if global := object(config, "global"); len(global) > 0 {
		out, err := yaml.Marshal(global)
		if err != nil {
			return fmt.Errorf("%s.config.global: %w", path, err)
		}
		configuration = string(out)
	}
	return c.component(componentProxy).
		replicas(bouncer, path, "replicas", 1).
		resources(bouncer, path).
		configuration(configuration).
		service(object(bouncer, "expose"), path+".expose").
		affinity(affinity, path+".affinity").
		image(str(bouncer, "image"), path+".image").
		done()
}

// pgTLS reads the cluster's TLS settings into the TLS parameters of the
// provider, which compares the certificate source with the cluster's.
func (c *converter) pgTLS() error {
	spec := object(c.cr, "spec")
	tls := make(map[string]any)
	for key, secret := range map[string]string{
		tlsCertificate:         "customTLSSecret",
		tlsInternalCertificate: "customReplicationTLSSecret",
		tlsRootCA:              "customRootCATLSSecret",
	} {
		if name := str(spec, "secrets", secret, "name"); name != "" {
			tls[key] = name
		}
	}
	if issuer := issuerOf(object(spec, "tls", "issuerConf")); issuer != nil {
		tls[tlsIssuer] = issuer
	}
	if boolean(spec, "tlsOnly") {
		tls[tlsMode] = tlsModeRequire
	}
	switch {
	case tls[tlsCertificate] != nil && tls[tlsInternalCertificate] == nil:
		return errors.New("spec.secrets.customTLSSecret is set without spec.secrets.customReplicationTLSSecret, which the provider requires with it")
	case tls[tlsRootCA] != nil && (tls[tlsCertificate] != nil || tls[tlsIssuer] != nil):
		return errors.New("spec.secrets.customRootCATLSSecret is set along with a certificate or an issuer, which the provider refuses together")
	}
	return c.setTLS(tls)
}

// pgUsers reports the users the provider doesn't render. It renders the
// list whole, with only the postgres user, under the Secret name of v2
// (names.CredentialsSecret), to which the operator carries the user's
// password over.
func (c *converter) pgUsers() {
	for i, item := range list(c.cr, "spec", "users") {
		user, _ := item.(map[string]any)
		if name := str(user, "name"); name != pgUser {
			c.droppedf(c.crRef, fmt.Sprintf("spec.users[%d]", i),
				"provider %s renders only the %s user, so the operator deletes the Secret of %s, %s, on adoption; the role stays in PostgreSQL. Copy the Secret first if anything reads it",
				c.provider.Name, pgUser, name, cmp.Or(str(user, "secretName"), c.db.Name+"-pguser-"+name),
			)
		}
	}
}
