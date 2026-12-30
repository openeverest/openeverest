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

// Package chart tests what the openeverest chart renders, in a random
// namespace and with random names, so that nothing in it depends on the
// defaults.
package chart

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// chartDir is the chart, from this directory.
const chartDir = "../../charts/openeverest"

// randomName returns prefix and six random lowercase letters.
func randomName(prefix string) string {
	b := []byte(prefix)
	for range 6 {
		b = append(b, byte('a'+rand.IntN(26))) //nolint:gosec // names, not secrets
	}
	return string(b)
}

// manifests are the objects a render produced.
type manifests []*unstructured.Unstructured

// sourceAnnotation records, on each object render returns, the template
// that rendered it, such as openeverest/templates/NOTES.txt.
const sourceAnnotation = "test.openeverest.io/source"

// ownObjects returns the objects the chart's own templates render, leaving
// out those of its dependencies.
func (m manifests) ownObjects() manifests {
	var own manifests
	for _, obj := range m {
		if strings.HasPrefix(obj.GetAnnotations()[sourceAnnotation], "openeverest/templates/") {
			own = append(own, obj)
		}
	}
	return own
}

// render renders the chart as release openeverest in namespace, with the
// values set (dotted paths), and returns its objects. The dependencies
// that helm dependency build downloads are rendered only if they were.
func render(t *testing.T, namespace string, set map[string]any) manifests {
	t.Helper()
	objects, _ := renderWithNotes(t, namespace, set)
	return objects
}

// renderWithNotes renders like render, and returns NOTES.txt too.
func renderWithNotes(t *testing.T, namespace string, set map[string]any) (manifests, string) {
	t.Helper()
	values := map[string]any{}
	for path, value := range set {
		setPath(values, strings.Split(path, "."), value)
	}
	return renderRelease(t, "openeverest", namespace, values)
}

// renderRelease renders the chart as the release named release, in
// namespace, with values, a tree of values as in a values file.
func renderRelease(t *testing.T, release, namespace string, values map[string]any) (manifests, string) {
	t.Helper()
	chrt, err := loader.Load(chartDir)
	require.NoError(t, err)
	require.NoError(t, chartutil.ProcessDependenciesWithMerge(chrt, values))
	renderValues, err := chartutil.ToRenderValues(chrt, values,
		chartutil.ReleaseOptions{Name: release, Namespace: namespace, Revision: 1, IsInstall: true},
		chartutil.DefaultCapabilities)
	require.NoError(t, err)
	files, err := engine.Render(chrt, renderValues)
	require.NoError(t, err)

	var objects manifests
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !strings.HasSuffix(name, ".yaml") {
			continue
		}
		decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(files[name]), 4096)
		for {
			obj := map[string]any{}
			err := decoder.Decode(&obj)
			if errors.Is(err, io.EOF) {
				break
			}
			require.NoError(t, err, name)
			if len(obj) == 0 {
				continue
			}
			u := &unstructured.Unstructured{Object: obj}
			annotations := u.GetAnnotations()
			if annotations == nil {
				annotations = map[string]string{}
			}
			annotations[sourceAnnotation] = name
			u.SetAnnotations(annotations)
			objects = append(objects, u)
		}
	}
	return objects, files["openeverest/templates/NOTES.txt"]
}

func setPath(values map[string]any, path []string, value any) {
	if len(path) == 1 {
		values[path[0]] = value
		return
	}
	next, ok := values[path[0]].(map[string]any)
	if !ok {
		next = map[string]any{}
		values[path[0]] = next
	}
	setPath(next, path[1:], value)
}

// all returns the objects of kind, converted to T.
func all[T any](t *testing.T, m manifests, kind string) []*T {
	t.Helper()
	var out []*T
	for _, obj := range m {
		if obj.GetKind() != kind {
			continue
		}
		typed := new(T)
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, typed), "%s %s", kind, obj.GetName())
		out = append(out, typed)
	}
	return out
}

