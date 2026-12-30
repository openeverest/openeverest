// Tests of the dist-tags ui/npm-packages.mjs publishes to:
// node --test ui/npm-packages.test.mjs
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { pickDistTag } from './npm-packages.mjs';

// Publishes each version in turn to a registry that starts with tags, and
// returns the dist-tag each one went to and the tags at the end.
function replay(tags, versions) {
  const landed = versions.map((v) => {
    const tag = pickDistTag(v, tags);
    tags[tag] = v;
    return [v, tag];
  });
  return { landed, tags };
}

// A pre-release of a patch while a newer minor is in RC must not move next
// back (reported on openeverest/openeverest#4361 by shreyashsri79).
test('a release of an older line leaves next and latest alone', () => {
  const { landed, tags } = replay({ latest: '2.0.0' }, ['2.1.0-rc.1', '2.0.1-rc.1', '2.0.1', '2.1.0', '2.0.2']);
  assert.deepEqual(landed, [
    ['2.1.0-rc.1', 'next'],
    ['2.0.1-rc.1', 'next-2.0'],
    ['2.0.1', 'latest'],
    ['2.1.0', 'latest'],
    ['2.0.2', 'release-2.0'],
  ]);
  assert.deepEqual(tags, {
    latest: '2.1.0',
    next: '2.1.0-rc.1',
    'next-2.0': '2.0.1-rc.1',
    'release-2.0': '2.0.2',
  });
});

test('a dev build of an older line leaves dev alone', () => {
  const { landed, tags } = replay({ latest: '2.0.0' }, ['2.1.0-dev.1', '2.0.1-dev.1', '2.1.0-dev.2', '2.2.0-dev.1']);
  assert.deepEqual(landed, [
    ['2.1.0-dev.1', 'dev'],
    ['2.0.1-dev.1', 'dev-2.0'],
    ['2.1.0-dev.2', 'dev'],
    ['2.2.0-dev.1', 'dev'],
  ]);
  assert.equal(tags.dev, '2.2.0-dev.1');
  assert.equal(tags.latest, '2.0.0');
});

test('the first publish of a package goes to the plain tag', () => {
  assert.equal(pickDistTag('0.2.0', {}), 'latest');
  assert.equal(pickDistTag('0.2.0-rc.1', {}), 'next');
  assert.equal(pickDistTag('0.2.0-dev.1', {}), 'dev');
});

test('the next pre-release of the same version moves next', () => {
  assert.equal(pickDistTag('2.1.0-rc.2', { latest: '2.0.0', next: '2.1.0-rc.1' }), 'next');
  assert.equal(pickDistTag('2.1.0-beta.1', { next: '2.1.0-alpha.3' }), 'next');
});

test('a pre-release on latest does not hold latest back', () => {
  assert.equal(pickDistTag('0.2.0', { latest: '1.0.0-rc.1' }), 'latest');
});

test('an invalid version is refused', () => {
  assert.throws(() => pickDistTag('2.0', {}), /not a SemVer/);
});
