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

package agent

import (
	"fmt"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const (
	servicePathPrefix = "/everest/services/"

	// UserAuthorizationHeader carries the end user's credentials to a service
	// behind the agent. The agent's own Authorization header is consumed by the
	// agent itself, so the hub sends the user's token here and the agent moves
	// it back to Authorization before calling the service.
	UserAuthorizationHeader = "X-Everest-Authorization"
)

// ServicePath returns the agent path that reaches a Service in the spoke
// cluster.
func ServicePath(namespace, name string, port int32) string {
	return fmt.Sprintf("%s%s/%s/%d", servicePathPrefix, namespace, name, port)
}

// serviceTarget splits an agent service path into the in-cluster Service URL
// and the path to request from it.
func serviceTarget(requestPath string) (*url.URL, string, bool) {
	rest, found := strings.CutPrefix(requestPath, servicePathPrefix)
	if !found {
		return nil, "", false
	}
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" {
		return nil, "", false
	}
	port, err := strconv.ParseUint(parts[2], 10, 16)
	if err != nil || port == 0 {
		return nil, "", false
	}
	upstreamPath := "/"
	if len(parts) == 4 {
		upstreamPath += parts[3]
	}
	return &url.URL{
		Scheme: "http",
		Host:   fmt.Sprintf("%s.%s.svc.cluster.local:%d", parts[1], parts[0], port),
	}, upstreamPath, true
}

func newServiceProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			target, upstreamPath, _ := serviceTarget(r.In.URL.Path)
			r.SetURL(target)
			r.Out.URL.Path = upstreamPath
			r.Out.URL.RawPath = ""
			r.Out.Header.Del("Authorization")
			if userAuth := r.In.Header.Get(UserAuthorizationHeader); userAuth != "" {
				r.Out.Header.Set("Authorization", userAuth)
			}
			r.Out.Header.Del(UserAuthorizationHeader)
			r.Out.Host = target.Host
		},
	}
}

func isServicePath(requestPath string) bool {
	if path.Clean(requestPath) != requestPath {
		return false
	}
	_, _, ok := serviceTarget(requestPath)
	return ok
}
