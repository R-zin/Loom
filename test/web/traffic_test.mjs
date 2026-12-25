import assert from 'node:assert/strict';
import test from 'node:test';
import { BEAT, PAST, Traffic, carrier } from '../../website/js/traffic.js';

const START = 1_000_000;

// run lets the app send requests for a while and returns what came of them.
function run(traffic, from, ms) {
  const results = [];
  for (let now = from; now < from + ms; now += BEAT) results.push(traffic.request(now));
  return results;
}

test('the page opens on two minutes that have already happened', () => {
  const traffic = new Traffic(START, () => 0.5);
  for (const key of traffic.keys) {
    const past = traffic.past.get(key.name);
    assert.ok(past[0].from <= START - PAST + BEAT && past.at(-1).to >= START - BEAT);
    for (let i = 1; i < past.length; i++) assert.equal(past[i].from, past[i - 1].to, 'without gaps');
  }
  assert.ok([...traffic.past.values()].flat().some((s) => s.state === 'limited'), 'with a limit now and then');
  assert.deepEqual(traffic.count, { requests: 0, saved: 0, lost: 0, cut: 0 }, 'which the visitor did not see');
});

test('a cut key fails five times, rests, and works again, and no request is lost', () => {
  const traffic = new Traffic(START, () => 0.9); // the limits hit key-3
  traffic.cut('key-2');
  const results = run(traffic, START, 9000);
  const failures = results.flatMap((r) => r.attempts).filter((a) => a.status === 503);
  assert.deepEqual(failures.map((a) => a.key), Array(5).fill('key-2'));
  assert.ok(results.every((r) => r.status === 200));
  assert.deepEqual([traffic.count.lost, traffic.count.saved >= 5], [0, true]);
  assert.match(traffic.words(traffic.keys[1], START + 9000), /^Failing, next try in \d+ s$/);

  run(traffic, START + 9000, 6000);
  assert.equal(traffic.words(traffic.keys[1], START + 15_000), 'Ready');
});

test('with every thread cut, Loom answers itself until the first key is back', () => {
  const traffic = new Traffic(START, () => 0.5);
  for (const key of traffic.keys) traffic.cut(key.name);
  const results = run(traffic, START, 20_000);
  const refused = results.filter((r) => r.attempts.length === 0);
  assert.ok(refused.length > 0 && refused.every((r) => r.status === 503 && r.retryAfter > 0));
  assert.equal(refused.every((r) => carrier(traffic, r) === null), true);
  assert.equal(results.at(-1).status, 200);
  assert.ok(carrier(traffic, results.at(-1)) >= 0);
});
