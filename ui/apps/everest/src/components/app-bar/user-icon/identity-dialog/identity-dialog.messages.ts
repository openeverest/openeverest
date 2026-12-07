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
  title: 'My identity',
  subject: 'Subject',
  signIn: 'Sign-in method',
  local: 'Local account',
  sso: 'Single sign-on (SSO)',
  issuer: 'Issuer',
  groups: 'Groups',
  groupSource: 'Groups come from your current sign-in session.',
  noGroups: 'No groups reported',
  roles: 'Roles and sources',
  noRoles: 'No roles reported',
  viaUser: (name: string) => `${name} — via your account`,
  viaGroup: (name: string, group?: string) =>
    group ? `${name} — via group ${group}` : `${name} — via a group`,
  rules: 'Effective rules',
  ruleHint: 'This count does not tell you which actions you can take.',
  unknown: 'Unknown',
  loading: 'Loading identity…',
  loadFailed: 'Your identity could not be loaded.',
  retry: 'Retry',
  recheck: 'Refresh SSO identity',
  refreshing: 'Refreshing identity…',
  refreshFailed:
    'Your SSO session could not be refreshed. The identity shown is from your last check.',
};
