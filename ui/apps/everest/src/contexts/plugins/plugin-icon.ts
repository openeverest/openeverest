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

export async function resolvePluginIcon(
  icon: string,
  clusterName: string,
  pluginName: string,
  headers: HeadersInit
): Promise<string | undefined> {
  const url = new URL(icon, window.location.origin);
  const pluginPath = `/v1/clusters/${clusterName}/plugins/${pluginName}/`;
  if (
    url.origin !== window.location.origin ||
    !url.pathname.startsWith(pluginPath)
  ) {
    return icon;
  }

  const response = await window.fetch(url.href, { headers, redirect: 'error' });
  if (!response.ok) {
    throw new Error(`Plugin icon request failed: ${response.status}`);
  }
  const blob = await response.blob();
  if (!blob.type.startsWith('image/')) {
    throw new Error('Plugin icon response is not an image');
  }
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        resolve(reader.result);
      } else {
        reject(new Error('Failed to read plugin icon'));
      }
    };
    reader.onerror = () => reject(reader.error);
    reader.onabort = () => reject(new Error('Plugin icon read was aborted'));
    reader.readAsDataURL(blob);
  });
}
