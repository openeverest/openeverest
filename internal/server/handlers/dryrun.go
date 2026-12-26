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

package handlers

import "context"

type authorizationDryRunKey struct{}

// WithAuthorizationDryRun returns a copy of ctx for a request with
// dryRun=Authorization: the handler chain authorizes its write and stops
// before the write runs (see the preflight handler).
func WithAuthorizationDryRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, authorizationDryRunKey{}, true)
}

// IsAuthorizationDryRun reports whether ctx was returned by
// WithAuthorizationDryRun.
func IsAuthorizationDryRun(ctx context.Context) bool {
	dryRun, _ := ctx.Value(authorizationDryRunKey{}).(bool)
	return dryRun
}
