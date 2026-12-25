import { Pool, policy } from './pool.js';

export const BEAT = 125; // milliseconds between two requests
export const PAST = 120_000; // how far back the console looks

// Traffic is an app that sends eight requests a second to an API, through a pool
// of three keys. Now and then the API limits a key, and the visitor can break
// one. Everything else is up to the pool.
export class Traffic {
  constructor(now, random = Math.random) {
    this.random = random;
    this.pool = new Pool(['key-1', 'key-2', 'key-3']);
    this.keys = this.pool.keys;
    this.broken = new Set();
    this.past = new Map(this.keys.map((k) => [k.name, []]));
    this.log = [];
    this.watchers = [];
    this.limit = null;
    // The page opens on two minutes that have already happened.
    this.quiet = now - PAST + 8000;
    for (let t = now - PAST; t < now; t += BEAT) this.request(t);
    this.count = { requests: 0, saved: 0, lost: 0, cut: 0 };
  }

  watch(fn) {
    this.watchers.push(fn);
  }

  // cut makes the API fail for a key until its circuit has opened.
  cut(name) {
    this.broken.add(name);
    this.count.cut++;
  }

  answer(name) {
    if (this.broken.has(name)) return { status: 503 };
    if (this.limit !== name) return { status: 200 };
    this.limit = null;
    return { status: 429, retryAfter: 5000 };
  }

  request(now) {
    if (now > this.quiet && !this.broken.size && this.keys.every((k) => this.pool.state(k, now) === 'ready')) {
      this.limit = this.keys[Math.floor(this.random() * 3)].name;
      this.quiet = now + 14_000 + this.random() * 9000;
    }
    const result = { at: now, ...this.pool.request(now, (name) => this.answer(name)) };
    for (const k of this.keys) {
      if (this.pool.state(k, now) === 'failing') this.broken.delete(k.name);
      this.note(k, now);
    }
    this.log.push(result);
    if (this.log.length > 400) this.log.shift();
    if (this.count) {
      this.count.requests++;
      if (result.status !== 200) this.count.lost++;
      else if (result.attempts.length > 1) this.count.saved++;
    }
    for (const fn of this.watchers) fn(result);
    return result;
  }

  // note keeps what a key went through as stretches of time.
  note(key, now) {
    const past = this.past.get(key.name);
    const state = this.pool.state(key, now);
    const last = past.at(-1);
    if (last) last.to = now;
    if (last?.state !== state) past.push({ state, from: now, to: now });
    while (past[0].to < now - PAST) past.shift();
  }

  // words says how a key is doing, as the console does.
  words(key, now) {
    const seconds = Math.ceil((key.until - now) / 1000);
    switch (this.pool.state(key, now)) {
      case 'limited': return `Rate limited, back in ${seconds} s`;
      case 'failing': return `Failing, next try in ${seconds} s`;
    }
    return this.broken.has(key.name) && key.failed ? `Failed ${key.failed} of ${policy.failures} times` : 'Ready';
  }
}

// carrier returns the index of the key that a request got through with, or null.
export const carrier = (traffic, result) => (result.status === 200 ? traffic.keys.findIndex((k) => k.name === result.attempts.at(-1).key) : null);
