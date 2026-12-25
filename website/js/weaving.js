import { Cloth } from './cloth.js';
import { Stage, still } from './stage.js';
import { palette } from './thread.js';
import { BEAT, carrier } from './traffic.js';

// The yarn of each key. The third one is marled, since three plain blues would
// be hard to tell apart.
export const yarns = [
  [palette.sapphire, palette.sapphire],
  [palette.night, palette.night],
  [palette.deep, palette.dusk],
];

const OPEN = 2; // rows without a thread below the one being woven
const PAUSE = 2000; // between two pictures of a cloth that does not move
const STEPS = 290; // of the first run down the cloth
const MARGIN = 16;

// Weaving is a cloth that grows by a row for every request. From the bottom it
// starts over at the top, so that the letters are always there to read.
export class Weaving {
  constructor(canvas, traffic, { colors = yarns, waits = false, ...look }) {
    Object.assign(this, { traffic, row: 0, run: waits ? -1 : 0, picked: 0, busy: false, filled: 0 });
    this.box = canvas.parentElement;
    this.cloth = new Cloth(canvas, { yarns: colors, ...look });
    this.stage = new Stage(canvas, {
      flat: false,
      density: 3,
      layout: (width, height, scale) => {
        this.cloth.layout(width, height, scale);
        this.box.classList.add('woven');
        if (still()) this.fill();
      },
      tick: (hand) => this.tick(hand),
      draw: () => this.cloth.draw(),
    });
    canvas.addEventListener('webglcontextlost', () => this.box.classList.replace('woven', 'plain'));
    traffic.watch((result) => this.carry(result));
  }

  // begin starts a cloth that waits.
  begin() {
    if (this.run < 0) this.run = 0;
  }

  get ready() {
    return Boolean(this.cloth.rows) && this.run === STEPS;
  }

  // height is where the next row will be, from the top of the cloth.
  height() {
    return this.cloth.rows ? this.cloth.top(this.row) : 20;
  }

  // fill weaves the whole cloth at once, as it would look after a while.
  fill() {
    const { cloth, traffic } = this;
    const count = cloth.rows.length;
    this.row = Math.round(count * 0.4);
    for (let i = 0; i < count; i++) {
      const age = (this.row - i + count) % count;
      cloth.weave(i, carrier(traffic, traffic.log[traffic.log.length - 1 - (age % traffic.log.length)]));
    }
  }

  // refresh keeps a cloth that does not move up to date: now and then, and only
  // while a key is out.
  refresh({ at }) {
    const busy = this.traffic.keys.some((k) => this.traffic.pool.state(k, at) !== 'ready');
    if (!(busy || this.busy) || at - this.filled < PAUSE || !this.stage.visible) return;
    Object.assign(this, { busy, filled: at });
    this.fill();
    this.stage.change();
  }

  carry(result) {
    const { cloth } = this;
    if (still()) {
      if (cloth.rows) this.refresh(result);
      return;
    }
    if (!this.ready) return;
    cloth.pick = [this.row, 0];
    cloth.weave(this.row, carrier(this.traffic, result));
    for (let i = 1; i <= OPEN && this.row + i < cloth.rows.length; i++) cloth.weave(this.row + i, null);
    this.picked = performance.now();
    this.row = (this.row + 1) % cloth.rows.length;
  }

  tick(hand) {
    const { cloth } = this;
    cloth.tick();
    if (still()) return;
    if (this.run >= 0 && this.run < STEPS) {
      // The first cloth is woven at a run, from requests before the visit.
      const past = this.traffic.log;
      const goal = Math.round(cloth.rows.length * (++this.run / STEPS) ** 1.7);
      for (; this.row < goal; this.row++) cloth.weave(this.row, carrier(this.traffic, past[past.length - 1 - (this.row % past.length)]));
      if (this.run === STEPS) this.row = 0;
    } else if (this.run === STEPS) {
      cloth.pick[1] = Math.min(1, (performance.now() - this.picked) / (BEAT * 0.8));
    }
    if (hand && (hand.dx || hand.dy)) {
      const force = Math.min(Math.hypot(hand.dx, hand.dy) * 0.055, 0.34);
      cloth.push(hand.x - MARGIN, hand.y - MARGIN, force, 56);
    }
  }
}
