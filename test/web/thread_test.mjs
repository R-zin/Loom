// Tests of the threads on the website: how they answer to a hand.
import assert from 'node:assert/strict';
import test from 'node:test';
import { Thread, pluck } from '../../website/js/thread.js';

const LEVEL = 100;
const key = { points: 30, width: 236, reach: 13 };
const threads = {
  'of a key': key,
  'in the console part, on a wide screen': { points: 56, width: 1300, reach: 11 },
  'between two parts, on a phone': { points: 49, width: 390, reach: 30 },
  'between two parts, on a wide screen': { points: 49, width: 1920, reach: 30 },
};

// swing moves a hand from one height to another and tells how far a thread
// swings. speed is in pixels per step; there are 120 steps in a second.
function swing({ points, width, reach }, from, to, speed) {
  const thread = new Thread(points);
  thread.head = { x: 0, y: LEVEL };
  thread.tail = { x: width, y: LEVEL };
  thread.lay(thread.head, thread.tail);
  const way = Math.sign(to - from);
  const hand = { x: width / 2 + 3, y: from, dx: 0, dy: 0 };
  let most = 0;
  for (let after = 0; after < 60;) {
    hand.dy = (to - hand.y) * way > 0 ? speed * way : 0;
    hand.y += hand.dy;
    if (!hand.dy) after++;
    pluck(thread, hand, LEVEL, reach);
    thread.move(width / (points - 1) / 2, { weight: 0, rounds: 10, drag: 0.992 });
    for (const y of thread.y) most = Math.max(most, Math.abs(y - LEVEL));
  }
  return most;
}

for (const [where, thread] of Object.entries(threads)) {
  test(`a thread ${where} swings, however fast a hand crosses it`, () => {
    for (const speed of [1, 3, 8, 15, 24, 40, 60, 120, 400]) {
      for (let start = 60; start < 60 + speed; start += speed / 7) {
        for (const way of [1, -1]) {
          const far = swing(thread, LEVEL - start * way, LEVEL + 60 * way, speed) / thread.reach;
          assert.ok(far > 0.5 && far < 1.7, `${far.toFixed(2)} times its reach at ${speed} pixels per step from ${start.toFixed(1)}`);
        }
      }
    }
  });
}

test('a thread is left alone by a hand that does not come close', () => {
  assert.equal(swing(key, LEVEL - 200, LEVEL - 20, 7), 0);
  assert.equal(swing(key, LEVEL + 20, LEVEL + 200, 90), 0);
});

test('a hand that rests on a thread holds it', () => {
  const far = swing(key, LEVEL - 40, LEVEL + 8, 2);
  assert.ok(far > 4 && far < 14, `${far.toFixed(1)} pixels`);
});
