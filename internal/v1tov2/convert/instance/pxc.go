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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
		perconaAffinity(pxc, path, corev1.LabelHostname).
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
	c.copySecret(users, usersSecretName(c.db.Name), holdsUsers)
	return nil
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
		perconaAffinity(proxy, path, affinityOff).
		image(str(proxy, "image"), path+".image")
	if typ == pxcProxySQL {
		c.proxySQLStorage(b, proxy, path)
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
