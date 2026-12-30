import assert from 'node:assert/strict';
import test from 'node:test';
import { every, quota } from '../../docs/assets/js/quota.js';

test('all processes together stay below the limit of the provider, and use most of it', () => {
  for (const limit of [2, 3, 7, 60, 100, 4999, 1e9]) {
    for (const processes of [1, 2, 3, 7]) {
      for (const peaks of [5, 35, 50, 95]) {
        const q = quota(limit, '1m', processes, peaks);
        const what = `${limit} for ${processes}, ${peaks}% at once: ${JSON.stringify(q)}`;
        if (limit < 2 * processes) {
          assert.equal(q, null, what);
          continue;
        }
        const used = processes * (q.requests + q.burst);
        assert.ok(q.requests >= 1 && q.burst >= 1, what);
        assert.ok(used <= limit && used > limit - processes, what);
      }
    }
  }
});

test('the burst is as large as the peaks', () => {
  assert.deepEqual(quota(100, '1m', 1, 50), { requests: 50, per: '1m', burst: 50 });
  assert.deepEqual(quota(100, '1h', 2, 10), { requests: 45, per: '1h', burst: 5 });
});

test('an empty field does no harm', () => {
  assert.equal(quota(0, '1m', 1, 50), null);
  assert.deepEqual(quota(100, '1m', 0, 50), quota(100, '1m', 1, 50));
});

test('the pace is told in words', () => {
  const words = {
    '5000 1s': '5,000 each second',
    '50 1s': 'one every 20 milliseconds',
    '60 1m': 'one every second',
    '50 1m': 'one every 1.2 seconds',
    '10 1h': 'one every 6 minutes',
    '4 24h': 'one every 6 hours',
  };
  for (const [q, said] of Object.entries(words)) {
    const [requests, per] = q.split(' ');
    assert.equal(every({ requests: Number(requests), per }), said);
  }
});
