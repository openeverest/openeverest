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

package contract

import "strings"

// The environment variables through which clients and extensions find an
// OpenEverest API server and authenticate to it: the CLI, the MCP server,
// plugin backends and the tooling the provider-sdk scaffolds. A component
// reads the ones it needs and no other name for the same thing.
// ENVIRONMENT.md documents them.
//
// The API server's and the controller's own variables, such as PORT and
// NAMESPACE, are set only by the core chart and are not part of the
// contract.
const (
	// URLEnv is the API server's base URL, scheme included, such as
	// https://openeverest.example.com for a client outside the cluster. An
	// extension gets the in-cluster URL, such as
	// http://openeverest-server.openeverest-system.svc:8080: see LocateCore.
	URLEnv = "OPENEVEREST_URL"

	// TokenEnv is a bearer token for the API: a personal access token or a
	// JWT.
	TokenEnv = "OPENEVEREST_TOKEN"

	// TokenFileEnv is the path of a file holding a bearer token, such as a
	// mounted Secret, for a client that reads its token rather than being
	// given it.
	TokenFileEnv = "OPENEVEREST_TOKEN_FILE"

	// UsernameEnv and PasswordEnv are the credentials of a client that logs
	// in itself.
	UsernameEnv = "OPENEVEREST_USERNAME"
	PasswordEnv = "OPENEVEREST_PASSWORD"

	// NamespaceEnv is the namespace core runs in.
	NamespaceEnv = "OPENEVEREST_NAMESPACE"

	// CAFileEnv is reserved for the path of a file holding the CA bundle
	// that will verify the API server's certificate. Nothing sets or reads
	// it yet.
	CAFileEnv = "OPENEVEREST_CA_FILE"

	// ClusterNameEnv is the name of the cluster an extension reports itself
	// on.
	ClusterNameEnv = "OPENEVEREST_CLUSTER_NAME"

	// ContextEnv names the CLI context to use, in place of the current
	// context of its config file.
	ContextEnv = "OPENEVEREST_CONTEXT"

	// ConfigEnv is the path of the CLI's config file, in place of its
	// default location.
	ConfigEnv = "OPENEVEREST_CONFIG"
)

// PodNamespaceEnv is the namespace an extension runs in, which its chart sets
// from the downward API (fieldRef metadata.namespace). LocateCore takes it as
// core's namespace when NamespaceEnv is unset. It is not in the OPENEVEREST_
// vocabulary because it says nothing about OpenEverest.
const PodNamespaceEnv = "POD_NAMESPACE"

// IsReservedEnv reports whether the environment variable name is reserved:
// it starts with OPENEVEREST_SERVER_ or OPENEVEREST_CONTROLLER_. Kubernetes
// injects service-link variables named after every Service in a pod's
// namespace, such as OPENEVEREST_SERVER_SERVICE_HOST for the
// openeverest-server Service, unless the pod sets enableServiceLinks: false,
// so no OpenEverest component or extension may define a variable there.
func IsReservedEnv(name string) bool {
	return strings.HasPrefix(name, "OPENEVEREST_SERVER_") || strings.HasPrefix(name, "OPENEVEREST_CONTROLLER_")
}
