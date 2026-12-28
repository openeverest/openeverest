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

// Package monitoring converts the PMM monitoring of an OpenEverest v1
// installation to v2:
//
//   - each v1 MonitoringConfig a database uses becomes a
//     MonitoringDestination of the pmm MonitoringClass, which the
//     monitoring-pmm extension ships, in the same namespace and with the
//     same name;
//   - the monitoring of each v1 DatabaseCluster becomes the
//     spec.monitoring of its v2 Instance: one entry, which sends to that
//     destination with the PMM client resources v1 set.
//
// v1 keeps the PMM 3 service account token of a MonitoringConfig under the
// key apiKey of its credentials Secret; v2's ServiceAccountToken mode
// reads it from the key token. The conversion plans a copy of the token to
// a new Secret, which the destination references, and leaves v1's Secret
// as it is. It never reads or writes the token.
//
// The converters read v1 objects as unstructured and write core's API
// types. They read nothing else and write nothing anywhere. The result
// lists the v1 settings v2 won't keep (Dropped) and the values the
// conversion changed in a way the user should know about (Changed). Each
// converted object is checked offline the way v2 would check it: against
// the schema and validation rules of its CRD and, when the caller has it,
// the pmm MonitoringClass.
//
// PMM 2 servers are refused before the conversion runs, so it takes every
// MonitoringConfig to point at a PMM 3 server.
package monitoring

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	common "github.com/openeverest/openeverest/api/v2/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/api/v2/monitoring/v1alpha1"
	pkgcommon "github.com/openeverest/openeverest/v2/internal/common"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
)

const (
	// DefaultClassName is the name of the MonitoringClass the monitoring-pmm
	// chart installs by default.
	DefaultClassName = "pmm"
	// AuthModeServiceAccountToken is the authentication mode of the pmm
	// class that takes a PMM service account token.
	AuthModeServiceAccountToken = "ServiceAccountToken"
	// SourceKey is the key of the PMM token in the credentials Secret of a
	// v1 MonitoringConfig.
	SourceKey = "apiKey"
	// TargetKey is the key the ServiceAccountToken mode of the pmm class
	// reads the token from.
	TargetKey = "token"

	// v1TypePMM is the spec.type of a v1 MonitoringConfig of PMM.
	v1TypePMM = "pmm"
	// tokenSecretSuffix ends the name of the Secret the token is copied to.
	tokenSecretSuffix = "-pmm-token"
)

// TokenSecretName returns the name of the Secret the token of the v1
// MonitoringConfig config is copied to: <config>-pmm-token.
func TokenSecretName(config string) string {
	return config + tokenSecretSuffix
}

// V1MonitoringConfigGVK returns the kind of v1's MonitoringConfig.
func V1MonitoringConfigGVK() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "everest.percona.com", Version: "v1alpha1", Kind: "MonitoringConfig"}
}

// Note is something about a v1 object the conversion couldn't carry over or
// changed.
type Note struct {
	// Object is the kind and namespace/name of the v1 object, e.g.
	// "MonitoringConfig everest/pmm".
	Object string `json:"object"`
	// Field is the JSON path of the v1 field, empty if the note isn't about
	// one field.
	Field string `json:"field,omitempty"`
	// Message says what happened to it.
	Message string `json:"message"`
}

// notes collects the notes of a conversion.
type notes struct {
	dropped []Note
	changed []Note
}

