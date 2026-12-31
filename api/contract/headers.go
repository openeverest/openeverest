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

import (
	"net/textproto"
	"strings"
)

// The HTTP headers of the OpenEverest API, between the server, its clients
// and plugin backends. Header names are case-insensitive; Go's net/http
// writes them in canonical form, such as Openeverest-Delegated-Token.
const (
	// DelegatedTokenHeader carries, on every request the plugin proxy
	// forwards to a plugin backend for an authenticated user, the delegated
	// user token the proxy mints for that request (spec 003 §10.2). The
	// backend calls the API with it, as a bearer token, to act for the user.
	// The proxy drops any value the caller sent, under this name or any
	// other reserved one (IsReservedHeader), so a backend can trust it.
	DelegatedTokenHeader = "OpenEverest-Delegated-Token"

	// AuthzRevisionHeader carries the caller's authorization revision on
	// every authenticated response, errors included (spec 013 §4.10): an
	// opaque value that changes when, and only when, the caller's effective
	// access changes. Plugin backends cannot send it: the proxy drops it, and
	// every other reserved header, from their responses.
	AuthzRevisionHeader = "OpenEverest-Authz-Revision"

	// ClientPrecheckHeader is an advisory request header a client sends on
	// a write to say what the access review it asked first answered:
	// allowed, conditional, none (it asked none) or error (the review
	// failed). The server only counts it in its metrics.
	ClientPrecheckHeader = "OpenEverest-Client-Precheck"
)

// IsReservedHeader reports whether the header name is reserved to core: it
// starts, case-insensitively, with OpenEverest-, X-OpenEverest-, Everest- or
// X-Everest-, the OpenEverest names and the Everest names of earlier
// releases, which a plugin backend built for them may still read. The plugin
// proxy deletes every reserved header from the requests it forwards before
// it sets DelegatedTokenHeader, so a caller cannot forge a header a backend
// trusts, under its current name or a former one, and from the responses of
// plugin backends, so a backend cannot send clients a header the server
// owns, such as AuthzRevisionHeader.
func IsReservedHeader(name string) bool {
	canonical := textproto.CanonicalMIMEHeaderKey(name)
	for _, prefix := range []string{"Openeverest-", "X-Openeverest-", "Everest-", "X-Everest-"} {
		if strings.HasPrefix(canonical, prefix) {
			return true
		}
	}
	return false
}
