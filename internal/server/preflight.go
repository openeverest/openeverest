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

package server

import (
	"bytes"
	"net/http"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v4"
	middleware "github.com/oapi-codegen/echo-middleware"

	"github.com/openeverest/openeverest/v2/internal/kubernetes"
	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/internal/server/handlers"
)

// An authorization dry run (dryRun=Authorization, openeverest#3818) asks
// whether a write would be authorized without the rest of the write:
//
//  1. requestValidator checks the request against the API spec with
//     `required` relaxed, so a form can send a partial body, and marks it;
//  2. the dryRun middleware rejects it where the operation doesn't declare
//     dryRun or other values come with it;
//  3. the RBAC handler authorizes the write as it would any other;
//  4. the preflight handler, right after it, returns nothing instead of
//     passing the write on;
//  5. answerAuthorized answers a write that got through 204 No Content.
//
// The mark is set by the validator that relaxed the request, so a request
// validated without `required` can only end at the preflight handler.

// authorizationDryRunRequested reports whether r asks for an authorization
// dry run.
func authorizationDryRunRequested(r *http.Request) bool {
	return slices.Contains(r.URL.Query()["dryRun"], string(api.DryRunAuthorization))
}

// withAuthorizationDryRun marks ctx for an authorization dry run. It also
// marks the Kubernetes writes as dry runs: none should be reached, and none
// would persist if one were.
func withAuthorizationDryRun(c echo.Context) {
	ctx := handlers.WithAuthorizationDryRun(kubernetes.WithDryRun(c.Request().Context()))
	c.SetRequest(c.Request().WithContext(ctx))
}

// requestValidator checks every request against the API spec, and sets the
// schema defaults of omitted parameters on the request. An authorization dry
// run is checked with `required` relaxed and marked, so the handler chain
// stops it once it is authorized.
func requestValidator(swagger *openapi3.T) echo.MiddlewareFunc {
	options := func() *middleware.Options {
		return &middleware.Options{
			SilenceServersWarning: true,
			ErrorHandler:          validationErrorHandler,
			// This field is required if a security scheme is specified.
			// However, the actual authentication is handled by the JWT middleware, so we can use a noop function here.
			Options: openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
	}
	strict := middleware.OapiRequestValidatorWithOptions(swagger, options())
	relaxed := middleware.OapiRequestValidatorWithOptions(relaxRequired(swagger), options())

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		validateStrictly := strict(next)
		validateRelaxed := relaxed(func(c echo.Context) error {
			withAuthorizationDryRun(c)
			return next(c)
		})
		return func(c echo.Context) error {
			if authorizationDryRunRequested(c.Request()) {
				return validateRelaxed(c)
			}
			return validateStrictly(c)
		}
	}
}

// relaxRequired returns a copy of swagger whose request bodies require no
// property. Types, formats, enums and every other constraint are kept.
// swagger is not changed: the copy shares everything but the request
// bodies' schemas, which it copies.
func relaxRequired(swagger *openapi3.T) *openapi3.T {
	relaxed := *swagger
	relaxed.Paths = openapi3.NewPaths()
	relaxed.Paths.Extensions = swagger.Paths.Extensions
	copies := make(map[*openapi3.Schema]*openapi3.Schema)
	for path, item := range swagger.Paths.Map() {
		itemCopy := *item
		for method, op := range item.Operations() {
			if op.RequestBody == nil || op.RequestBody.Value == nil {
				continue
			}
			body := *op.RequestBody.Value
			body.Content = make(openapi3.Content, len(op.RequestBody.Value.Content))
			for mediaType, content := range op.RequestBody.Value.Content {
				contentCopy := *content
				contentCopy.Schema = relaxSchemaRef(content.Schema, copies)
				body.Content[mediaType] = &contentCopy
			}
			opCopy := *op
			opCopy.RequestBody = &openapi3.RequestBodyRef{Ref: op.RequestBody.Ref, Value: &body}
			itemCopy.SetOperation(method, &opCopy)
		}
		relaxed.Paths.Set(path, &itemCopy)
	}
	return &relaxed
}

// relaxSchemaRef returns ref with a copy of its schema that requires no
// property, nor do the schemas it is made of. copies holds the copies made
// so far, so a recursive schema is copied once.
func relaxSchemaRef(ref *openapi3.SchemaRef, copies map[*openapi3.Schema]*openapi3.Schema) *openapi3.SchemaRef {
	if ref == nil || ref.Value == nil {
		return ref
	}
	return &openapi3.SchemaRef{Ref: ref.Ref, Value: relaxSchema(ref.Value, copies)}
}

func relaxSchema(schema *openapi3.Schema, copies map[*openapi3.Schema]*openapi3.Schema) *openapi3.Schema {
	if relaxed, ok := copies[schema]; ok {
		return relaxed
	}
	relaxed := *schema
	copies[schema] = &relaxed
	relaxed.Required = nil
	if schema.Properties != nil {
		relaxed.Properties = make(openapi3.Schemas, len(schema.Properties))
		for name, property := range schema.Properties {
			relaxed.Properties[name] = relaxSchemaRef(property, copies)
		}
	}
	relaxed.Items = relaxSchemaRef(schema.Items, copies)
	relaxed.AdditionalProperties.Schema = relaxSchemaRef(schema.AdditionalProperties.Schema, copies)
	relaxed.Not = relaxSchemaRef(schema.Not, copies)
	relaxed.AllOf = relaxSchemaRefs(schema.AllOf, copies)
	relaxed.AnyOf = relaxSchemaRefs(schema.AnyOf, copies)
	relaxed.OneOf = relaxSchemaRefs(schema.OneOf, copies)
	return &relaxed
}

func relaxSchemaRefs(refs openapi3.SchemaRefs, copies map[*openapi3.Schema]*openapi3.Schema) openapi3.SchemaRefs {
	if refs == nil {
		return nil
	}
	relaxed := make(openapi3.SchemaRefs, 0, len(refs))
	for _, ref := range refs {
		relaxed = append(relaxed, relaxSchemaRef(ref, copies))
	}
	return relaxed
}

// answerAuthorized runs an authorization dry run and answers it 204 No
// Content if the write would be authorized: the preflight handler returns
// no object, and the operation's own success answer, a 201 with a null body
// for a create, would claim a write that didn't happen. Any other answer,
// such as a 403, is passed on as the handler gave it.
func answerAuthorized(c echo.Context, next echo.HandlerFunc) error {
	res := c.Response()
	buffered := &bufferedResponse{header: res.Header()}
	inner := echo.NewResponse(buffered, c.Echo())
	c.SetResponse(inner)
	err := next(c)
	c.SetResponse(res)
	if err != nil || !inner.Committed {
		return err
	}
	if inner.Status >= http.StatusOK && inner.Status < http.StatusMultipleChoices {
		res.Header().Del(echo.HeaderContentType)
		return c.NoContent(http.StatusNoContent)
	}
	res.WriteHeader(inner.Status)
	_, err = res.Write(buffered.body.Bytes())
	return err
}

// bufferedResponse holds a response until answerAuthorized decides what to
// send. Its headers are those of the response it stands in for.
type bufferedResponse struct {
	header http.Header
	body   bytes.Buffer
}

func (w *bufferedResponse) Header() http.Header {
	return w.header
}

// WriteHeader does nothing: the echo.Response writing to w keeps the status.
func (w *bufferedResponse) WriteHeader(int) {}

func (w *bufferedResponse) Write(b []byte) (int, error) {
	return w.body.Write(b)
}