func (n *notes) dropf(object, field, format string, args ...any) {
	n.dropped = append(n.dropped, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}

func (n *notes) changef(object, field, format string, args ...any) {
	n.changed = append(n.changed, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}

// Options are what Convert needs besides the v1 objects.
type Options struct {
	// ClassName is the name of the pmm MonitoringClass. Empty means the
	// name of Class or, without Class, DefaultClassName.
	ClassName string
	// Class is the pmm MonitoringClass of the monitoring-pmm release the
	// migration installs. When set, it must have the ServiceAccountToken
	// authentication mode, and each destination's parameters and each
	// Instance entry's parameters are checked against its schemas, as core
	// checks them. Nil skips that.
	Class *monitoringv1alpha1.MonitoringClass
}

// TokenCopy is a copy of the PMM token of a v1 MonitoringConfig to the
// Secret its v2 MonitoringDestination references. It describes the copy:
// the token is neither read nor recorded.
type TokenCopy struct {
	// Namespace is the namespace of both Secrets.
	Namespace string `json:"namespace"`
	// Source is the credentials Secret of the v1 MonitoringConfig, which
	// stays as it is.
	Source string `json:"source"`
	// SourceKey is the key of the token in Source.
	SourceKey string `json:"sourceKey"`
	// Target is the Secret to create, named by TokenSecretName.
	Target string `json:"target"`
	// TargetKey is the key of the token in Target.
	TargetKey string `json:"targetKey"`
	// Labels are the labels to set on Target: those spec 020 gives a
	// credentials Secret of the class's ServiceAccountToken mode, and
	// openeverest.io/managed, so v2's API may rotate it.
	Labels map[string]string `json:"labels"`
}

// Result is what Convert makes of v1's monitoring.
type Result struct {
	// Destinations are the v2 MonitoringDestinations, sorted by namespace
	// and name. Each has the namespace and name of the v1 MonitoringConfig
	// it comes from.
	Destinations []monitoringv1alpha1.MonitoringDestination `json:"destinations"`
	// TokenCopies are the copies of the tokens to the Secrets the
	// destinations reference, sorted by namespace and target.
	TokenCopies []TokenCopy `json:"tokenCopies"`
	// Instances maps the namespace/name of each monitored database to the
	// spec.monitoring of its Instance.
	Instances map[string]*corev1alpha1.InstanceMonitoringSpec `json:"instances"`
	// Dropped are the v1 settings v2 won't keep.
	Dropped []Note `json:"dropped,omitempty"`
	// Changed are the values the conversion changed.
	Changed []Note `json:"changed,omitempty"`
}

// v1MonitoringConfig is the part of v1's MonitoringConfig the conversion
// reads.
type v1MonitoringConfig struct {
	Spec struct {
		Type                  string   `json:"type"`
		CredentialsSecretName string   `json:"credentialsSecretName"`
		AllowedNamespaces     []string `json:"allowedNamespaces"`
		PMM                   struct {
			URL   string `json:"url"`
			Image string `json:"image"`
		} `json:"pmm"`
		VerifyTLS *bool `json:"verifyTLS"` //nolint:tagliatelle // v1's field name
	} `json:"spec"`
}

// v1Monitoring is the part of v1's DatabaseCluster the conversion reads.
type v1Monitoring struct {
	Spec struct {
		Monitoring struct {
			Resources corev1.ResourceRequirements `json:"resources"`
		} `json:"monitoring"`
	} `json:"spec"`
}

// instanceParameters are the parameters of an Instance entry of the pmm
// class.
type instanceParameters struct {
	Resources *instanceResources `json:"resources,omitempty"`
}

type instanceResources struct {
	Limits   corev1.ResourceList `json:"limits,omitempty"`
	Requests corev1.ResourceList `json:"requests,omitempty"`
}

// Convert converts the v1 MonitoringConfigs in configs, of any namespace,
// that at least one of dbs uses to MonitoringDestinations of the pmm class,
// and the monitoring of each of dbs that names a MonitoringConfig to the
// spec.monitoring of its Instance. A MonitoringConfig no database uses isn't
// converted: a Dropped note says so.
//
// A database that names a MonitoringConfig configs lacks is an error, and
// so is a MonitoringConfig of a type other than pmm, one v2 would refuse,
// such as one whose URL has a path, and a class without the
// ServiceAccountToken mode. The errors of every object are returned
// together.
func Convert(configs []*unstructured.Unstructured, dbs []*inventory.Database, opts Options) (*Result, error) {
	className, err := resolveClassName(opts)
	if err != nil {
		return nil, err
	}

	sortedDBs := sortDatabases(dbs)
	byKey, used, errs := usedConfigs(configs, sortedDBs)
	out := &Result{
		Destinations: []monitoringv1alpha1.MonitoringDestination{},
		TokenCopies:  []TokenCopy{},
		Instances:    make(map[string]*corev1alpha1.InstanceMonitoringSpec),
	}
	n := &notes{}
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		c := byKey[key]
		object := "MonitoringConfig " + key
		if !used[key] {
			n.dropf(object, "", "no database uses it, so it is not carried over")
			continue
		}
		d, err := convertConfig(c, className, opts.Class, object, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", object, err))
			used[key] = false
			continue
		}
		out.Destinations = append(out.Destinations, *d)
		out.TokenCopies = append(out.TokenCopies, tokenCopy(c, d, className))
	}
	errs = append(errs, checkTokenCopies(out.TokenCopies)...)

	for _, db := range sortedDBs {
		if db.MonitoringConfigName == "" || !used[db.Namespace+"/"+db.MonitoringConfigName] {
			continue
		}
		spec, err := convertInstance(db, opts.Class, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("DatabaseCluster %s: %w", db.Key(), err))
			continue
		}
		out.Instances[db.Key()] = spec
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out.Dropped, out.Changed = n.dropped, n.changed
	return out, nil
}

// usedConfigs indexes configs by namespace/name, and says which of them
// dbs use. It returns an error for each object of configs that isn't a v1
// MonitoringConfig, and for each database that names a MonitoringConfig
// configs lacks.
func usedConfigs(configs []*unstructured.Unstructured, dbs []*inventory.Database) (map[string]*unstructured.Unstructured, map[string]bool, []error) {
	var errs []error
	byKey := make(map[string]*unstructured.Unstructured, len(configs))
	for _, c := range configs {
		if gvk := c.GroupVersionKind(); gvk != V1MonitoringConfigGVK() {
			errs = append(errs, fmt.Errorf("%s/%s: not a v1 MonitoringConfig but %s", c.GetNamespace(), c.GetName(), gvk))
			continue
		}
		byKey[c.GetNamespace()+"/"+c.GetName()] = c
	}
	used := make(map[string]bool)
	for _, db := range dbs {
		if db.MonitoringConfigName == "" {
			continue
		}
		key := db.Namespace + "/" + db.MonitoringConfigName
		if _, ok := byKey[key]; !ok {
			errs = append(errs, fmt.Errorf("DatabaseCluster %s: spec.monitoring.monitoringConfigName names the MonitoringConfig %s, which doesn't exist",
				db.Key(), key,
			))
			continue
		}
		used[key] = true
	}
	return byKey, used, errs
}

// sortDatabases returns a copy of dbs sorted by namespace and name.
func sortDatabases(dbs []*inventory.Database) []*inventory.Database {
	sorted := slices.Clone(dbs)
	slices.SortFunc(sorted, func(a, b *inventory.Database) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return sorted
}

// tokenCopy returns the copy of the token of the v1 MonitoringConfig c to
// the Secret d, its conversion, references.
func tokenCopy(c *unstructured.Unstructured, d *monitoringv1alpha1.MonitoringDestination, className string) TokenCopy {
	source, _, _ := unstructured.NestedString(c.Object, "spec", "credentialsSecretName")
	return TokenCopy{
		Namespace: d.Namespace,
		Source:    source,
		SourceKey: SourceKey,
		Target:    d.Spec.Authentication.CredentialsSecretRef.Name,
		TargetKey: TargetKey,
		Labels: map[string]string{
			pkgcommon.OpenEverestMonitoringClassLabel: className,
			pkgcommon.OpenEverestDefinitionLabel:      AuthModeServiceAccountToken,
			pkgcommon.OpenEverestManagedLabel:         "true",
		},
	}
}

// Drop returns what the migration drops of the monitoring of dbs when no
// monitoring-pmm release qualifies and the user goes ahead without one: a
// note for each database that names a MonitoringConfig, sorted by
// namespace and name, which says how to add the monitoring back.
func Drop(dbs []*inventory.Database) []Note {
	return drop(dbs, "no monitoring-pmm release qualifies")
}

// DropPMM2 returns what the migration drops of the monitoring of dbs,
// monitored by a PMM 2 server, when the user goes ahead without it: v2
// supports PMM 3 only.
func DropPMM2(dbs []*inventory.Database) []Note {
	return drop(dbs, "the MonitoringConfig is of a PMM 2 server, and v2 supports PMM 3 only")
}

func drop(dbs []*inventory.Database, why string) []Note {
	var out []Note
	for _, db := range sortDatabases(dbs) {
		if db.MonitoringConfigName == "" {
			continue
		}
		out = append(out, Note{
			Object: "DatabaseCluster " + db.Key(),
			Field:  "spec.monitoring.monitoringConfigName",
			Message: fmt.Sprintf("%s, so the database is migrated without monitoring and stops sending metrics to the PMM server of the MonitoringConfig %s;"+
				" to add it back, install monitoring-pmm, create a MonitoringDestination of the %s class in the namespace %s, and add it to the Instance's spec.monitoring.destinations",
				why, db.MonitoringConfigName, DefaultClassName, db.Namespace,
			),
		})
	}
	return out
}

// resolveClassName returns the name of the pmm class.
func resolveClassName(opts Options) (string, error) {
	if opts.Class == nil {
		return cmp.Or(opts.ClassName, DefaultClassName), nil
	}
	if opts.ClassName != "" && opts.ClassName != opts.Class.Name {
		return "", fmt.Errorf("the class name %q isn't that of the MonitoringClass given, %q", opts.ClassName, opts.Class.Name)
	}
	if err := checkClass(opts.Class); err != nil {
		return "", err
	}
	return opts.Class.Name, nil
}

// convertConfig converts one v1 MonitoringConfig and checks the result.
func convertConfig(obj *unstructured.Unstructured, className string, class *monitoringv1alpha1.MonitoringClass, object string, n *notes) (*monitoringv1alpha1.MonitoringDestination, error) {
	var v1 v1MonitoringConfig
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.UnstructuredContent(), &v1); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	spec := v1.Spec
	if spec.Type != v1TypePMM {
		return nil, fmt.Errorf("unknown monitoring type %q: v2 converts only %s", spec.Type, v1TypePMM)
	}
	if spec.CredentialsSecretName == "" {
		return nil, errors.New("no spec.credentialsSecretName")
	}
	if spec.PMM.URL == "" {
		return nil, errors.New("no spec.pmm.url")
	}
	if !urlPattern.MatchString(spec.PMM.URL) {
		return nil, fmt.Errorf("spec.pmm.url %q isn't the base URL of a PMM server, http(s)://host[:port] without a path, a query or user information, which the pmm class requires", spec.PMM.URL)
	}
	if msgs := validation.IsDNS1123Label(obj.GetName()); len(msgs) > 0 {
		return nil, fmt.Errorf("the name, which the v2 MonitoringDestination and the entries of the Instances' spec.monitoring.destinations take, isn't valid there: %s", strings.Join(msgs, "; "))
	}

	raw, err := json.Marshal(map[string]string{"url": spec.PMM.URL})
	if err != nil {
		return nil, err
	}
	target := TokenSecretName(obj.GetName())
	d := &monitoringv1alpha1.MonitoringDestination{
		TypeMeta: metav1.TypeMeta{APIVersion: monitoringv1alpha1.GroupVersion.String(), Kind: "MonitoringDestination"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: obj.GetNamespace(),
			Name:      obj.GetName(),
		},
		Spec: monitoringv1alpha1.MonitoringDestinationSpec{
			ClassRef: common.ObjectRef{Name: className},
			Authentication: common.Authentication{
				Mode:                 AuthModeServiceAccountToken,
				CredentialsSecretRef: &common.SecretRef{Name: target},
			},
			TLS:        destinationTLS(spec.VerifyTLS, spec.PMM.URL, object, n),
			Parameters: &runtime.RawExtension{Raw: raw},
		},
	}

	n.changef(object, "spec.credentialsSecretName",
		"the PMM token is copied from the key %s of the Secret %s to the key %s of a new Secret %s, which the v2 MonitoringDestination references; %s stays as it is",
		SourceKey, spec.CredentialsSecretName, TargetKey, target, spec.CredentialsSecretName,
	)
	if spec.PMM.Image != "" {
		n.dropf(object, "spec.pmm.image", "v2 runs the pmm-client image of the MonitoringClass %s, %s, not %q",
			className, agentImage(class), spec.PMM.Image,
		)
	}
	if len(spec.AllowedNamespaces) > 0 {
		n.dropf(object, "spec.allowedNamespaces", "deprecated in v1 and ignored since; a v2 MonitoringDestination serves its own namespace only")
	}

	if err := checkDestination(d, class); err != nil {
		return nil, err
	}
	return d, nil
}

// agentImage describes the pmm-client image class runs.
func agentImage(class *monitoringv1alpha1.MonitoringClass) string {
	if class == nil || class.Spec.ProviderManaged == nil {
		return "its spec.providerManaged.agentImage"
	}
	return class.Spec.ProviderManaged.AgentImage
}

// destinationTLS returns the spec.tls of a destination: v1 verifies the
// PMM server's certificate unless verifyTLS is false. An http:// URL has no
// certificate.
func destinationTLS(verifyTLS *bool, url, object string, n *notes) *common.TLSConfig {
	if verifyTLS == nil || *verifyTLS {
		return nil
	}
	if strings.HasPrefix(url, "http://") {
		n.dropf(object, "spec.verifyTLS", "the URL %s is plain HTTP, so there is no certificate to verify or skip", url)
		return nil
	}
	n.changef(object, "spec.verifyTLS",
		"v1 doesn't verify the PMM server's certificate, so neither does the v2 MonitoringDestination: spec.tls.insecureSkipVerify is true",
	)
	return &common.TLSConfig{InsecureSkipVerify: true}
}

// checkTokenCopies returns an error for each token Secret that has the name
// of a v1 credentials Secret another copy reads, or of its own source:
// creating it would overwrite that Secret.
func checkTokenCopies(copies []TokenCopy) []error {
	sources := make(map[string]bool, len(copies))
	for _, c := range copies {
		sources[c.Namespace+"/"+c.Source] = true
	}
	var errs []error
	for _, c := range copies {
		if sources[c.Namespace+"/"+c.Target] {
			errs = append(errs, fmt.Errorf("MonitoringConfig %s/%s: its PMM token would be copied to the Secret %s, which is the credentials Secret of a v1 MonitoringConfig",
				c.Namespace, strings.TrimSuffix(c.Target, tokenSecretSuffix), c.Target,
			))
		}
	}
	return errs
}

// convertInstance converts the monitoring of db, which names a
// MonitoringConfig that converted, and checks the result.
func convertInstance(db *inventory.Database, class *monitoringv1alpha1.MonitoringClass, n *notes) (*corev1alpha1.InstanceMonitoringSpec, error) {
	entry := corev1alpha1.InstanceMonitoringDestination{
		Name:           db.MonitoringConfigName,
		DestinationRef: common.MonitoringDestinationRef{Name: db.MonitoringConfigName},
	}
	if db.Object != nil {
		params, err := instanceParams(db.Object, "DatabaseCluster "+db.Key(), n)
		if err != nil {
			return nil, err
		}
		entry.Parameters = params
	}
	spec := &corev1alpha1.InstanceMonitoringSpec{Destinations: []corev1alpha1.InstanceMonitoringDestination{entry}}
	if err := checkInstanceMonitoring(spec, class); err != nil {
		return nil, err
	}
	return spec, nil
}

// instanceParams returns the parameters of the Instance entry of dc, the
// PMM client resources v1 sets in spec.monitoring.resources; nil when it
// sets none.
func instanceParams(dc *unstructured.Unstructured, object string, n *notes) (*runtime.RawExtension, error) {
	var v1 v1Monitoring
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(dc.UnstructuredContent(), &v1); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	res := v1.Spec.Monitoring.Resources
	if len(res.Claims) > 0 {
		n.dropf(object, "spec.monitoring.resources.claims", "the pmm class sets no resource claims on the pmm-client container")
	}
	if len(res.Limits) == 0 && len(res.Requests) == 0 {
		return nil, nil //nolint:nilnil // no parameters
	}
	raw, err := json.Marshal(instanceParameters{Resources: &instanceResources{Limits: res.Limits, Requests: res.Requests}})
	if err != nil {
		return nil, err
	}
	return &runtime.RawExtension{Raw: raw}, nil
}
