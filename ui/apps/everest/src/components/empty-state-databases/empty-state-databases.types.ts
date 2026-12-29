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

export type EmptyStateDatabasesProps = {
  // Defaults to `false`: RBAC decisions must be made by the caller (which owns
  // the permission hook) — never assumed by this presentation component.
  // Rendering create affordances without a positive grant would leak actions
  // to users who cannot perform them.
  hasCreatePermission?: boolean;
  // Whether the providers list holds every installed provider, so an empty
  // one means that none is installed. Defaults to `false`: without it, an
  // empty list may only hide the providers the user may not read.
  providersListComplete?: boolean;
};
