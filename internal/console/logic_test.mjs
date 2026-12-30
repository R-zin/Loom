import assert from 'node:assert/strict';
import test from 'node:test';
import { History, condition, divide, example, form, limit, params, remaining, story, total, verdict, words } from './static/logic.js';

test('a wait is given in one unit and never too short', () => {
  const at = (seconds) => remaining(seconds * 1000, 0);
  assert.equal(at(-5), '0 s');
  assert.equal(at(0.2), '1 s');
  assert.equal(at(119), '119 s');
  assert.equal(at(121), '3 min');
  assert.equal(at(3 * 3600), '3 h');
  assert.equal(at(3 * 86400), '3 days');
});

test('every state that Loom reports has a form and words', () => {
  for (const state of ['ready', 'busy', 'throttled', 'rate_limited', 'quota_exhausted', 'unavailable', 'circuit_open', 'auth_rejected', 'expired', 'disabled']) {
    assert.match(form(state), /^(taut|slack|cut|off)$/);
    assert.doesNotMatch(words(state), /_/);
  }
  assert.equal(words('new_state'), 'new_state');
});

test('a condition says when it will change', () => {
  const until = new Date(7000).toISOString();
  assert.equal(condition({ state: 'rate_limited', until }, 0), 'Rate limited, back in 7 s');
  assert.equal(condition({ state: 'auth_rejected', until }, 0), 'Refused, next try in 7 s');
  assert.equal(condition({ state: 'rate_limited', until }, 9000), 'Rate limited');
  assert.equal(condition({ state: 'busy' }, 0), 'All slots taken');
  assert.equal(condition({ state: 'ready' }, 0), 'Ready');
});

test('a pool is summed up', () => {
  const pool = (...states) => verdict(states.map((state) => ({ state })));
  assert.equal(pool(), 'No keys');
  assert.equal(pool('ready'), 'Ready');
  assert.equal(pool('ready', 'ready'), 'All 2 ready');
  assert.equal(pool('ready', 'rate_limited'), '1 of 2 ready');
});

test('a history joins what it sees and leaves gaps where nobody looked', () => {
  const h = new History(100);
  h.see('ready', 0, true);
  h.see('ready', 10, false);
  h.see('rate_limited', 20, false);
  h.see('ready', 90, true);
  assert.deepEqual(h.stretches, [
    { state: 'ready', from: 0, to: 10 },
    { state: 'rate_limited', from: 10, to: 20 },
    { state: 'ready', from: 90, to: 90 },
  ]);
  assert.equal(h.at(15).state, 'rate_limited');
  assert.equal(h.at(50), undefined);
  h.see('ready', 115, false);
  assert.deepEqual(h.stretches.map((s) => s.from), [10, 90], 'what is too old is dropped');
});

test('parameters are proposed from the path and the schemas', () => {
  assert.deepEqual(params({ path: '/v1/items/{id}/{rest...}', request: { path: { properties: { id: { type: 'integer', minimum: 5 } } } } }), { path: { id: 5, rest: '' } });
  assert.deepEqual(params({ path: '/v1/list', request: { query: { properties: { page: { type: 'integer' } } } } }), {}, 'optional parts are left out');
  assert.deepEqual(params({
    path: '/v1/messages',
    request: { body: { type: 'object', required: ['model', 'prompt', 'tags'], properties: { model: { enum: ['small', 'large'] }, prompt: { type: 'string', minLength: 1 }, tags: { type: 'array', minItems: 1, items: { type: 'boolean' } }, stream: { type: 'boolean' } } } },
  }), { body: { model: 'small', prompt: 'text', tags: [false] } });
});

test('an example fits its schema', () => {
  assert.equal(example({ const: 3 }), 3);
  assert.equal(example({ default: 0, type: 'integer' }), 0);
  assert.equal(example({ type: ['null', 'string'] }), null);
  assert.equal(example({ type: 'number', maximum: 0.5 }), 0.5);
  assert.equal(example(true), '');
});

test('a limit reads like a sentence', () => {
  assert.equal(limit({ requests: 4500, per: '1m0s', burst: 500 }), '5,000 per minute');
  assert.equal(limit({ requests: 4, per: '30s', burst: 1 }), '5 per 30s');
  assert.equal(limit(undefined), 'None set');
});

test('the total of a limit is the most that Loom lets through', () => {
  assert.equal(total({ requests: 50, burst: 50 }), 100);
  assert.equal(total({ requests: 100 }), 110, 'an unset burst is a tenth');
  assert.equal(total({ requests: 19 }), 20, 'rounded down');
  assert.equal(total({ requests: 4 }), 5, 'but at least one');
});

test('a total is divided so that it is used up, never exceeded, and read back as it was typed', () => {
  for (const n of [1, 2, 3, 9, 10, 14, 15, 99, 100, 4999, 1e9]) {
    const l = divide(n, '1m0s');
    assert.equal(total(l), n, JSON.stringify(l));
    assert.ok(l.requests >= 1 && (l.burst === undefined || l.burst >= 1), JSON.stringify(l));
  }
  assert.deepEqual(divide(100, '1h0m0s'), { requests: 90, per: '1h0m0s', burst: 10 });
  assert.deepEqual(divide(2, '1s'), { requests: 1, per: '1s', burst: 1 });
  assert.deepEqual(divide(1, '1s'), { requests: 1, per: '1s' }, 'Loom makes a burst of 1 of it, but it is not a limit of 2');
});

test('a burst that was chosen through the API outlasts a change of the limit', () => {
  const parts = (n, before) => { const l = divide(n, '1m0s', before); return [l.requests, l.burst]; };
  assert.deepEqual(parts(200, { requests: 50, burst: 50 }), [150, 50]);
  assert.deepEqual(parts(200, { requests: 100, burst: 1 }), [199, 1], 'a small one too');
  assert.deepEqual(parts(60, { requests: 50, burst: 50 }), [30, 30], 'half of the limit stays for the steady rate');
  assert.deepEqual(parts(1, { requests: 50, burst: 50 }), [1, undefined]);
  for (const n of [1, 2, 10, 15, 1000]) assert.deepEqual(parts(100, divide(n, '1m0s')), [90, 10], `the console chose the one of ${n}`);
  assert.deepEqual(parts(100, { requests: 100 }), [90, 10], 'none was chosen');
});

test('a story names the keys a request went through', () => {
  const lines = story([
    { key_id: 'a', status: 429, outcome: 'rate_limited', duration_ms: 12 },
    { key_id: 'b', outcome: 'failure', duration_ms: 3 },
    { key_id: 'c', status: 200, outcome: 'success', duration_ms: 21 },
  ], (id) => `key-${id}`);
  assert.deepEqual(lines.map((l) => l.text), ['key-a was rate limited with 429', 'key-b failed', 'key-c answered with 200']);
  assert.deepEqual(lines.map((l) => l.form), ['slack', 'cut', 'taut']);
});
