// Tests of the dist-tags ui/npm-packages.mjs publishes to, chosen from the
// version or by hand:
// node --test ui/npm-packages.test.mjs
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { checkDistTag, checkDistTagName, pickDistTag } from './npm-packages.mjs';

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

test('a dist-tag chosen by hand is used as given', () => {
  // A final version published without moving latest.
  assert.equal(checkDistTag('next', '0.2.0', { latest: '0.1.0' }), 'next');
  assert.equal(checkDistTag('latest', '0.2.0', { latest: '0.1.0' }), 'latest');
  assert.equal(checkDistTag('latest', '0.2.0', {}), 'latest');
  assert.equal(checkDistTag('release-2.0', '2.0.2', { latest: '2.1.0' }), 'release-2.0');
  assert.equal(checkDistTag('beta_1.x', '2.0.0-beta.1', {}), 'beta_1.x');
});

test('latest chosen by hand never goes back to an older version', () => {
  assert.throws(() => checkDistTag('latest', '2.0.2', { latest: '2.1.0' }), /older than 2\.1\.0/);
  assert.throws(() => checkDistTag('latest', '2.0.1-rc.1', { latest: '2.1.0' }), /older than 2\.1\.0/);
  // A pre-release of the version on latest comes before it.
  assert.throws(() => checkDistTag('latest', '2.1.0-rc.1', { latest: '2.1.0' }), /older than 2\.1\.0/);
  assert.throws(() => checkDistTag('latest', '2.1.0-dev.3', { latest: '2.1.0' }), /older than 2\.1\.0/);
  // The same version or a newer one is fine, as is any version over a
  // pre-release that sits on latest.
  assert.equal(checkDistTag('latest', '2.1.0', { latest: '2.1.0' }), 'latest');
  assert.equal(checkDistTag('latest', '0.2.0', { latest: '1.0.0-rc.1' }), 'latest');
});

test('a dist-tag npm would refuse is refused', () => {
  for (const tag of ['', '1', '2.x', 'x', 'X', '*', 'v2', 'v2.0.1', 'v1.0.0-rc.1', '=1.2.3']) {
    assert.throws(() => checkDistTagName(tag), /SemVer range|must start with a letter/, tag);
  }
  for (const tag of ['-next', 'next tag', 'next/2', '^2', '>=1', 'a|b', 'é']) {
    assert.throws(() => checkDistTagName(tag), /must start with a letter/, tag);
  }
  for (const tag of ['next', 'dev', 'latest', 'next-2.0', 'release-2.0', 'legacy', 'v-next', 'x-next', 'xx', 'V1.2']) {
    assert.doesNotThrow(() => checkDistTagName(tag), tag);
  }
});
