import { curve, measure, slub } from './line.js';
import { Stage, still } from './stage.js';
import { Thread, palette, pluck } from './thread.js';

const POINTS = 20;
const TURN = 12; // radius of the corners at the margin
const SLUB = 42;
// The two rings of the name, around the middle between them.
const shape = 'M-34 287A315 315 0 1 1 107 159A169 169 0 0 1 19 85A203 203 0 1 0 -122 198A349 349 0 0 0 -34 287ZM34 -287A315 315 0 1 1 -107 -159A169 169 0 0 1 -19 -85A203 203 0 1 0 122 -198A349 349 0 0 0 34 -287Z';

// Rings is Loom between an agent and the APIs. Calls come in on the left, go
// through the rings, and leave as requests with a key. The rings can be pulled.
export class Rings {
  constructor(root) {
    this.items = [...root.querySelectorAll('li')];
    this.calls = [];
    this.made = 0; // calls that were made without the visitor
    this.next = 60;
    this.ring = { x: 0, y: 0, vx: 0, vy: 0 };
    this.shape = new Path2D(shape);
    const canvas = root.querySelector('canvas');
    this.stage = new Stage(canvas, {
      layout: (w, h) => this.place(w, h),
      tick: (hand) => this.tick(hand),
      draw: (c) => this.draw(c),
    });
    const near = (e) => {
      const box = canvas.getBoundingClientRect();
      const x = e.clientX - box.left;
      const y = e.clientY - box.top;
      return { x, y, close: Math.hypot(x - this.ring.x, y - this.ring.y) < this.size * 1.7 };
    };
    root.addEventListener('pointerdown', (e) => {
      const p = near(e);
      if (!p.close) return;
      this.held = { x: p.x - this.ring.x, y: p.y - this.ring.y };
      root.setPointerCapture(e.pointerId);
      root.classList.add('held');
      e.preventDefault();
    });
    root.addEventListener('pointermove', (e) => {
      const p = near(e);
      root.classList.toggle('near', p.close);
      this.goal = p;
    });
    for (const end of ['pointerup', 'pointercancel']) {
      root.addEventListener(end, () => {
        this.held = null;
        root.classList.remove('held');
      });
    }
    this.items.forEach((li, i) => li.querySelector('button').addEventListener('click', () => {
      this.call(i);
      this.next = 420;
    }));
  }

  place(width, height) {
    const origin = this.stage.canvas.getBoundingClientRect();
    const box = (el) => el.getBoundingClientRect();
    const low = (el) => box(el).bottom - origin.top + 9;
    const calls = this.items.map((li) => li.querySelector('button'));
    const sent = this.items.map((li) => li.querySelector('.sent'));
    const narrow = low(calls.at(-1)) < low(sent[0]);
    this.size = narrow ? 48 : 74;
    this.home = { x: width / 2, y: narrow ? (low(calls.at(-1)) + box(sent[0]).top - origin.top) / 2 : height / 2 };
    Object.assign(this.ring, this.home, { vx: 0, vy: 0 });
    this.sides = this.items.map((_, i) => {
      const into = { from: -4, y: low(calls[i]) };
      const out = { from: width + 4, y: low(sent[i]) };
      if (narrow) {
        // The threads run along the margins: down on the right, and from the
        // rings down on the left. The one with the longest way is outermost.
        Object.assign(into, { stem: width - 8 - 7 * i, level: 9 - 9 * i });
        Object.assign(out, { stem: 22 - 7 * i, level: 9 - 9 * i });
        into.to = into.stem - TURN;
        out.to = out.stem + TURN;
      } else {
        into.to = width * 0.3;
        out.to = width * 0.7;
      }
      return [this.side(into), this.side(out)];
    });
  }

  side(s) {
    const thread = new Thread(POINTS);
    thread.head = { x: s.from, y: s.y };
    thread.tail = { x: s.to, y: s.y };
    thread.lay(thread.head, thread.tail);
    return { ...s, thread, step: (Math.abs(s.to - s.from) / (POINTS - 1)) * 0.5 };
  }

  call(i) {
    if (still()) return;
    this.calls.push({ i, at: 0 });
    this.items.forEach((li, n) => li.classList.toggle('called', n === i));
  }

