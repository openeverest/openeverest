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

package monitoring

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

// tokenNote is the Changed note of the token copy of the MonitoringConfig
// everest/mig-pmm.
func tokenNote() Note {
	return Note{
		Object:  "MonitoringConfig everest/mig-pmm",
		Field:   "spec.credentialsSecretName",
		Message: "the PMM token is copied from the key apiKey of the Secret mig-pmm to the key token of a new Secret mig-pmm-pmm-token, which the v2 MonitoringDestination references; mig-pmm stays as it is",
	}
}

func TestConvert(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		configs func(t *testing.T) []*unstructured.Unstructured
		dbs     func(t *testing.T) []*inventory.Database
		opts    func(t *testing.T) Options
		check   func(t *testing.T, r *Result)
		dropped []Note
		changed []Note
	}{
		{
			name: "a monitored database with PMM client resources, checked against the class",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				resources := map[string]any{
					"limits":   map[string]any{"cpu": "500m", "memory": "256Mi"},
					"requests": map[string]any{"cpu": "100m", "memory": "128Mi"},
				}
				set(t, db.Object, resources, "spec", "monitoring", "resources")
				return []*inventory.Database{db}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				require.Len(t, r.Destinations, 1)
				d := r.Destinations[0]
				assert.Equal(t, metav1.TypeMeta{APIVersion: "monitoring.openeverest.io/v1alpha1", Kind: "MonitoringDestination"}, d.TypeMeta)
				assert.Equal(t, metav1.ObjectMeta{Namespace: "everest", Name: "mig-pmm"}, d.ObjectMeta)
				assert.Equal(t, common.ObjectRef{Name: "pmm"}, d.Spec.ClassRef)
				assert.Equal(t, common.Authentication{Mode: "ServiceAccountToken", CredentialsSecretRef: &common.SecretRef{Name: "mig-pmm-pmm-token"}}, d.Spec.Authentication)
				assert.Nil(t, d.Spec.TLS)
				assert.JSONEq(t, `{"url":"https://pmm.example.com"}`, string(d.Spec.Parameters.Raw))

				want := []TokenCopy{{
					Namespace: "everest",
					Source:    "mig-pmm",
					SourceKey: "apiKey",
					Target:    "mig-pmm-pmm-token",
					TargetKey: "token",
					Labels: map[string]string{
						"openeverest.io/monitoring-class": "pmm",
						"openeverest.io/definition":       "ServiceAccountToken",
						"openeverest.io/managed":          "true",
					},
				}}
				assert.Equal(t, want, r.TokenCopies)

				require.Len(t, r.Instances, 1)
				spec := r.Instances["everest/mig-pxc"]
				require.NotNil(t, spec)
				assert.Nil(t, spec.Sources)
				require.Len(t, spec.Destinations, 1)
				entry := spec.Destinations[0]
				assert.Equal(t, "mig-pmm", entry.Name)
				assert.Equal(t, common.MonitoringDestinationRef{Name: "mig-pmm"}, entry.DestinationRef)
				assert.JSONEq(t, `{"resources":{"limits":{"cpu":"500m","memory":"256Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}}`, string(entry.Parameters.Raw))
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "only limits, one of them a whole number",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				db := dbFixture(t, "psmdb", "", "mig-pmm")
				set(t, db.Object, map[string]any{"limits": map[string]any{"cpu": int64(1), "memory": "1G"}}, "spec", "monitoring", "resources")
				return []*inventory.Database{db}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				entry := r.Instances["everest/mig-psmdb"].Destinations[0]
				assert.JSONEq(t, `{"resources":{"limits":{"cpu":"1","memory":"1G"}}}`, string(entry.Parameters.Raw))
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "no PMM client resources, without a class",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pg", "", "mig-pmm")}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				entry := r.Instances["everest/mig-pg"].Destinations[0]
				assert.Nil(t, entry.Parameters)
				assert.Equal(t, common.ObjectRef{Name: "pmm"}, r.Destinations[0].Spec.ClassRef)
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "a database without its DatabaseCluster",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{{Namespace: "everest", Name: "db", Engine: inventory.EnginePXC, MonitoringConfigName: "mig-pmm"}}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Nil(t, r.Instances["everest/db"].Destinations[0].Parameters)
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "another class name",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{ClassName: "pmm-prod"}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Equal(t, common.ObjectRef{Name: "pmm-prod"}, r.Destinations[0].Spec.ClassRef)
				assert.Equal(t, "pmm-prod", r.TokenCopies[0].Labels["openeverest.io/monitoring-class"])
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "the name of a class given as the class name",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				class := classFixture(t)
				class.Name = "pmm-prod"
				return Options{ClassName: "pmm-prod", Class: class}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Equal(t, common.ObjectRef{Name: "pmm-prod"}, r.Destinations[0].Spec.ClassRef)
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "no TLS verification",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				c := configFixture(t, "")
				set(t, c, false, "spec", "verifyTLS")
				return []*unstructured.Unstructured{c}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Equal(t, &common.TLSConfig{InsecureSkipVerify: true}, r.Destinations[0].Spec.TLS)
			},
			changed: []Note{
				{
					Object:  "MonitoringConfig everest/mig-pmm",
					Field:   "spec.verifyTLS",
					Message: "v1 doesn't verify the PMM server's certificate, so neither does the v2 MonitoringDestination: spec.tls.insecureSkipVerify is true",
				},
				tokenNote(),
			},
		},
		{
			name: "plain HTTP without TLS verification, and a URL with a port and a trailing slash",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				c := configFixture(t, "")
				set(t, c, false, "spec", "verifyTLS")
				set(t, c, "http://pmm.monitoring.svc:8080/", "spec", "pmm", "url")
				return []*unstructured.Unstructured{c}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Nil(t, r.Destinations[0].Spec.TLS)
				assert.JSONEq(t, `{"url":"http://pmm.monitoring.svc:8080/"}`, string(r.Destinations[0].Spec.Parameters.Raw))
			},
			dropped: []Note{{
				Object:  "MonitoringConfig everest/mig-pmm",
				Field:   "spec.verifyTLS",
				Message: "the URL http://pmm.monitoring.svc:8080/ is plain HTTP, so there is no certificate to verify or skip",
			}},
			changed: []Note{tokenNote()},
		},
		{
			name: "a PMM client image and allowed namespaces, with the class",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				c := configFixture(t, "")
				set(t, c, "percona/pmm-client:3.1.0", "spec", "pmm", "image")
				set(t, c, []any{"everest", "other"}, "spec", "allowedNamespaces")
				return []*unstructured.Unstructured{c}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			dropped: []Note{
				{
					Object:  "MonitoringConfig everest/mig-pmm",
					Field:   "spec.pmm.image",
					Message: `v2 runs the pmm-client image of the MonitoringClass pmm, percona/pmm-client:3.8.0, not "percona/pmm-client:3.1.0"`,
				},
				{
					Object:  "MonitoringConfig everest/mig-pmm",
					Field:   "spec.allowedNamespaces",
					Message: "deprecated in v1 and ignored since; a v2 MonitoringDestination serves its own namespace only",
				},
			},
			changed: []Note{tokenNote()},
		},
		{
			name: "a PMM client image, without a class",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				c := configFixture(t, "")
				set(t, c, "percona/pmm-client:3.1.0", "spec", "pmm", "image")
				return []*unstructured.Unstructured{c}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm")}
			},
			dropped: []Note{{
				Object:  "MonitoringConfig everest/mig-pmm",
				Field:   "spec.pmm.image",
				Message: `v2 runs the pmm-client image of the MonitoringClass pmm, its spec.providerManaged.agentImage, not "percona/pmm-client:3.1.0"`,
			}},
			changed: []Note{tokenNote()},
		},
		{
			name: "resource claims",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return []*unstructured.Unstructured{configFixture(t, "")}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				resources := map[string]any{
					"claims": []any{map[string]any{"name": "gpu"}},
					"limits": map[string]any{"memory": "256Mi"},
				}
				set(t, db.Object, resources, "spec", "monitoring", "resources")
				return []*inventory.Database{db}
			},
			opts: func(t *testing.T) Options {
				t.Helper()
				return Options{Class: classFixture(t)}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.JSONEq(t, `{"resources":{"limits":{"memory":"256Mi"}}}`, string(r.Instances["everest/mig-pxc"].Destinations[0].Parameters.Raw))
			},
			dropped: []Note{{
				Object:  "DatabaseCluster everest/mig-pxc",
				Field:   "spec.monitoring.resources.claims",
				Message: "the pmm class sets no resource claims on the pmm-client container",
			}},
			changed: []Note{tokenNote()},
		},
		{
			name: "a MonitoringConfig no database uses",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				unused := configFixture(t, "unused")
				set(t, unused, "mysql", "spec", "type")
				return []*unstructured.Unstructured{configFixture(t, ""), unused}
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "mig-pmm"), dbFixture(t, "pg", "", "")}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				require.Len(t, r.Destinations, 1)
				assert.Equal(t, "mig-pmm", r.Destinations[0].Name)
				require.Len(t, r.TokenCopies, 1)
				assert.Equal(t, []string{"everest/mig-pxc"}, slices.Sorted(maps.Keys(r.Instances)))
			},
			dropped: []Note{{Object: "MonitoringConfig everest/unused", Message: "no database uses it, so it is not carried over"}},
			changed: []Note{tokenNote()},
		},
		{
			name: "nothing monitored",
			configs: func(t *testing.T) []*unstructured.Unstructured {
				t.Helper()
				return nil
			},
			dbs: func(t *testing.T) []*inventory.Database {
				t.Helper()
				return []*inventory.Database{dbFixture(t, "pxc", "", "")}
			},
			check: func(t *testing.T, r *Result) {
				t.Helper()
				assert.Empty(t, r.Destinations)
				assert.NotNil(t, r.Destinations)
				assert.Empty(t, r.TokenCopies)
				assert.NotNil(t, r.TokenCopies)
				assert.Empty(t, r.Instances)
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := Options{}
			if tc.opts != nil {
				opts = tc.opts(t)
			}
			r, err := Convert(tc.configs(t), tc.dbs(t), opts)
			require.NoError(t, err)
			if tc.check != nil {
				tc.check(t, r)
			}
			assert.Equal(t, tc.dropped, r.Dropped)
			assert.Equal(t, tc.changed, r.Changed)

			// The result holds no Secret value, and encodes.
			b, err := json.Marshal(r)
			require.NoError(t, err)
			assert.NotContains(t, string(b), "glsa_")
		})
	}
}

