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

import {test, expect} from '@fixtures'
import {EVEREST_CI_NAMESPACE, TIMEOUTS} from '@root/constants';
import {checkError} from '@tests/utils/api';

const PRESET_NAME = 'test-preset';
const INSTANCE_NAME = 'test-instance-patch';
const CLUSTER_NAME = 'main';
const MERGE_PATCH = 'application/merge-patch+json';

const instanceURL = `/v1/clusters/${CLUSTER_NAME}/namespaces/${EVEREST_CI_NAMESPACE}/instances/${INSTANCE_NAME}`;

test.describe('Instance PATCH', () => {
  // Serial, not parallel: the suite runs fullyParallel with 5 workers, so a
  // parallel describe would run beforeAll once per worker and race five
  // creates of the same instance. These tests also share one instance's
  // replicas, so they have to run in order.
  test.describe.configure({mode: 'serial', timeout: TIMEOUTS.OneMinute});

  test.beforeAll(async ({request}) => {
    const presetResponse = await request.get(
      `/v1/clusters/${CLUSTER_NAME}/cluster-instance-presets/${PRESET_NAME}`
    );
    await checkError(presetResponse);
    const preset = await presetResponse.json();

    const response = await request.post(
      `/v1/clusters/${CLUSTER_NAME}/namespaces/${EVEREST_CI_NAMESPACE}/instances`,
      {data: {metadata: {name: INSTANCE_NAME}, spec: preset.spec}}
    );
    await checkError(response);
  });

  test.afterAll(async ({request}) => {
    await request.delete(instanceURL);
  });

  test('applies a merge patch and leaves the rest alone', async ({request}) => {
    const before = await request.get(instanceURL);
    await checkError(before);
    const original = await before.json();

    const response = await request.patch(instanceURL, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {spec: {components: {engine: {replicas: 3}}}},
    });

    await checkError(response);
    const patched = await response.json();
    expect(patched.spec.components.engine.replicas).toBe(3);
    // Members the patch did not name keep their stored value.
    expect(patched.spec.version).toBe(original.spec.version);
    expect(patched.spec.providerRef.name).toBe(original.spec.providerRef.name);
  });

  test('a misspelt path is rejected rather than silently ignored', async ({request}) => {
    const response = await request.patch(instanceURL, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {spec: {replicaz: 3}},
    });

    // Without fieldValidation=Strict the API server prunes the unknown member
    // and answers 200 having changed nothing.
    expect(response.status()).toBe(422);
    expect(await response.text()).toContain('spec.replicaz');

    const body = await response.json();
    expect(body.reason).toBe('Invalid');
    expect(body.causes).toEqual(
      expect.arrayContaining([expect.objectContaining({message: expect.stringContaining('spec.replicaz')})]),
    );

    const after = await request.get(instanceURL);
    await checkError(after);
    expect((await after.json()).spec.replicaz).toBeUndefined();
  });

  test('an undeclared Content-Type is rejected with 415', async ({request}) => {
    const response = await request.patch(instanceURL, {
      headers: {'Content-Type': 'application/json'},
      data: {spec: {components: {engine: {replicas: 4}}}},
    });

    // The 415 mapping matches on a kin-openapi message that library keeps
    // unexported, so nothing fails at compile time if they reword it.
    expect(response.status()).toBe(415);
  });

  test('a stale resourceVersion fails the precondition with 409', async ({request}) => {
    const before = await request.get(instanceURL);
    await checkError(before);
    const staleVersion = (await before.json()).metadata.resourceVersion;

    const first = await request.patch(instanceURL, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {metadata: {resourceVersion: staleVersion}, spec: {components: {engine: {replicas: 5}}}},
    });
    await checkError(first);

    const second = await request.patch(instanceURL, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {metadata: {resourceVersion: staleVersion}, spec: {components: {engine: {replicas: 6}}}},
    });

    expect(second.status()).toBe(409);

    const after = await request.get(instanceURL);
    await checkError(after);
    expect((await after.json()).spec.components.engine.replicas).toBe(5);
  });

  test('concurrent patches without a resourceVersion all succeed', async ({request}) => {
    // Each patch is pinned to the version its RBAC check read; a patch that
    // names no version is unconditional, so losing that pin to another
    // writer must be retried rather than answered with 409. Four writers
    // cause each other at most three conflicts, which leaves one of the
    // server's five attempts for a status write landing in between.
    const writers = [0, 1, 2, 3];
    const responses = await Promise.all(writers.map((i) => request.patch(instanceURL, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {metadata: {annotations: {[`api-tests.example.com/writer-${i}`]: 'set'}}},
    })));
    for (const response of responses) {
      expect(response.status(), await response.text()).toBe(200);
    }

    const after = await request.get(instanceURL);
    await checkError(after);
    const annotations = (await after.json()).metadata.annotations;
    for (const i of writers) {
      expect(annotations[`api-tests.example.com/writer-${i}`]).toBe('set');
    }
  });

  test('a member the caller may not set is rejected', async ({request}) => {
    for (const patch of [
      {status: {}},
      {metadata: {finalizers: []}},
      {metadata: {annotations: null}},
      {metadata: {annotations: {'openeverest.io/last-actor-id': 'someone-else'}}},
    ]) {
      const response = await request.patch(instanceURL, {
        headers: {'Content-Type': MERGE_PATCH},
        data: patch,
      });
      expect(response.status(), `patch ${JSON.stringify(patch)}`).toBe(400);
    }
  });

  test('a dry-run patch answers with the result and stores nothing', async ({request}) => {
    const before = await request.get(instanceURL);
    await checkError(before);
    const replicas = (await before.json()).spec.components.engine.replicas;

    const response = await request.patch(`${instanceURL}?dryRun=All`, {
      headers: {'Content-Type': MERGE_PATCH},
      data: {spec: {components: {engine: {replicas: replicas + 2}}}},
    });

    await checkError(response);
    expect((await response.json()).spec.components.engine.replicas).toBe(replicas + 2);

    const after = await request.get(instanceURL);
    await checkError(after);
    expect((await after.json()).spec.components.engine.replicas).toBe(replicas);
  });

  test('a dry-run create stores nothing', async ({request}) => {
    const preset = await request.get(`/v1/clusters/${CLUSTER_NAME}/cluster-instance-presets/${PRESET_NAME}`);
    await checkError(preset);
    const name = `${INSTANCE_NAME}-dry-run`;

    const response = await request.post(
      `/v1/clusters/${CLUSTER_NAME}/namespaces/${EVEREST_CI_NAMESPACE}/instances?dryRun=All`,
      {data: {metadata: {name}, spec: (await preset.json()).spec}},
    );

    await checkError(response);
    expect((await response.json()).metadata.name).toBe(name);

    const after = await request.get(`/v1/clusters/${CLUSTER_NAME}/namespaces/${EVEREST_CI_NAMESPACE}/instances/${name}`);
    expect(after.status()).toBe(404);
  });

  test('a dry-run delete keeps the instance', async ({request}) => {
    const response = await request.delete(`${instanceURL}?dryRun=All`);
    expect(response.status()).toBe(204);

    const after = await request.get(instanceURL);
    await checkError(after);
  });

  test('a read rejects the dryRun parameter', async ({request}) => {
    const response = await request.get(`${instanceURL}?dryRun=All`);
    expect(response.status()).toBe(400);
  });

  test('an authorization dry run of a partial create answers 204 and stores nothing', async ({request}) => {
    const name = `${INSTANCE_NAME}-preflight`;
    const instances = `/v1/clusters/${CLUSTER_NAME}/namespaces/${EVEREST_CI_NAMESPACE}/instances`;

    const response = await request.post(`${instances}?dryRun=Authorization`, {data: {metadata: {name}, spec: {}}});
    expect(response.status()).toBe(204);
    expect(await response.text()).toBe('');

    // The same partial body is not a valid write.
    const strict = await request.post(`${instances}?dryRun=All`, {data: {metadata: {name}, spec: {}}});
    expect(strict.status()).toBe(400);

    const after = await request.get(`${instances}/${name}`);
    expect(after.status()).toBe(404);
  });

  test('an authorization dry run of a delete keeps the instance', async ({request}) => {
    const response = await request.delete(`${instanceURL}?dryRun=Authorization`);
    expect(response.status()).toBe(204);

    const after = await request.get(instanceURL);
    await checkError(after);
  });

  test('dryRun=All and dryRun=Authorization are not combined', async ({request}) => {
    const response = await request.delete(`${instanceURL}?dryRun=All&dryRun=Authorization`);
    expect(response.status()).toBe(400);

    const after = await request.get(instanceURL);
    await checkError(after);
  });

  test.describe('no authorization header', () => {
    test.use({
      extraHTTPHeaders: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
    });

    test('authentication comes before the dryRun check', async ({request}) => {
      const response = await request.delete(`${instanceURL}?dryRun=All`);
      expect(response.status()).toBe(401);
    });
  });
});
