// What the console knows about Loom, free of the page so that node can test it.

// A key is a thread: taut while it carries requests, slack while it rests, cut
// when the provider keeps refusing it, and off when an administrator says so.
const states = {
  ready: ['taut', 'Ready'],
  busy: ['slack', 'All slots taken'],
  throttled: ['slack', 'At its limit'],
  rate_limited: ['slack', 'Rate limited'],
  quota_exhausted: ['slack', 'Quota used up'],
  unavailable: ['slack', 'Provider unavailable'],
  circuit_open: ['cut', 'Failing'],
  auth_rejected: ['cut', 'Refused'],
  expired: ['off', 'Expired'],
  disabled: ['off', 'Disabled'],
};

export const form = (state) => states[state]?.[0] ?? 'off';
export const words = (state) => states[state]?.[1] ?? state;

// remaining says how long until a time, in one unit. It rounds up, as coming
// back early would only be refused again.
export function remaining(until, now) {
  const seconds = Math.max(0, Math.ceil((until - now) / 1000));
  for (const [size, unit] of [[86400, 'day'], [3600, 'h'], [60, 'min']]) {
    if (seconds > size * 2) return plural(Math.ceil(seconds / size), unit);
  }
  return `${seconds} s`;
}

const plural = (n, unit) => `${n} ${unit}${unit === 'day' && n !== 1 ? 's' : ''}`;

// verdict sums up a pool in a few words.
export function verdict(keys) {
  if (keys.length === 0) return 'No keys';
  const ready = keys.filter((k) => k.state === 'ready').length;
  if (ready === keys.length) return keys.length === 1 ? 'Ready' : `All ${keys.length} ready`;
  return `${ready} of ${keys.length} ready`;
}

// A History remembers what the console saw of one key. It holds stretches of
// time in one state; between them nobody was looking.
export class History {
  constructor(keep) {
    this.keep = keep;
    this.stretches = []; // {state, from, to}, oldest first
  }

  // see records a state. Unless the watch was interrupted, it held since the
  // last look.
  see(state, now, interrupted) {
    const last = this.stretches.at(-1);
    if (!last || interrupted) this.stretches.push({ state, from: now, to: now });
    else if (last.state === state) last.to = now;
    else this.stretches.push({ state, from: last.to, to: now });
    while (this.stretches[0].to < now - this.keep) this.stretches.shift();
  }

  at(time) {
    return this.stretches.find((s) => s.from <= time && time <= s.to);
  }
}

// example makes a value that fits a JSON Schema closely enough to edit.
export function example(schema) {
  if (schema === null || typeof schema !== 'object') return '';
  if ('default' in schema) return schema.default;
  if ('const' in schema) return schema.const;
  if (schema.examples?.length) return schema.examples[0];
  if (schema.enum?.length) return schema.enum[0];
  const type = [schema.type].flat()[0] ?? (schema.properties ? 'object' : schema.items ? 'array' : 'string');
  switch (type) {
    case 'object':
      return Object.fromEntries((schema.required ?? []).map((name) => [name, example(schema.properties?.[name])]));
    case 'array':
      return Array.from({ length: Math.min(schema.minItems ?? 0, 3) }, () => example(schema.items));
    case 'integer':
    case 'number':
      return Math.min(Math.max(1, schema.minimum ?? 1), schema.maximum ?? Infinity);
    case 'boolean':
      return false;
    case 'null':
      return null;
  }
  return schema.minLength ? 'text' : '';
}

// params proposes parameters for an operation: what its path needs, and the
// other parts it has a schema for if they have required fields.
export function params(spec) {
  const out = {};
  const names = [...spec.path.matchAll(/\{([^}.]+)(?:\.\.\.)?\}/g)].map((m) => m[1]);
  const request = spec.request ?? {};
  if (names.length) out.path = Object.fromEntries(names.map((n) => [n, example(request.path?.properties?.[n])]));
  for (const part of ['query', 'headers']) {
    if (request[part]?.required?.length) out[part] = example(request[part]);
  }
  if (request.body) out.body = example(request.body);
  return out;
}

// Loom keeps a limit as a steady rate and a burst, which may go at once after a
// quiet time, and lets at most both together through in any window. A provider
// names only that total. So the console shows it, and divides what is typed.

// total is the most that a limit lets through. An unset burst counts as what
// NewGCRA in internal/balancer makes of it.
export function total({ requests, burst }) {
  if (requests === 1 && !burst) return 1; // see divide
  return requests + (burst || Math.max(1, Math.floor(requests / 10)));
}

// divide makes a limit of a total. A tenth becomes the burst, unless the limit
// before had one that the console would not have chosen. That comes from the API,
// for a reason, so it stays, but leaves at least half for the steady rate.
export function divide(n, per, before) {
  // One request per window is the least there is. It could be written as 1 and 1,
  // but so is a total of two, and the missing burst tells them apart.
  if (n === 1) return { requests: 1, per };
  const tenth = (all) => Math.max(1, Math.round(all / 10));
  const chosen = before?.burst && before.burst !== tenth(total(before));
  const burst = chosen ? Math.min(before.burst, Math.floor(n / 2)) : tenth(n);
  return { requests: n - burst, per, burst };
}

// limit reads back a rate limit as a person would say it.
const periods = { '1s': 'second', '10s': '10 seconds', '1m0s': 'minute', '1h0m0s': 'hour', '24h0m0s': 'day' };
export function limit(l) {
  return l ? `${total(l).toLocaleString('en')} per ${periods[l.per] ?? l.per}` : 'None set';
}

export const periodOptions = Object.entries(periods).map(([value, label]) => ({ value, label }));

// story tells what became of the attempts of a call, one line for each.
export function story(attempts, label) {
  const outcomes = {
    success: 'answered',
    rate_limited: 'was rate limited',
    auth_failed: 'was refused',
    failure: 'failed',
    canceled: 'was not needed',
  };
  return attempts.map((a) => ({
    form: a.outcome === 'success' ? 'taut' : a.outcome === 'rate_limited' || a.outcome === 'canceled' ? 'slack' : 'cut',
    text: `${label(a.key_id)} ${outcomes[a.outcome] ?? a.outcome}${a.status ? ` with ${a.status}` : ''}`,
    ms: a.duration_ms,
  }));
}

// condition says how a key is doing and when that will change.
export function condition(status, now) {
  const until = status.until && Date.parse(status.until);
  if (!until || until <= now) return words(status.state);
  const then = { slack: 'back in', cut: 'next try in' }[form(status.state)];
  return then ? `${words(status.state)}, ${then} ${remaining(until, now)}` : words(status.state);
}
