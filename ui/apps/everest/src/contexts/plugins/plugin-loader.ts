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

import React from 'react';
import type {
  Extension,
  PluginApi,
  PluginRegisterFn,
} from '@openeverest/plugin-sdk';
import { api } from 'api/api';
import { getAuthToken } from 'api/session-token';
import { satisfiesHostVersion, satisfiesUiContract } from './plugin-version';
import type {
  PluginDescriptor,
  PluginRegistration,
} from './plugins.context.types';

const UI_CONTRACT_VERSION = React.version.split('.')[0];

const getHostVersion = (): string =>
  document
    .querySelector("meta[name='everest-version']")
    ?.getAttribute('content') || 'dev';

const getCspNonce = (): string =>
  document.querySelector("meta[name='csp-nonce']")?.getAttribute('content') ||
  '';

const createPluginApi = (
  clusterName: string,
  pluginName: string,
  allowedTypes?: Set<string>
): { api: PluginApi; registration: PluginRegistration } => {
  const registration: PluginRegistration = { name: pluginName, extensions: [] };

  return {
    registration,
    api: {
      React,
      registerExtension(extension: Extension) {
        if (allowedTypes && !allowedTypes.has(extension.type)) {
          return;
        }
        registration.extensions.push(extension);
      },
      fetch(path: string, init?: RequestInit): Promise<Response> {
        const headers = new Headers(init?.headers);
        const token = getAuthToken();
        if (token) {
          headers.set('Authorization', `Bearer ${token}`);
        }
        const url = `/v1/clusters/${clusterName}/plugins/${pluginName}${path}`;
        return window.fetch(url, { ...init, headers });
      },
      basePath: `/v1/clusters/${clusterName}/plugins/${pluginName}`,
      cssNonce: getCspNonce(),
      hostVersion: getHostVersion(),
      uiContractVersion: UI_CONTRACT_VERSION,
    },
  };
};

export const loadPluginDescriptors = async (
  clusterName: string
): Promise<PluginDescriptor[]> => {
  const { data } = await api.get<PluginDescriptor[]>(
    `/clusters/${clusterName}/plugins`,
    { disableNotifications: true }
  );
  return data;
};

export const loadPluginRegistration = async (
  clusterName: string,
  descriptor: PluginDescriptor
): Promise<PluginRegistration | undefined> => {
  if (
    !satisfiesUiContract(React.version, descriptor.compatibleUiContractVersions)
  ) {
    // eslint-disable-next-line no-console
    console.error(
      `[plugins] Skipping "${descriptor.name}": needs UI contract (React) ${descriptor.compatibleUiContractVersions}, host is React ${UI_CONTRACT_VERSION}.`
    );
    return undefined;
  }
  if (
    !satisfiesHostVersion(getHostVersion(), descriptor.compatibleHostVersions)
  ) {
    // eslint-disable-next-line no-console
    console.error(
      `[plugins] Skipping "${descriptor.name}": requires host ${descriptor.compatibleHostVersions}, host is ${getHostVersion()}.`
    );
    return undefined;
  }

  const module = await import(/* @vite-ignore */ descriptor.bundleUrl);
  const registerFn: PluginRegisterFn = module.default || module.register;
  if (typeof registerFn !== 'function') {
    // eslint-disable-next-line no-console
    console.error(
      `[plugins] Plugin "${descriptor.name}" does not export a register function.`
    );
    return undefined;
  }

  const allowedTypes = descriptor.extensionPoints?.length
    ? new Set(descriptor.extensionPoints.map((extension) => extension.type))
    : undefined;
  const { api: pluginApi, registration } = createPluginApi(
    clusterName,
    descriptor.name,
    allowedTypes
  );
  registerFn(pluginApi);

  if (descriptor.extensionPoints?.length) {
    for (const extension of registration.extensions) {
      if (extension.type === 'sidebarItem' && !extension.icon) {
        const descriptorExtension = descriptor.extensionPoints.find(
          (candidate) =>
            candidate.type === 'sidebarItem' &&
            candidate.label === extension.label
        );
        if (descriptorExtension?.icon) {
          extension.icon = descriptorExtension.icon;
        }
      }
    }
  }

  return registration;
};
