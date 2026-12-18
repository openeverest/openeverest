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

export const Messages = {
  title: 'Identity and access',
  purpose:
    'OpenEverest uses this identity and these groups to evaluate your access. Share these details with your administrator when access looks wrong.',
  access: 'Access status',
  accessKnown:
    'This identity has access rules. Availability depends on the cluster, namespace and operation.',
  signIn: 'Sign-in method',
  local: 'Local account',
  sso: 'Single sign-on (SSO)',
  groups: 'Groups',
  groupSource: 'Groups come from your current sign-in session.',
  noGroups: 'No groups reported',
  technicalDetails: 'Technical details',
  subject: 'Authorization subject',
  issuer: 'Issuer',
  roles: 'Roles and sources',
  roleSource:
    'Roles explain access bindings; they are not a complete list of permissions.',
  noRoles: 'No roles reported',
  rolesUnavailable: 'Role information is currently unavailable.',
  viaUser: (name: string) => `${name} — via your account`,
  viaGroup: (name: string, group?: string) =>
    group ? `${name} — via group ${group}` : `${name} — via a group`,
  noAccessRules:
    'No access rules apply to your account. Ask your administrator to grant access.',
  accessHelp: 'Learn how to request access',
  offline:
    'You appear to be offline. Identity details will load after your connection is restored.',
  loading: 'Loading identity…',
  loadFailed: 'Your identity could not be loaded.',
  retry: 'Retry',
  recheck: 'Refresh SSO identity',
  refreshing: 'Refreshing identity…',
  reloadFailed:
    'Your identity could not be refreshed. The last successful result is shown below.',
  refreshFailed:
    'Your SSO session could not be refreshed. The identity shown is from your last check.',
};
