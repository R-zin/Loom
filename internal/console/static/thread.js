import { h, svg } from './dom.js';
import { form, words } from './logic.js';
import { PAST } from './pulse.js';

const AHEAD = 12_000; // how far beyond now a thread is drawn, to slide into view
const still = matchMedia('(prefers-reduced-motion: reduce)');
const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });

// Thread draws what a key went through, from two minutes ago at its left end to
// now at its right end. It moves on by itself between updates.
export class Thread {
  constructor(sag = 9) {
    this.sag = sag;
    this.canvas = svg('svg', { 'aria-hidden': 'true' });
    this.tip = h('span', { class: 'tip', hidden: true });
    this.el = h('div', {
      class: 'thread',
      onpointermove: (e) => this.point(e),
      onpointerleave: () => { this.tip.hidden = true; },
    }, h('div', { class: 'cloth' }, this.canvas), this.tip);
    new ResizeObserver(() => this.draw()).observe(this.el);
  }

  update(history, status, now) {
    Object.assign(this, { history, status, now, drawn: performance.now() });
    this.draw();
  }

  draw() {
    const width = this.el.clientWidth;
    if (!width || !this.history) return;
    const x = (t) => width * (1 - (this.now - t) / PAST);
    const end = x(this.now + AHEAD);
    const y = 5;
    const parts = [];
    let now = y;
    for (const [i, s] of this.history.stretches.entries()) {
      const latest = i === this.history.stretches.length - 1;
      const from = x(s.from);
      let to = latest ? end : x(s.to);
      const kind = form(s.state);
      if (kind === 'slack') {
        // A resting key hangs until the moment it comes back.
        if (latest && this.status.until) to = Math.max(end, x(Date.parse(this.status.until)));
        const depth = 2 * Math.min(this.sag, (to - from) / 5);
        const at = (width - from) / (to - from);
        if (latest) now += 2 * at * (1 - at) * depth;
        parts.push(svg('path', { class: kind, d: `M${from} ${y}Q${(from + to) / 2} ${y + depth} ${to} ${y}` }));
      } else if (kind === 'taut') {
        parts.push(svg('path', { class: kind, d: `M${from} ${y}H${to}` }));
      } else if (kind === 'cut') {
        const drop = this.sag * 0.7;
        const fray = (at, side) => svg('path', { class: kind, d: `M${at} ${y}q${side * 4} .5 ${side * 6} ${drop}` });
        parts.push(fray(from, 1));
        if (!latest) parts.push(fray(to, -1));
      }
    }
    this.canvas.replaceChildren(...parts);
    this.el.style.setProperty('--now', `${now}px`);
    this.canvas.setAttribute('width', end);
    this.canvas.setAttribute('height', y + this.sag + 3);
    this.slide?.cancel();
    if (still.matches) return;
    this.slide = this.canvas.animate(
      [{ transform: 'none' }, { transform: `translateX(${width - end}px)` }],
      { duration: AHEAD, fill: 'forwards' },
    );
    this.slide.currentTime = performance.now() - this.drawn;
  }

  point(e) {
    if (!this.history) return;
    const box = this.el.getBoundingClientRect();
    const time = this.now + (performance.now() - this.drawn) - PAST * (1 - (e.clientX - box.left) / box.width);
    const s = this.history.at(Math.min(time, this.now));
    this.tip.hidden = !s;
    if (!s) return;
    this.tip.textContent = `${clock.format(time)} ${words(s.state)}`;
    const half = this.tip.offsetWidth / 2;
    this.tip.style.left = `${Math.min(Math.max(e.clientX - box.left, half), box.width - half)}px`;
  }
}

// changes lists the latest changes of a history in words, newest first.
export function changes(history) {
  return history.stretches.slice(-5).reverse().map((s) => h('li', {}, h('time', {}, clock.format(s.from)), ` ${words(s.state)}`));
}

// warp is a pool at a glance: one upright thread for each key.
export function warp(keys) {
  const shown = keys.slice(0, 8);
  const threads = shown.map((k, i) => {
    const x = 1.5 + i * 5;
    const d = { taut: `M${x} 0V16`, slack: `M${x} 0q3.5 8 0 16`, cut: `M${x} 0V5M${x} 11V16`, off: `M${x} 7V9` }[form(k.state)];
    return svg('path', { class: form(k.state), d });
  });
  return svg('svg', { class: 'warp', width: shown.length * 5, height: 16, 'aria-hidden': 'true' }, ...threads);
}
