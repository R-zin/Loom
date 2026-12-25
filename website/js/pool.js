// A model of Loom's key pool, small enough to run in the page. It follows the
// rules of internal/balancer and internal/proxy with the default policy, so
// what the animations show is what Loom does.

export const policy = {
  attempts: 3, // tries that may end in a 5xx
  cooldown: 5_000, // rest after a 429 without Retry-After, doubled on each repeat
  maxCooldown: 3_600_000,
  refusals: 3, // 401s in a row until a key is quarantined
  quarantine: 300_000,
  failures: 5, // 5xx in a row until a key's circuit opens
  openFor: 10_000, // then a single request probes it, and the rest doubles
  maxOpenFor: 300_000,
};

export class Pool {
  constructor(names) {
    this.keys = names.map((name) => ({ name, state: 'ready', until: 0, limited: 0, refused: 0, failed: 0, rest: 0 }));
    this.turn = 0;
  }

  // state returns ready, limited, refused or failing.
  state(key, now) {
    return key.until > now ? key.state : 'ready';
  }

  // pick takes turns among the keys that are ready. Keys to avoid are only used
  // if there is no other.
  pick(now, avoid, exclude) {
    const ready = this.keys.filter((k) => k.until <= now && !exclude.has(k));
    const fresh = ready.filter((k) => !avoid.has(k));
    const from = fresh.length ? fresh : ready;
    return from.length ? from[this.turn++ % from.length] : null;
  }

  // settle records what an answer says about its key.
  settle(key, now, { status, retryAfter }) {
    const rest = (state, ms) => {
      if (now + ms > key.until) Object.assign(key, { state, until: now + ms });
    };
    if (status === 429) {
      key.limited++;
      rest('limited', Math.min(retryAfter || policy.cooldown * 2 ** (key.limited - 1), policy.maxCooldown));
    } else if (status === 401) {
      if (++key.refused >= policy.refusals) rest('refused', policy.quarantine);
    } else if (status >= 500) {
      if (++key.failed >= policy.failures) {
        key.rest = Math.min(key.rest * 2 || policy.openFor, policy.maxOpenFor);
        rest('failing', key.rest);
      }
    } else {
      Object.assign(key, { limited: 0, refused: 0, failed: 0, rest: 0 });
    }
  }

  // request carries one request. send plays the provider: it gets the name of a
  // key and returns {status, retryAfter}. The result is what the client sees,
  // and the attempts that led to it.
  request(now, send) {
    const attempts = [];
    const avoid = new Set();
    const exclude = new Set();
    let failures = 0;
    for (;;) {
      const key = this.pick(now, avoid, exclude);
      if (!key) return { ...this.unavailable(now, attempts), attempts };
      avoid.add(key);
      const answer = send(key.name);
      attempts.push({ key: key.name, status: answer.status });
      this.settle(key, now, answer);
      if (answer.status === 429) continue; // moving on from a limited key is free
      if (answer.status === 401) {
        exclude.add(key);
        continue;
      }
      if (answer.status >= 500 && ++failures < policy.attempts) continue;
      return { status: answer.status, attempts };
    }
  }

  // unavailable is Loom's own answer when no key is left.
  unavailable(now, attempts) {
    const last = attempts.at(-1)?.status;
    if (last === 401) return { status: 502 };
    if (last >= 500) return { status: last };
    const resting = this.keys.filter((k) => k.until > now);
    const limited = resting.some((k) => k.state === 'limited');
    return { status: limited ? 429 : 503, retryAfter: Math.min(...resting.map((k) => k.until)) - now };
  }
}
