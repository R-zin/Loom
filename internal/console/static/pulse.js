import { url } from './api.js';
import { History } from './logic.js';

export const PAST = 120_000; // how much history a thread shows, in ms
const BEAT = 2000;
const TURNS = 3;

// Pulse asks Loom for the state of the pools on screen. The pool in focus is
// asked on every beat and the others take turns, so that the load does not grow
// with the number of services.
export class Pulse {
  constructor(api, onLink) {
    this.api = api;
    this.onLink = onLink; // told whether Loom can be reached
    this.watchers = new Map(); // service → functions to call with its pool
    this.pools = new Map(); // service → {keys, histories, at}
    this.focus = null;
    this.queue = [];
    this.pausedUntil = 0;
    this.timer = setInterval(() => this.beat(), BEAT);
    this.wake = () => document.visibilityState === 'visible' && this.beat();
    document.addEventListener('visibilitychange', this.wake);
  }

  stop() {
    clearInterval(this.timer);
    document.removeEventListener('visibilitychange', this.wake);
    this.watchers.clear();
  }

  // watch calls fn with a service's pool now, if it is known, and after every
  // look at it. The pool is null once the service is gone.
  watch(service, fn) {
    if (!this.watchers.has(service)) this.watchers.set(service, new Set());
    this.watchers.get(service).add(fn);
    if (this.pools.has(service)) fn(this.pools.get(service));
    this.queue.unshift(service);
    this.soon();
    return () => {
      const fns = this.watchers.get(service);
      fns?.delete(fn);
      if (fns?.size === 0) this.watchers.delete(service);
    };
  }

  // watchSeen watches a service while an element is on screen. The function it
  // returns stops that for good.
  watchSeen(el, service, fn) {
    let stop;
    const seen = new IntersectionObserver((entries) => {
      stop?.();
      stop = entries.at(-1).isIntersecting ? this.watch(service, fn) : null;
    });
    seen.observe(el);
    return () => {
      seen.disconnect();
      stop?.();
    };
  }

  // soon looks again before the next beat, but only once for many requests.
  soon() {
    clearTimeout(this.early);
    this.early = setTimeout(() => this.beat(), 30);
  }

  async beat() {
    if (document.visibilityState !== 'visible' || Date.now() < this.pausedUntil) return;
    this.queue = this.queue.filter((s, i, q) => this.watchers.has(s) && q.indexOf(s) === i);
    if (this.queue.length === 0) this.queue = [...this.watchers.keys()];
    const fresh = [...this.watchers.keys()].filter((s) => !this.pools.has(s));
    const next = new Set([...fresh, ...this.queue.splice(0, TURNS)]);
    if (this.watchers.has(this.focus)) next.add(this.focus);
    await Promise.all([...next].map((s) => this.look(s)));
  }

  async look(service) {
    try {
      const { keys } = await this.api.get(url.status(service));
      this.onLink(true);
      this.record(service, keys);
    } catch (err) {
      if (err.status === 0) this.onLink(false);
      else if (err.status === 429) this.pausedUntil = Date.now() + (err.retryAfter || 5) * 1000;
      else if (err.status === 404) this.pools.set(service, null);
      else return;
    }
    for (const fn of this.watchers.get(service) ?? []) fn(this.pools.get(service));
  }

  record(service, keys) {
    const now = this.api.now();
    const old = this.pools.get(service);
    const pace = BEAT * (service === this.focus ? 1 : Math.ceil(this.watchers.size / TURNS));
    const interrupted = !old || now - old.at > 3 * pace;
    const histories = new Map();
    for (const k of keys) {
      const history = old?.histories.get(k.key_id) ?? new History(PAST);
      history.see(k.state, now, interrupted);
      histories.set(k.key_id, history);
    }
    this.pools.set(service, { keys, histories, at: now });
  }
}
