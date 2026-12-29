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
	"errors"
	"fmt"
)

// The TLS parameters of the Percona providers (spec.parameters.tls).
const (
	tlsMode                = "mode"
	tlsCertificate         = "certificateSecretName"
	tlsInternalCertificate = "internalCertificateSecretName"
	tlsRootCA              = "rootCASecretName"
	tlsIssuer              = "issuer"
	tlsAdditionalNames     = "additionalNames"

	tlsModeDisabled = "disabled"
	tlsModeRequire  = "requireTLS"
)

// holdsUsers describes the Secret with the database users' credentials.
const holdsUsers = "the database users' credentials"

// usersSecretName is the Secret the MongoDB and PXC providers keep the
// database users' credentials in.
func usersSecretName(instance string) string {
	return "everest-secrets-" + instance
}

// issuerOf reads a cert-manager issuer reference, nil without a name.
func issuerOf(ref map[string]any) map[string]any {
	name := str(ref, "name")
	if name == "" {
		return nil
	}
	issuer := map[string]any{"name": name}
	if kind := str(ref, "kind"); kind != "" {
		issuer["kind"] = kind
	}
	if group := str(ref, "group"); group != "" {
		issuer["group"] = group
	}
	return issuer
}

// setTLS sets the Instance's TLS parameters, refusing the combinations the
// three providers reject.
func (c *converter) setTLS(tls map[string]any) error {
	certificates := tls[tlsCertificate] != nil || tls[tlsInternalCertificate] != nil || tls[tlsRootCA] != nil
	switch {
	case tls[tlsMode] == tlsModeDisabled && (certificates || tls[tlsIssuer] != nil):
		return errors.New("TLS is disabled, yet the custom resource names certificates or an issuer, which the provider refuses together")
	case tls[tlsInternalCertificate] != nil && tls[tlsCertificate] == nil:
		return fmt.Errorf("the custom resource names the internal certificate Secret %s without a certificate Secret, which the provider requires with it",
			tls[tlsInternalCertificate],
		)
	case tls[tlsCertificate] != nil && tls[tlsIssuer] != nil:
		return errors.New("the custom resource names both a certificate Secret and an issuer, which the provider refuses together")
	}
	if len(tls) > 0 {
		c.instanceParams["tls"] = tls
	}
	return nil
}
