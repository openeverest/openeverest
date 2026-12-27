// everest
// Copyright (C) 2023 Percona LLC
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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/labstack/echo/v4"
	everestv1alpha1 "github.com/percona/everest-operator/api/everest/v1alpha1"
	"github.com/unrolled/secure"
	"github.com/unrolled/secure/cspbuilder"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"

	api "github.com/openeverest/openeverest/v2/internal/server/api"
	"github.com/openeverest/openeverest/v2/pkg/kubernetes"
	"github.com/openeverest/openeverest/v2/pkg/oidc"
)

// Security header values used by the securityHeaders middleware.
const (
	CSPSelf           = "'self'"
	CSPNone           = "'none'"
	PermissionsPolicy = "accelerometer=(), autoplay=(), camera=(), cross-origin-isolated=(), display-capture=(), encrypted-media=(), fullscreen=(), geolocation=(), gyroscope=(), keyboard-map=(), magnetometer=(), microphone=(), midi=(), payment=(), picture-in-picture=(), publickey-credentials-get=(), screen-wake-lock=(), sync-xhr=(self), usb=(), web-share=(), xr-spatial-tracking=(), clipboard-read=(self), clipboard-write=(self), gamepad=(), hid=(), idle-detection=(), interest-cohort=(), serial=(), unload=()"
)

// invalidContentTypeReason is what kin-openapi reports for an undeclared Content-Type.
const invalidContentTypeReason = "header Content-Type has unexpected value"

// maxAPIRequestBodyBytes caps request bodies on the OpenAPI routes before
// request validation and handlers buffer them into memory. It sits comfortably
// above Kubernetes' 1 MiB Secret / ~1.5 MiB etcd object limits.
const maxAPIRequestBodyBytes int64 = 4 << 20

// requestBodyLimit rejects requests whose declared Content-Length exceeds limit
// and wraps the body in http.MaxBytesReader so chunked or misreported bodies
// cannot exhaust server memory. Passing c.Response().Writer lets net/http
// close the connection instead of draining an oversized stream.
func requestBodyLimit(limit int64) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			if req.ContentLength > limit {
				return echo.ErrStatusRequestEntityTooLarge
			}
			if req.Body != nil && req.Body != http.NoBody {
				req.Body = http.MaxBytesReader(c.Response().Writer, req.Body, limit)
			}
			return next(c)
		}
	}
}

// validationErrorHandler re-codes an unsupported media type from 400 to 415
// and an exceeded body limit from 400 to 413.
// The OpenAPI validator reports every request body problem as 400, which leaves
// these indistinguishable from a malformed body.
func validationErrorHandler(_ echo.Context, err *echo.HTTPError) error {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err.Internal, &maxBytesErr) {
		return echo.ErrStatusRequestEntityTooLarge
	}
	var reqErr *openapi3filter.RequestError
	if errors.As(err.Internal, &reqErr) && strings.HasPrefix(reqErr.Reason, invalidContentTypeReason) {
		return &echo.HTTPError{
			Code:    http.StatusUnsupportedMediaType,
			Message: reqErr.Reason,
		}
	}
	return err
}

func (e *EverestServer) shouldAllowRequestDuringEngineUpgrade(c echo.Context) (bool, error) {
	// We allow read-only requests.
	if c.Request().Method == http.MethodGet {
		return true, nil
	}

	// List of resources that should not be modified during an upgrade.
	targetResources := []string{
		"database-clusters",
		"database-engines",
		"database-cluster-restores",
		"database-cluster-backups",
	}

	// Check the request path for the target resources.
	resourceMatch := slices.ContainsFunc(targetResources, func(targetResource string) bool {
		return strings.Contains(c.Request().URL.Path, targetResource)
	})
	if !resourceMatch {
		return true, nil
	}

	namespace := c.Param("namespace")
	if namespace == "" {
		// We cannot infer the namespace, so we will allow.
		return true, nil
	}

	// Check if there's an engine in this namespace that is upgrading the operator?
	engines, err := e.kubeConnector.ListDatabaseEngines(c.Request().Context(), ctrlclient.InNamespace(namespace))
	if err != nil {
		e.l.Error(err)
		return false, err
	}
	locked := slices.ContainsFunc(engines.Items, func(engine everestv1alpha1.DatabaseEngine) bool {
		annotations := engine.GetAnnotations()
		_, found := annotations[everestv1alpha1.DatabaseOperatorUpgradeLockAnnotation]
		return found
	})
	return !locked, nil
}

// checkOperatorUpgradeState is a middleware that checks if the operator is upgrading,
// and denies requests accordingly.
func (e *EverestServer) checkOperatorUpgradeState(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if allow, err := e.shouldAllowRequestDuringEngineUpgrade(c); err != nil {
			e.l.Error(err)
			return err
		} else if !allow {
			return c.JSON(http.StatusPreconditionFailed, api.Error{
				Message: new("Cannot perform this operation while the operator is upgrading"),
			})
		}
		return next(c)
	}
}