func TestConvertErrors(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		mutate func(t *testing.T, c *unstructured.Unstructured)
		// class changes the pmm class; nil means no class.
		class func(c *monitoringv1alpha1.MonitoringClass)
		opts  Options
		db    func(t *testing.T) *inventory.Database
		err   string
	}{
		{
			name: "a URL with a path",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "https://example.com/pmm", "spec", "pmm", "url")
			},
			err: `MonitoringConfig everest/mig-pmm: spec.pmm.url "https://example.com/pmm" isn't the base URL of a PMM server`,
		},
		{
			name: "a URL with a query",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "https://pmm.example.com?x=1", "spec", "pmm", "url")
			},
			err: "without a path, a query or user information, which the pmm class requires",
		},
		{
			name: "a URL with user information",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "https://admin@pmm.example.com", "spec", "pmm", "url")
			},
			err: `spec.pmm.url "https://admin@pmm.example.com" isn't the base URL`,
		},
		{
			name: "a URL without a scheme",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "pmm.example.com", "spec", "pmm", "url")
			},
			err: `spec.pmm.url "pmm.example.com" isn't the base URL`,
		},
		{
			name: "no URL",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				unstructured.RemoveNestedField(c.Object, "spec", "pmm", "url")
			},
			err: "MonitoringConfig everest/mig-pmm: no spec.pmm.url",
		},
		{
			name: "no credentials Secret",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				unstructured.RemoveNestedField(c.Object, "spec", "credentialsSecretName")
			},
			err: "MonitoringConfig everest/mig-pmm: no spec.credentialsSecretName",
		},
		{
			name: "a type other than pmm",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "prometheus", "spec", "type")
			},
			err: `MonitoringConfig everest/mig-pmm: unknown monitoring type "prometheus": v2 converts only pmm`,
		},
		{
			name: "a field of the wrong type",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "yes", "spec", "verifyTLS")
			},
			err: "MonitoringConfig everest/mig-pmm: decode: ",
		},
		{
			name: "not a MonitoringConfig",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				c.SetKind("BackupStorage")
			},
			err: "everest/mig-pmm: not a v1 MonitoringConfig but everest.percona.com/v1alpha1, Kind=BackupStorage",
		},
		{
			name: "a name that isn't a DNS label",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				c.SetName("pmm.example")
			},
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				return dbFixture(t, "pxc", "", "pmm.example")
			},
			err: "MonitoringConfig everest/pmm.example: the name, which the v2 MonitoringDestination and the entries of the Instances' spec.monitoring.destinations take, isn't valid there",
		},
		{
			name: "a name longer than 63 characters",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				c.SetName(strings.Repeat("p", 64))
			},
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				return dbFixture(t, "pxc", "", strings.Repeat("p", 64))
			},
			err: "must be no more than 63 characters",
		},
		{
			name: "a credentials Secret with the name of the token Secret",
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "mig-pmm-pmm-token", "spec", "credentialsSecretName")
			},
			err: "MonitoringConfig everest/mig-pmm: its PMM token would be copied to the Secret mig-pmm-pmm-token, which is the credentials Secret of a v1 MonitoringConfig",
		},
		{
			name: "a database naming a MonitoringConfig that doesn't exist",
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				return dbFixture(t, "pxc", "", "missing")
			},
			err: "DatabaseCluster everest/mig-pxc: spec.monitoring.monitoringConfigName names the MonitoringConfig everest/missing, which doesn't exist",
		},
		{
			name: "a database in another namespace than the MonitoringConfig",
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				db.Namespace = "other"
				return db
			},
			err: "DatabaseCluster other/mig-pxc: spec.monitoring.monitoringConfigName names the MonitoringConfig other/mig-pmm, which doesn't exist",
		},
		{
			name: "PMM client resources that don't decode",
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				set(t, db.Object, map[string]any{"limits": map[string]any{"cpu": "lots"}}, "spec", "monitoring", "resources")
				return db
			},
			err: "DatabaseCluster everest/mig-pxc: decode: ",
		},
		{
			name:  "a class without the ServiceAccountToken mode",
			class: func(c *monitoringv1alpha1.MonitoringClass) { c.Spec.AuthModes = []common.AuthMode{{Name: "BasicAuth"}} },
			err:   "the MonitoringClass pmm has no authentication mode ServiceAccountToken, the one a v1 MonitoringConfig's token converts to; it has BasicAuth",
		},
		{
			name: "a class whose ServiceAccountToken mode requires another key",
			class: func(c *monitoringv1alpha1.MonitoringClass) {
				c.Spec.AuthModes[0].Credentials.Required = []string{"token", "username"}
			},
			err: "the authentication mode ServiceAccountToken of the MonitoringClass pmm requires the keys [username] besides token",
		},
		{
			name:  "a class name other than the class's",
			class: func(*monitoringv1alpha1.MonitoringClass) {},
			opts:  Options{ClassName: "pmm-prod"},
			err:   `the class name "pmm-prod" isn't that of the MonitoringClass given, "pmm"`,
		},
		{
			name: "a URL the class's destination parameters schema refuses",
			class: func(c *monitoringv1alpha1.MonitoringClass) {
				url := c.Spec.DestinationParametersSchema.OpenAPIV3Schema.Properties["url"]
				url.Pattern = "^https://"
				c.Spec.DestinationParametersSchema.OpenAPIV3Schema.Properties["url"] = url
			},
			mutate: func(t *testing.T, c *unstructured.Unstructured) {
				t.Helper()
				set(t, c, "http://pmm.example.com", "spec", "pmm", "url")
			},
			err: "MonitoringConfig everest/mig-pmm: v2 would not accept the converted MonitoringDestination: parameters rejected by the destinationParametersSchema of the MonitoringClass pmm",
		},
		{
			name:  "PMM client resources a class without an instance parameters schema refuses",
			class: func(c *monitoringv1alpha1.MonitoringClass) { c.Spec.InstanceParametersSchema = nil },
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				set(t, db.Object, map[string]any{"limits": map[string]any{"cpu": "1"}}, "spec", "monitoring", "resources")
				return db
			},
			err: "DatabaseCluster everest/mig-pxc: v2 would not bind the Instance to the MonitoringDestination mig-pmm: parameters rejected by the instanceParametersSchema of the MonitoringClass pmm",
		},
		{
			name: "PMM client resources the class's instance parameters schema refuses",
			class: func(c *monitoringv1alpha1.MonitoringClass) {
				resources := c.Spec.InstanceParametersSchema.OpenAPIV3Schema.Properties["resources"]
				limits := resources.Properties["limits"]
				limits.MaxProperties = new(int64(1))
				resources.Properties["limits"] = limits
				c.Spec.InstanceParametersSchema.OpenAPIV3Schema.Properties["resources"] = resources
			},
			db: func(t *testing.T) *inventory.Database {
				t.Helper()
				db := dbFixture(t, "pxc", "", "mig-pmm")
				set(t, db.Object, map[string]any{"limits": map[string]any{"cpu": "1", "memory": "1Gi"}}, "spec", "monitoring", "resources")
				return db
			},
			err: "parameters rejected by the instanceParametersSchema of the MonitoringClass pmm",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := configFixture(t, "")
			if tc.mutate != nil {
				tc.mutate(t, c)
			}
			db := dbFixture(t, "pxc", "", "mig-pmm")
			if tc.db != nil {
				db = tc.db(t)
			}
			opts := tc.opts
			if tc.class != nil {
				class := classFixture(t)
				tc.class(class)
				opts.Class = class
			}
			r, err := Convert([]*unstructured.Unstructured{c}, []*inventory.Database{db}, opts)
			require.Error(t, err)
			assert.Nil(t, r)
			assert.Contains(t, err.Error(), tc.err)
		})
	}
}

