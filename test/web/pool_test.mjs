import assert from 'node:assert/strict';
import test from 'node:test';
import { Pool } from '../../website/js/pool.js';

const ok = () => ({ status: 200 });
const names = (result) => result.attempts.map((a) => a.key);

test('healthy keys take turns', () => {
  const pool = new Pool(['a', 'b', 'c']);
  const used = Array.from({ length: 6 }, (_, i) => names(pool.request(i, ok))[0]);
  assert.deepEqual(used, ['a', 'b', 'c', 'a', 'b', 'c']);
});

test('a limited key rests for as long as the provider says, and the client sees no 429', () => {
  const pool = new Pool(['a', 'b', 'c']);
  const send = (key) => (key === 'a' ? { status: 429, retryAfter: 8000 } : { status: 200 });
  const first = pool.request(0, send);
  assert.equal(first.status, 200);
  assert.equal(first.attempts.length, 2);
  assert.deepEqual(first.attempts[0], { key: 'a', status: 429 });
  for (let now = 1; now < 8000; now += 500) assert.ok(!names(pool.request(now, send)).includes('a'));
  assert.equal(pool.state(pool.keys[0], 7999), 'limited');
  assert.equal(pool.state(pool.keys[0], 8000), 'ready');
});

test('without Retry-After the rest doubles until the key works again', () => {
  const pool = new Pool(['a']);
  const limit = () => ({ status: 429 });
  assert.equal(pool.request(0, limit).retryAfter, 5000);
  assert.equal(pool.request(5000, limit).retryAfter, 10000);
  pool.request(15000, ok);
  assert.equal(pool.request(15001, limit).retryAfter, 5000);
});

test('when every key is limited, Loom answers and leaves the provider alone', () => {
  const pool = new Pool(['a', 'b']);
  const wait = { a: 3000, b: 9000 };
  const all = pool.request(0, (key) => ({ status: 429, retryAfter: wait[key] }));
  assert.deepEqual([all.status, all.retryAfter, all.attempts.length], [429, 3000, 2]);
  const next = pool.request(1000, () => assert.fail('the provider was asked'));
  assert.deepEqual([next.status, next.retryAfter, next.attempts.length], [429, 2000, 0]);
});

test('a refused key is skipped, and quarantined after three refusals', () => {
  const pool = new Pool(['a', 'b']);
  const send = (key) => ({ status: key === 'a' ? 401 : 200 });
  let refusals = 0;
  for (let i = 0; i < 10; i++) {
    const r = pool.request(i, send);
    assert.equal(r.status, 200);
    refusals += names(r).filter((k) => k === 'a').length;
  }
  assert.equal(refusals, 3);
  assert.equal(pool.state(pool.keys[0], 299_000), 'refused');
  assert.equal(new Pool(['a']).request(0, () => ({ status: 401 })).status, 502);
});

test('a 5xx is tried three times at most, and five in a row stop a key', () => {
  const pool = new Pool(['a', 'b', 'c', 'd']);
  const down = () => ({ status: 503 });
  const r = pool.request(0, down);
  assert.equal(r.status, 503);
  assert.equal(new Set(names(r)).size, 3, 'on three different keys');

  const one = new Pool(['a']);
  let sent = 0;
  const count = () => (sent++, { status: 503 });
  while (one.state(one.keys[0], 0) === 'ready') one.request(0, count);
  assert.equal(sent, 5);
  assert.equal(one.keys[0].until, 10_000);
  one.request(10_000, count);
  assert.equal(one.keys[0].until, 30_000, 'a failed probe doubles the rest');
});