// kubernetesWarnings returns the warnings the Kubernetes API raises while handling a request as Warning headers.
func kubernetesWarnings(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		ctx, collector := kubernetes.WithWarningCollector(c.Request().Context())
		c.SetRequest(c.Request().WithContext(ctx))
		res := c.Response()
		res.Before(func() {
			for _, text := range collector.Warnings() {
				// A text no header can carry is left to the server log.
				if header, err := utilnet.NewWarningHeader(299, "-", text); err == nil {
					res.Header().Add("Warning", header)
				}
			}
		})
		return next(c)
	}
}

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// dryRun runs the operations whose spec declares the dryRun query parameter
// with a dry-run context, and rejects the parameter on any other operation,
// which would otherwise persist the write. dryRun=All runs the write without
// persisting it. dryRun=Authorization, which requestValidator has already
// marked, only authorizes it (see preflight.go); it can't be combined with
// All, since the two answer different questions.
func dryRun(swagger *openapi3.T, basePath string) echo.MiddlewareFunc {
	supported := make(map[string]bool)
	for path, item := range swagger.Paths.Map() {
		for method, op := range item.Operations() {
			if op.Parameters.GetByInAndName(openapi3.ParameterInQuery, "dryRun") != nil {
				supported[method+" "+basePath+pathParam.ReplaceAllString(path, ":$1")] = true
			}
		}
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !c.QueryParams().Has("dryRun") {
				return next(c)
			}
			if !supported[c.Request().Method+" "+c.Path()] {
				return c.JSON(http.StatusBadRequest, api.Error{
					Message: new("dryRun is not supported by this endpoint"),
				})
			}
			var all, authorization bool
			for _, value := range c.QueryParams()["dryRun"] {
				switch api.DryRun(value) {
				case api.DryRunAll:
					all = true
				case api.DryRunAuthorization:
					authorization = true
				default:
					return c.JSON(http.StatusBadRequest, api.Error{
						Message: new(fmt.Sprintf("unsupported dryRun value %q, only All and Authorization are supported", value)),
					})
				}
			}
			if all && authorization {
				return c.JSON(http.StatusBadRequest, api.Error{
					Message: new("the dryRun values All and Authorization can't be combined"),
				})
			}
			if authorization {
				// Marked by requestValidator already; marked again so this
				// middleware alone never lets the write through.
				withAuthorizationDryRun(c)
				return answerAuthorized(c, next)
			}
			c.SetRequest(c.Request().WithContext(kubernetes.WithDryRun(c.Request().Context())))
			return next(c)
		}
	}
}

func (e *EverestServer) securityHeaders() echo.MiddlewareFunc {
	oidcProvider := e.oidcProvider
	useTLS := e.config.TLSCertsPath != ""
	connectSrc := []string{CSPSelf}
	if oidcProvider != nil {
		issuer, _ := url.JoinPath(oidcProvider.Issuer, oidc.WellKnownPath)
		connectSrc = append(connectSrc, issuer)
		connectSrc = append(connectSrc, oidcProvider.TokenURL)
		if oidcProvider.OriginalIssuer != oidcProvider.Issuer {
			// It appears that original issuerUrl provided by user for OIDC configuration is not always
			// the same as the one fetched from the OIDC provider's .well-known/openid-configuration (Microsoft Entra case).
			// Need to add original issuerUrl provided by user, otherwise there will be issues with browser login using SSO.
			origIssuer, _ := url.JoinPath(oidcProvider.OriginalIssuer, oidc.WellKnownPath)
			connectSrc = append(connectSrc, origIssuer)
		}
	}

	cspBuilder := cspbuilder.Builder{
		Directives: map[string][]string{
			cspbuilder.DefaultSrc: {CSPSelf},
			cspbuilder.FontSrc:    {CSPSelf, "data:"},
			// The YAML editor draws its inline lint underlines as data: SVG
			// background-images (@codemirror/lint), so allow data: images.
			cspbuilder.ImgSrc: {CSPSelf, "data:"},
			// Same-origin scripts ('self') cover the app and plugin bundles;
			// $NONCE allows the inline <script type="importmap"> that maps
			// plugins' shared React/MUI specifiers to host modules.
			cspbuilder.ScriptSrc: {CSPSelf, "$NONCE"},
			cspbuilder.StyleSrc: {
				CSPSelf,
				// $NONCE will be replaced by the real nonce value
				// auto-generated by the secure middleware. This nonce will
				// be stored in the request's context and shall be embedded in
				// the index.html template.
				"$NONCE",
				// @emotion adds an extra inline style with the SHA256 hash of
				// an empty string, so we need to explicitly allow it, see:
				// https://github.com/emotion-js/emotion/issues/2996
				"'sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU='",
			},
			cspbuilder.FormAction:     {CSPSelf},
			cspbuilder.BaseURI:        {CSPSelf},
			cspbuilder.ObjectSrc:      {CSPNone},
			cspbuilder.FrameAncestors: {CSPNone},
			cspbuilder.ConnectSrc:     connectSrc,
		},
	}

	opts := secure.Options{
		ContentTypeNosniff:            true,
		CrossOriginEmbedderPolicy:     "require-corp",
		CrossOriginOpenerPolicy:       "same-origin",
		CrossOriginResourcePolicy:     "same-origin",
		FrameDeny:                     true,
		PermissionsPolicy:             PermissionsPolicy,
		ReferrerPolicy:                "no-referrer",
		XPermittedCrossDomainPolicies: "none",
	}

	if useTLS {
		opts.SSLRedirect = true
		opts.STSIncludeSubdomains = true
		opts.STSSeconds = 31536000

		cspBuilder.Directives[cspbuilder.UpgradeInsecureRequests] = []string{}
	}
	opts.ContentSecurityPolicy = cspBuilder.MustBuild()

	secureMiddleware := secure.New(opts)

	return echo.WrapMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store, max-age=0")
			secureMiddleware.Handler(next).ServeHTTP(w, r)
		})
	})
}
