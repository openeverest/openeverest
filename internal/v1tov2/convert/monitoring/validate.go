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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	structuraldefaulting "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	common "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/config/crd/bases"
)

// The schemas the API server checks the converted objects against,
// compiled once.
var (
	//nolint:gochecknoglobals // compiled once, read-only after
	destinationSpecSchema = sync.OnceValues(func() (*schemaValidator, error) {
		return crdSchema("monitoring.openeverest.io_monitoringdestinations.yaml", "spec")
	})
	//nolint:gochecknoglobals // compiled once, read-only after
	instanceMonitoringSchema = sync.OnceValues(func() (*schemaValidator, error) {
		return crdSchema("core.openeverest.io_instances.yaml", "spec", "monitoring")
	})
)

// urlPattern is the pattern of the url parameter in the destination
// parameters schema of the pmm class: the base URL of the PMM server,
// without a path, a query or user information.
var urlPattern = regexp.MustCompile(`^https?://[^/?#@]+/?$`)

// schemaValidator checks a value against part of a CRD's schema the way the
// API server checks a custom resource: defaulting, then the OpenAPI value
// validations, then the x-kubernetes-validations rules. Transition rules,
// those with oldSelf, don't apply: the objects are new.
type schemaValidator struct {
	structural *structuralschema.Structural
	openAPI    apiextensionsvalidation.SchemaValidator
	cel        *cel.Validator
}

// crdSchema compiles the schema at path within the openAPIV3Schema of the
// CRD core ships in file.
func crdSchema(file string, path ...string) (*schemaValidator, error) {
	data, err := bases.CRDs.ReadFile(file)
	if err != nil {
		return nil, err
	}
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := yaml.Unmarshal(data, crd); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(crd.Spec.Versions) != 1 || crd.Spec.Versions[0].Schema == nil || crd.Spec.Versions[0].Schema.OpenAPIV3Schema == nil {
		return nil, fmt.Errorf("%s: expected one version with a schema", file)
	}
	schema := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	for _, p := range path {
		sub, ok := schema.Properties[p]
		if !ok {
			return nil, fmt.Errorf("%s: no property %q", file, p)
		}
		schema = &sub
	}

	internal := &apiextensions.JSONSchemaProps{}
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(schema, internal, nil); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	structural, err := structuralschema.NewStructural(internal)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	openAPI, _, err := apiextensionsvalidation.NewSchemaValidator(internal)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &schemaValidator{
		structural: structural,
		openAPI:    openAPI,
		cel:        cel.NewValidator(structural, false, celconfig.PerCallLimit),
	}, nil
}

// validate checks obj, which encodes to JSON, at fldPath.
func (v *schemaValidator) validate(fldPath *field.Path, obj any) (field.ErrorList, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	// Decoded as the API server does: whole numbers become int64, which CEL
	// rules on integer fields require.
	var value any
	if err := utiljson.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	structuraldefaulting.Default(value, v.structural)
	errs := apiextensionsvalidation.ValidateCustomResource(fldPath, value, v.openAPI)
	if v.cel != nil {
		celErrs, _ := v.cel.Validate(context.Background(), fldPath, v.structural, value, nil, celconfig.RuntimeCELCostBudget)
		errs = append(errs, celErrs...)
	}
	return errs, nil
}

// checkClass checks that class has the ServiceAccountToken authentication
// mode, and that the one key the token Secret has is all it requires.
func checkClass(class *monitoringv1alpha1.MonitoringClass) error {
	mode := class.Spec.FindAuthMode(AuthModeServiceAccountToken)
	if mode == nil {
		return fmt.Errorf("the MonitoringClass %s has no authentication mode %s, the one a v1 MonitoringConfig's token converts to; it has %s",
			class.Name, AuthModeServiceAccountToken, strings.Join(class.Spec.AuthModeNames(), ", "),
		)
	}
	if mode.Credentials == nil {
		return nil
	}
	if extra := slices.DeleteFunc(slices.Clone(mode.Credentials.Required), func(k string) bool { return k == TargetKey }); len(extra) > 0 {
		return fmt.Errorf("the authentication mode %s of the MonitoringClass %s requires the keys %v besides %s, which a v1 MonitoringConfig has no value for",
			AuthModeServiceAccountToken, class.Name, extra, TargetKey,
		)
	}
	return nil
}

// checkDestination checks d the way v2 does: the MonitoringDestination
// CRD's schema and rules at admission then, with class, the class's
// destination parameters schema, which makes the destination Accepted.
// The token Secret doesn't exist yet: the class's authentication mode is
// checked once, by checkClass.
func checkDestination(d *monitoringv1alpha1.MonitoringDestination, class *monitoringv1alpha1.MonitoringClass) error {
	v, err := destinationSpecSchema()
	if err != nil {
		return err
	}
	errs, err := v.validate(field.NewPath("spec"), d.Spec)
	if err != nil {
		return err
	}
	if len(errs) > 0 {
		return fmt.Errorf("v2 would refuse the converted MonitoringDestination: %w", errs.ToAggregate())
	}
	if class == nil {
		return nil
	}
	if err := validateParameters(class.Spec.DestinationParametersSchema, d.Spec.Parameters); err != nil {
		return fmt.Errorf("v2 would not accept the converted MonitoringDestination: parameters rejected by the destinationParametersSchema of the MonitoringClass %s: %w",
			class.Name, err,
		)
	}
	return nil
}

// checkInstanceMonitoring checks spec, the spec.monitoring of an Instance,
// against the Instance CRD's schema and rules and, with class, the
// parameters of each entry against the class's instance parameters schema,
// as core does before it binds the Instance to a destination.
func checkInstanceMonitoring(spec *corev1alpha1.InstanceMonitoringSpec, class *monitoringv1alpha1.MonitoringClass) error {
	v, err := instanceMonitoringSchema()
	if err != nil {
		return err
	}
	fieldErrs, err := v.validate(field.NewPath("spec", "monitoring"), spec)
	if err != nil {
		return err
	}
	if len(fieldErrs) > 0 {
		return fmt.Errorf("v2 would refuse the converted spec.monitoring: %w", fieldErrs.ToAggregate())
	}
	if class == nil {
		return nil
	}
	var errs []error
	for _, d := range spec.Destinations {
		if err := validateParameters(class.Spec.InstanceParametersSchema, d.Parameters); err != nil {
			errs = append(errs, fmt.Errorf("v2 would not bind the Instance to the MonitoringDestination %s: parameters rejected by the instanceParametersSchema of the MonitoringClass %s: %w",
				d.DestinationRef.Name, class.Name, err,
			))
		}
	}
	return errors.Join(errs...)
}

// validateParameters validates params against schema as core does: an
// absent payload must still satisfy the schema's required properties.
func validateParameters(schema *common.ParametersSchema, params *runtime.RawExtension) error {
	if params == nil && schema != nil && schema.OpenAPIV3Schema != nil {
		params = &runtime.RawExtension{Raw: []byte("{}")}
	}
	return schema.Validate(params)
}
