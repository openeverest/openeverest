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

// Package client is a Go client of the OpenEverest HTTP API, generated from
// api/openapi with oapi-codegen. The kinds it sends and receives are the Go
// types of the api module, aliased, so an object read through it is the one
// kubectl and controllers see.
//
// This module is experimental: its generated surface, such as the names of
// request parameters and response wrappers, may change in any release
// without notice, while the types of the api module follow its contract.
package client