func TestConvertReportsEveryError(t *testing.T) {
	t.Parallel()

	withPath := configFixture(t, "with-path")
	set(t, withPath, "https://example.com/pmm", "spec", "pmm", "url")
	noSecret := configFixture(t, "no-secret")
	unstructured.RemoveNestedField(noSecret.Object, "spec", "credentialsSecretName")
	configs := []*unstructured.Unstructured{configFixture(t, ""), withPath, noSecret}
	dbs := []*inventory.Database{
		dbFixture(t, "pxc", "", "mig-pmm"),
		dbFixture(t, "psmdb", "", "with-path"),
		dbFixture(t, "pg", "", "no-secret"),
		dbFixture(t, "pg", "orphan", "missing"),
	}
	r, err := Convert(configs, dbs, Options{Class: classFixture(t)})
	require.Error(t, err)
	assert.Nil(t, r)
	msg := err.Error()
	assert.Contains(t, msg, "MonitoringConfig everest/with-path: ")
	assert.Contains(t, msg, "MonitoringConfig everest/no-secret: ")
	assert.Contains(t, msg, "DatabaseCluster everest/orphan: ")
	assert.NotContains(t, msg, "everest/mig-pmm")
	// The databases of a MonitoringConfig that didn't convert add nothing.
	assert.NotContains(t, msg, "DatabaseCluster everest/mig-psmdb")
	assert.NotContains(t, msg, "DatabaseCluster everest/mig-pg")
}