  tick(hand) {
    const { ring, home, held, goal } = this;
    if (held && goal) {
      // The threads give, but less and less.
      const dx = goal.x - held.x - home.x;
      const dy = goal.y - held.y - home.y;
      const far = Math.hypot(dx, dy) || 1;
      const most = 210;
      const give = (most * (1 - Math.exp(-far / most))) / far;
      ring.vx = (home.x + dx * give - ring.x) * 0.22;
      ring.vy = (home.y + dy * give - ring.y) * 0.22;
    } else {
      ring.vx = (ring.vx + (home.x - ring.x) * 0.0085) * 0.972;
      ring.vy = (ring.vy + (home.y - ring.y) * 0.0085) * 0.972;
    }
    ring.x += ring.vx;
    ring.y += ring.vy;
    for (const pair of this.sides) {
      for (const s of pair) {
        pluck(s.thread, held ? null : hand, s.y);
        s.thread.move(s.step, { weight: 0, rounds: 9, drag: 0.992 });
      }
    }
    if (!still() && --this.next < 0) {
      this.call(this.made++ % this.items.length);
      this.next = 330;
    }
    for (const call of this.calls) {
      const before = call.at;
      call.at += 1 / 150;
      if (before < 0.5 && call.at >= 0.5 && !held) ring.vx += 1.5;
    }
    this.calls = this.calls.filter((call) => call.at < 1);
    return true;
  }

  // turn is the way from the end of a level thread into the rings, as points.
  turn(s) {
    const { ring, home, size } = this;
    const way = [];
    let a = { x: s.to, y: s.y };
    let b = { x: (s.to + ring.x) / 2, y: s.y };
    let d = { x: ring.x - (ring.x - s.to) * 0.45, y: ring.y };
    if (s.stem) {
      const down = Math.sign(home.y - s.y);
      const corner = s.y + down * TURN;
      way.push(...curve(a, { x: s.stem, y: s.y }, { x: s.stem, y: s.y }, { x: s.stem, y: corner }, 6));
      const bend = ring.y + s.level - down * size;
      a = { x: s.stem, y: down > 0 ? Math.max(bend, corner) : Math.min(bend, corner) };
      b = { x: s.stem, y: ring.y + s.level };
      d = { x: (s.stem + ring.x) / 2, y: ring.y + s.level };
    }
    way.push(a, ...curve(a, b, d, ring, 30));
    return way;
  }

  // way is the whole way from the edge of the page into the rings.
  way(s) {
    const { x, y } = s.thread;
    return [...Array.from(x, (px, i) => ({ x: px, y: y[i] })), ...this.turn(s)];
  }

  strand(c, s, color, width = 3) {
    c.beginPath();
    s.thread.trace(c);
    for (const p of this.turn(s)) c.lineTo(p.x, p.y);
    c.lineWidth = width;
    c.lineCap = 'round';
    c.lineJoin = 'round';
    c.strokeStyle = color;
    c.stroke();
  }

  draw(c) {
    const { ring, size, sides } = this;
    // A call goes in on one side, and comes out on the other as a request.
    const calls = this.calls.map(({ i, at }) => {
      const into = measure(this.way(sides[i][0]));
      const out = measure(this.way(sides[i][1]).reverse());
      const far = at * (into.length + out.length + SLUB);
      return [() => slub(c, into.at, far, 10, SLUB), () => slub(c, out.at, far - into.length, 10, SLUB)];
    });
    // Over one side of the rings and under the other: that is through them.
    for (const [, out] of sides) this.strand(c, out, palette.haze);
    for (const [, leave] of calls) leave();
    c.save();
    c.translate(ring.x, ring.y);
    c.rotate((ring.x - this.home.x) * 0.0016);
    c.scale(size / 315, size / 315);
    c.fillStyle = palette.paper;
    c.strokeStyle = palette.deep;
    c.lineWidth = 46;
    c.stroke(this.shape);
    c.fill(this.shape);
    c.restore();
    for (const [into] of sides) {
      // Where a thread crosses a ring, the ground shows on both sides of it.
      c.save();
      c.beginPath();
      c.arc(ring.x, ring.y, size * 1.56, 0, 7);
      c.clip();
      this.strand(c, into, palette.deep, 11);
      c.restore();
    }
    for (const [into] of sides) this.strand(c, into, palette.paper);
    for (const [enter] of calls) enter();
  }
}
