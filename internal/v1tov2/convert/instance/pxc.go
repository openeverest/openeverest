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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/openeverest/openeverest/v2/internal/v1tov2/names"
)

// The proxies of a PXC cluster, as the custom resource and the provider name
// them.
const (
	pxcHAProxy  = "haproxy"
	pxcProxySQL = "proxysql"
)

// affinityOff is the anti-affinity topology key that turns the Percona
// operators' anti-affinity off.
const affinityOff = "none"

// convertPXC reads a PerconaXtraDBCluster the way provider-percona-xtradb-cluster's
// SyncPXC renders one.
func (c *converter) convertPXC() error {
	const path = "spec.pxc"
	pxc := object(c.cr, "spec", "pxc")
	if pxc == nil {
		return errors.New(path + " is not set")
	}
	err := c.component(componentEngine).
		replicas(pxc, path, "size", 0).
		resources(pxc, path).
		storage(object(pxc, "volumeSpec", "persistentVolumeClaim"), path+".volumeSpec.persistentVolumeClaim").
		configuration(str(pxc, "configuration")).
		service(object(pxc, "expose"), path+".expose").
		perconaAffinity(pxc, path, corev1.LabelHostname, c.pxcPodLabels("pxc")).
		image(str(pxc, "image"), path+".image").
		done()
	if err != nil {
		return err
	}
	if err := c.pxcProxy(); err != nil {
		return err
	}
	if err := c.pxcTLS(); err != nil {
		return err
	}

	users := cmp.Or(str(c.cr, "spec", "secretsName"), c.db.Name+"-secrets")
	c.copyUsers(names.EnginePXC, users)
	return nil
}

// pxcPodLabels are the labels the Percona Operator for MySQL selects the pods
// of a component, pxc, haproxy or proxysql, by in the anti-affinity it gives
// them for a topology key (naming.LabelsPXC, LabelsHAProxy, LabelsProxySQL).
func (c *converter) pxcPodLabels(component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "percona-xtradb-cluster",
		"app.kubernetes.io/part-of":    "percona-xtradb-cluster",
		"app.kubernetes.io/instance":   c.db.Name,
		"app.kubernetes.io/managed-by": "percona-xtradb-cluster-operator",
		"app.kubernetes.io/component":  component,
	}
}

// pxcProxy reads the HAProxy or ProxySQL of the cluster.
func (c *converter) pxcProxy() error {
	spec := object(c.cr, "spec")
	typ, expose := pxcHAProxy, "exposePrimary"
	switch {
	case boolean(spec, pxcHAProxy, "enabled"):
	case boolean(spec, pxcProxySQL, "enabled"):
		typ, expose = pxcProxySQL, "expose"
	default:
		return errors.New("neither spec.haproxy nor spec.proxysql is enabled: the provider always runs one of them")
	}
	path := "spec." + typ
	proxy := object(spec, typ)
	b := c.component(componentProxy).
		typ(typ).
		replicas(proxy, path, "size", 0).
		resources(proxy, path).
		configuration(str(proxy, "configuration")).
		service(object(proxy, expose), path+"."+expose).
		perconaAffinity(proxy, path, affinityOff, c.pxcPodLabels(typ)).
		image(str(proxy, "image"), path+".image")
	if typ == pxcProxySQL {
		c.proxySQLStorage(b, proxy, path)
		c.raiseProxySQLMemory(b, path)
	}
	if err := b.done(); err != nil {
		return err
	}

	if t := str(proxy, "exposeReplicas", "type"); typ == pxcHAProxy && t != "" && t != string(corev1.ServiceTypeClusterIP) {
		c.droppedf(c.crRef, path+".exposeReplicas",
			"provider %s doesn't render HAProxy's replicas Service, so the Instance can't carry its %s type",
			c.provider.Name, t,
		)
	}
	return nil
}

// proxySQLMinMemory is the least memory the PXC provider admits for ProxySQL:
// the 1G v1 gives it.
var proxySQLMinMemory = resource.MustParse("1G") //nolint:gochecknoglobals // a constant quantity

// raiseProxySQLMemory raises ProxySQL's memory to the least the provider
// admits. The provider checks the memory limit, or the request when there is
// no limit, and ProxySQL without either is admitted.
func (c *converter) raiseProxySQLMemory(b *component, path string) {
	rr := b.spec.Resources
	if b.err != nil || rr == nil {
		return
	}
	list, kind := rr.Limits, "limits"
	if _, ok := list[corev1.ResourceMemory]; !ok {
		list, kind = rr.Requests, "requests"
	}
	memory, ok := list[corev1.ResourceMemory]
	if !ok || memory.Cmp(proxySQLMinMemory) >= 0 {
		return
	}
	list[corev1.ResourceMemory] = proxySQLMinMemory.DeepCopy()
	c.changedf(c.crRef, path+".resources."+kind+".memory",
		"ProxySQL has %s of memory, and provider %s admits at least %s: the Instance raises it to %s, which restarts the ProxySQL pods",
		memory.String(), c.provider.Name, proxySQLMinMemory.String(), proxySQLMinMemory.String(),
	)
}

// proxySQLStorage copies the size and class of ProxySQL's persistent volume
// claim. Without them the provider would grow a smaller claim to its 2Gi
// default, which fails on a storage class that can't expand. It keeps an
// emptyDir volume as it is, whatever the Instance says.
func (c *converter) proxySQLStorage(b *component, proxy map[string]any, path string) {
	volume := path + ".volumeSpec"
	switch {
	case object(proxy, "volumeSpec", "persistentVolumeClaim") != nil:
		b.storage(object(proxy, "volumeSpec", "persistentVolumeClaim"), volume+".persistentVolumeClaim")
	case object(proxy, "volumeSpec", "emptyDir") != nil:
		c.changedf(c.crRef, volume+".emptyDir",
			"ProxySQL keeps its emptyDir volume: provider %s keeps one it finds, so components[proxy].storage has no effect on this cluster",
			c.provider.Name,
		)
	}
}

// pxcTLS reads the cluster's TLS settings into the TLS parameters of the
// provider, which takes the certificate Secret names literally.
func (c *converter) pxcTLS() error {
	spec := object(c.cr, "spec")
	tls := make(map[string]any)
	if name := str(spec, "sslSecretName"); name != "" {
		tls[tlsCertificate] = name
	}
	if name := str(spec, "sslInternalSecretName"); name != "" && name != c.db.Name+"-ssl-internal" {
		tls[tlsInternalCertificate] = name
	}
	if issuer := issuerOf(object(spec, "tls", "issuerConf")); issuer != nil {
		tls[tlsIssuer] = issuer
	}
	names, err := stringSlice(object(spec, "tls"), "SANs")
	if err != nil {
		return err
	}
	if len(names) > 0 {
		if tls[tlsCertificate] != nil {
			return errors.New("spec.tls.SANs is set along with spec.sslSecretName, which the provider refuses: the certificate carries its own names")
		}
		tls[tlsAdditionalNames] = names
	}
	if enabled, ok, _ := unstructured.NestedBool(spec, "tls", "enabled"); ok && !enabled {
		tls[tlsMode] = tlsModeDisabled
	}
	return c.setTLS(tls)
}