func TestConvertIsDeterministic(t *testing.T) {
	t.Parallel()

	configs := func(t *testing.T) []*unstructured.Unstructured {
		t.Helper()
		other := configFixture(t, "pmm-b")
		other.SetNamespace("apps")
		return []*unstructured.Unstructured{configFixture(t, "pmm-b"), configFixture(t, "pmm-a"), other, configFixture(t, "pmm-c")}
	}
	dbs := func(t *testing.T) []*inventory.Database {
		t.Helper()
		inApps := dbFixture(t, "pg", "", "pmm-b")
		inApps.Namespace = "apps"
		inApps.Object.SetNamespace("apps")
		return []*inventory.Database{
			dbFixture(t, "pxc", "", "pmm-b"),
			inApps,
			dbFixture(t, "psmdb", "", "pmm-a"),
			dbFixture(t, "pg", "", "pmm-a"),
		}
	}

	first, err := Convert(configs(t), dbs(t), Options{Class: classFixture(t)})
	require.NoError(t, err)
	names := make([]string, 0, len(first.Destinations))
	for _, d := range first.Destinations {
		names = append(names, d.Namespace+"/"+d.Name)
	}
	assert.Equal(t, []string{"apps/pmm-b", "everest/pmm-a", "everest/pmm-b"}, names)
	targets := make([]string, 0, len(first.TokenCopies))
	for _, c := range first.TokenCopies {
		targets = append(targets, c.Namespace+"/"+c.Target)
	}
	assert.Equal(t, []string{"apps/pmm-b-pmm-token", "everest/pmm-a-pmm-token", "everest/pmm-b-pmm-token"}, targets)
	assert.Equal(t, []string{"apps/mig-pg", "everest/mig-pg", "everest/mig-psmdb", "everest/mig-pxc"}, slices.Sorted(maps.Keys(first.Instances)))
	assert.Equal(t, []Note{{Object: "MonitoringConfig everest/pmm-c", Message: "no database uses it, so it is not carried over"}}, first.Dropped)
	want := &corev1alpha1.InstanceMonitoringSpec{
		Destinations: []corev1alpha1.InstanceMonitoringDestination{{Name: "pmm-b", DestinationRef: common.MonitoringDestinationRef{Name: "pmm-b"}}},
	}
	assert.Equal(t, want, first.Instances["apps/mig-pg"])

	firstJSON, err := json.Marshal(first)
	require.NoError(t, err)
	for range 5 {
		c, d := configs(t), dbs(t)
		slices.Reverse(c)
		slices.Reverse(d)
		r, err := Convert(c, d, Options{Class: classFixture(t)})
		require.NoError(t, err)
		got, err := json.Marshal(r)
		require.NoError(t, err)
		assert.JSONEq(t, string(firstJSON), string(got))
	}
}

