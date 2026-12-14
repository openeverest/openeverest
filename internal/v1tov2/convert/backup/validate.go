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

package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	structuraldefaulting "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	apiextensionsvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	"github.com/openeverest/openeverest/v2/config/crd/bases"
)

// The schemas the API server checks the converted objects against, and the
// s3 class core ships, compiled once.
var (
	//nolint:gochecknoglobals // compiled once, read-only after
	backupStorageSpecSchema = sync.OnceValues(func() (*schemaValidator, error) {
		return crdSchema("backup.openeverest.io_backupstorages.yaml", "spec")
	})
	//nolint:gochecknoglobals // compiled once, read-only after
	instanceBackupSchema = sync.OnceValues(func() (*schemaValidator, error) {
		return crdSchema("core.openeverest.io_instances.yaml", "spec", "backup")
	})
	//nolint:gochecknoglobals // decoded once, read-only after
	s3StorageClass = sync.OnceValues(func() (*backupv1alpha1.BackupStorageClass, error) {
		class := &backupv1alpha1.BackupStorageClass{}
		if err := yaml.UnmarshalStrict(s3class.Manifest(), class); err != nil {
			return nil, fmt.Errorf("decode the s3 BackupStorageClass: %w", err)
		}
		return class, nil
	})
)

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