// one returns the object of kind named name.
func one[T any](t *testing.T, m manifests, kind, name string) *T {
	t.Helper()
	for _, obj := range m {
		if obj.GetKind() == kind && obj.GetName() == name {
			typed := new(T)
			require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, typed))
			return typed
		}
	}
	require.FailNow(t, fmt.Sprintf("the chart renders no %s %s", kind, name))
	return nil
}

func env(t *testing.T, container corev1.Container, name string) corev1.EnvVar {
	t.Helper()
	for _, e := range container.Env {
		if e.Name == name {
			return e
		}
	}
	require.FailNow(t, fmt.Sprintf("container %s sets no %s", container.Name, name))
	return corev1.EnvVar{}
}

// renamedService returns the values that give the server's Service a random
// name, and the Plugin Hub the URL that the chart then requires.
func renamedService() map[string]any {
	return map[string]any{
		"server.service.name":        randomName("api-"),
		"plugin-hub.openeverest.url": "http://api.example.svc:8080",
	}
}

// dnsNames are the names a certificate for the Service must be valid for.
func dnsNames(svc *corev1.Service) []string {
	withNamespace := svc.Name + "." + svc.Namespace
	return []string{svc.Name, withNamespace, withNamespace + ".svc", withNamespace + ".svc.cluster.local"}
}

// certificate parses the PEM certificate in the Secret's key.
func certificate(t *testing.T, secret *corev1.Secret, key string) *x509.Certificate {
	t.Helper()
	data, ok := secret.Data[key]
	require.True(t, ok, "Secret %s has no %s", secret.Name, key)
	block, _ := pem.Decode(data)
	require.NotNil(t, block, "%s of Secret %s is no PEM", key, secret.Name)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	return cert
}

// The certificates the chart generates are valid for the Services it
// renders, whatever their names and namespace, and the webhooks call the
// Service the controller's certificate is for.
func TestCertificatesMatchTheServices(t *testing.T) {
	t.Parallel()
	namespace, service, secretName := randomName("oe-"), randomName("api-"), randomName("tls-")
	m := render(t, namespace, map[string]any{
		"server.service.name":    service,
		"server.tls.enabled":     true,
		"server.tls.secret.name": secretName,
		// The Plugin Hub needs a publicly trusted URL with TLS.
		"plugin-hub.openeverest.url": "https://openeverest.example.com",
	})

	// The server creates its self-signed certificate at startup, for the
	// names of the Service SERVICE_NAME names in its own namespace
	// (internal/server/tls.go), so it must name the rendered Service.
	t.Run("server", func(t *testing.T) {
		t.Parallel()
		svc := one[corev1.Service](t, m, "Service", service)
		server := one[appsv1.Deployment](t, m, "Deployment", "openeverest-server")
		assert.Equal(t, svc.Namespace, server.Namespace)
		assert.Equal(t, svc.Name, env(t, server.Spec.Template.Spec.Containers[0], "SERVICE_NAME").Value)
		assert.Equal(t, secretName, env(t, server.Spec.Template.Spec.Containers[0], "TLS_SECRET_NAME").Value)
	})

	t.Run("webhook", func(t *testing.T) {
		t.Parallel()
		hooks := all[admissionregistrationv1.ValidatingWebhookConfiguration](t, m.ownObjects(), "ValidatingWebhookConfiguration")
		require.Len(t, hooks, 1)
		secret := one[corev1.Secret](t, m, "Secret", "openeverest-controller-webhook-tls")
		cert := certificate(t, secret, "tls.crt")
		ca := certificate(t, secret, "ca.crt")
		require.NoError(t, cert.CheckSignatureFrom(ca))
		require.NotEmpty(t, hooks[0].Webhooks)
		for _, hook := range hooks[0].Webhooks {
			ref := hook.ClientConfig.Service
			require.NotNil(t, ref, hook.Name)
			svc := one[corev1.Service](t, m, "Service", ref.Name)
			assert.Equal(t, svc.Namespace, ref.Namespace, hook.Name)
			assert.ElementsMatch(t, dnsNames(svc), cert.DNSNames, hook.Name)
			assert.Equal(t, secret.Data["ca.crt"], hook.ClientConfig.CABundle, hook.Name)
		}
	})
}