func TestDrop(t *testing.T) {
	t.Parallel()

	inApps := dbFixture(t, "pg", "", "pmm-apps")
	inApps.Namespace = "apps"
	dbs := []*inventory.Database{
		dbFixture(t, "pxc", "", "mig-pmm"),
		dbFixture(t, "psmdb", "", ""),
		inApps,
	}
	want := []Note{
		{
			Object: "DatabaseCluster apps/mig-pg",
			Field:  "spec.monitoring.monitoringConfigName",
			Message: "no monitoring-pmm release qualifies, so the database is migrated without monitoring and stops sending metrics to the PMM server of the MonitoringConfig pmm-apps;" +
				" to add it back, install monitoring-pmm, create a MonitoringDestination of the pmm class in the namespace apps, and add it to the Instance's spec.monitoring.destinations",
		},
		{
			Object: "DatabaseCluster everest/mig-pxc",
			Field:  "spec.monitoring.monitoringConfigName",
			Message: "no monitoring-pmm release qualifies, so the database is migrated without monitoring and stops sending metrics to the PMM server of the MonitoringConfig mig-pmm;" +
				" to add it back, install monitoring-pmm, create a MonitoringDestination of the pmm class in the namespace everest, and add it to the Instance's spec.monitoring.destinations",
		},
	}
	assert.Equal(t, want, Drop(dbs))
	assert.Empty(t, Drop([]*inventory.Database{dbFixture(t, "pxc", "", "")}))
	assert.Empty(t, Drop(nil))
}

func TestTokenSecretName(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "mig-pmm-pmm-token", TokenSecretName("mig-pmm"))
}

func TestV1MonitoringConfigGVK(t *testing.T) {
	t.Parallel()
	assert.Equal(t, inventory.MonitoringConfigGVK(), V1MonitoringConfigGVK())
}