// Every Service reference the chart renders, and its install notes, name a
// Service it renders.
func TestReferencesNameTheRenderedServices(t *testing.T) {
	t.Parallel()
	namespace, service := randomName("oe-"), randomName("api-")
	m, notes := renderWithNotes(t, namespace, map[string]any{
		"server.service.name":        service,
		"plugin-hub.openeverest.url": fmt.Sprintf("http://%s.%s.svc:8080", service, namespace),
		"ingress.enabled":            true,
		"ingress.hosts":              []any{map[string]any{"host": "oe.example.com", "paths": []any{map[string]any{"path": "/", "pathType": "Prefix"}}}},
	})

	ingress := one[networkingv1.Ingress](t, m, "Ingress", "openeverest-server")
	for _, rule := range ingress.Spec.Rules {
		for _, path := range rule.HTTP.Paths {
			svc := one[corev1.Service](t, m, "Service", path.Backend.Service.Name)
			assert.Equal(t, namespace, svc.Namespace)
		}
	}
	assert.Contains(t, notes, fmt.Sprintf("kubectl port-forward svc/%s 8080:8080 -n %s", service, namespace))
}

// No template spells out the name of a Service the chart renders: the
// named templates in _helpers.tpl give it, once.
func TestServiceNamesAreWrittenOnce(t *testing.T) {
	t.Parallel()
	m := render(t, randomName("oe-"), renamedService())
	templates, err := filepath.Glob(filepath.Join(chartDir, "templates", "*"))
	require.NoError(t, err)
	nested, err := filepath.Glob(filepath.Join(chartDir, "templates", "*", "*"))
	require.NoError(t, err)
	templates = append(templates, nested...)

	services := all[corev1.Service](t, m.ownObjects(), "Service")
	require.NotEmpty(t, services)
	for _, svc := range services {
		literal := regexp.MustCompile(`(^|[^-.a-z0-9])` + regexp.QuoteMeta(svc.Name) + `($|[^-a-z0-9])`)
		var in []string
		for _, file := range templates {
			data, err := os.ReadFile(file) //nolint:gosec // the chart's own templates
			if errors.Is(err, syscall.EISDIR) {
				continue
			}
			require.NoError(t, err)
			if literal.Match(data) {
				in = append(in, file)
			}
		}
		assert.LessOrEqual(t, len(in), 1, "Service %s is named in %v", svc.Name, in)
	}
}

// No pod the chart renders gets Kubernetes' service-link variables, which
// would land in the OPENEVEREST_ prefix for Services named openeverest-*.
func TestPodsTurnServiceLinksOff(t *testing.T) {
	t.Parallel()
	m := render(t, randomName("oe-"), renamedService()).ownObjects()

	var pods int
	for _, obj := range m {
		spec, found, err := unstructured.NestedMap(obj.Object, "spec", "template", "spec")
		require.NoError(t, err)
		if !found {
			continue
		}
		pods++
		links, found, err := unstructured.NestedBool(spec, "enableServiceLinks")
		require.NoError(t, err)
		assert.True(t, found, "%s %s sets no enableServiceLinks", obj.GetKind(), obj.GetName())
		assert.False(t, links, "%s %s", obj.GetKind(), obj.GetName())
	}
	assert.GreaterOrEqual(t, pods, 3, "the server, the controller and the uninstall check")
}

// Nor does the controller that the kustomize config deploys for the
// chainsaw suites.
func TestKustomizeControllerTurnsServiceLinksOff(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "manager", "manager.yaml"))
	require.NoError(t, err)

	decoder := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var deployments int
	for {
		var deployment appsv1.Deployment
		err := decoder.Decode(&deployment)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		if deployment.Kind != "Deployment" {
			continue
		}
		deployments++
		require.NotNil(t, deployment.Spec.Template.Spec.EnableServiceLinks, deployment.Name)
		assert.False(t, *deployment.Spec.Template.Spec.EnableServiceLinks, deployment.Name)
	}
	assert.Equal(t, 1, deployments)
}
