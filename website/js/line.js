import { Thread, palette, pluck } from './thread.js';

// A Line is a level thread that shows what happened over time, from left to
// right, the way Loom's console does: taut while a key is ready, slack while it
// rests, with a gap while it fails. It can be plucked like any other thread.
export class Line {
  constructor(sag = 15) {
    this.sag = sag; // how far it hangs while slack, at most
    this.thread = new Thread(56);
    this.stretches = []; // {form, from, to} in pixels, and grown, from 0 to 1
  }

  place(width, y) {
    Object.assign(this, { width, y });
    this.thread.head = { x: -2, y };
    this.thread.tail = { x: width + 2, y };
    this.thread.lay(this.thread.head, this.thread.tail);
  }

  tick(hand) {
    pluck(this.thread, hand, this.y, 11);
    return this.thread.move(((this.width + 4) / 55) * 0.5, { weight: 0, rounds: 10, drag: 0.992 });
  }

  shake(x, force) {
    const at = Math.round((x / this.width) * 55);
    for (let i = Math.max(1, at - 4); i <= Math.min(54, at + 4); i++) this.thread.nudge(i, 0, force * (1 - Math.abs(i - at) / 5));
  }

  // at tells how high the thread is at a place.
  at(x) {
    const t = Math.min(Math.max((x + 2) / (this.width + 4), 0), 0.9999) * 55;
    const i = Math.floor(t);
    let y = this.thread.y[i] + (this.thread.y[i + 1] - this.thread.y[i]) * (t - i);
    for (const s of this.stretches) {
      if (s.form !== 'slack' || x <= s.from || x >= s.to) continue;
      const u = (x - s.from) / (s.to - s.from);
      y += 4 * u * (1 - u) * Math.min(this.sag, 3 + (s.to - s.from) / 7) * (s.grown ?? 1);
    }
    return y;
  }

  trace(c, from, to) {
    c.moveTo(from, this.at(from));
    for (let x = from + 7; x < to; x += 7) c.lineTo(x, this.at(x));
    c.lineTo(to, this.at(to));
  }

  draw(c, colors, end = this.width) {
    c.lineWidth = 3;
    c.lineCap = 'round';
    let from = 0;
    const special = this.stretches.filter((s) => s.form !== 'taut');
    for (const s of [...special, { from: end, to: end }]) {
      if (s.from > from) {
        c.beginPath();
        this.trace(c, Math.max(0, from), s.from);
        c.strokeStyle = colors.taut;
        c.stroke();
      }
      from = s.to;
      if (!s.form || s.to <= s.from) continue;
      c.beginPath();
      if (s.form === 'slack') {
        this.trace(c, s.from, Math.min(s.to, end));
        c.strokeStyle = colors.slack;
        c.setLineDash(s.to - s.from < 40 ? [1, 5] : [6, 7]);
        c.stroke();
        c.setLineDash([]);
      } else {
        const grown = s.grown ?? 1;
        const hang = (x, way) => {
          c.moveTo(x, this.at(x));
          c.quadraticCurveTo(x + 13 * way, this.at(x) + 1, x + 16 * way, this.at(x) + 17 * grown);
        };
        hang(s.from, grown);
        if (s.to < end) hang(s.to, -1);
        c.strokeStyle = colors.cut;
        c.stroke();
      }
    }
  }
}

// slub draws a request: a thick place in the yarn. place(s) returns where the
// thread is at a distance s along it.
export function slub(c, place, at, size = 8, length = 46, color = palette.paper) {
  c.strokeStyle = color;
  c.lineCap = 'round';
  const parts = 12;
  for (let i = 0; i < parts; i++) {
    const a = place(at - length * (i / parts));
    const b = place(at - length * ((i + 1) / parts));
    if (!a || !b) continue;
    c.beginPath();
    c.moveTo(a.x, a.y);
    c.lineTo(b.x, b.y);
    c.lineWidth = 3 + (size - 3) * Math.sin((Math.PI * (i + 0.5)) / parts);
    c.stroke();
  }
}

// curve returns points on a Bézier curve, without the first one.
export function curve(a, b, c, d, count) {
  return Array.from({ length: count }, (_, i) => {
    const u = (i + 1) / count;
    const v = 1 - u;
    const mix = (k) => v ** 3 * a[k] + 3 * v * v * u * b[k] + 3 * v * u * u * c[k] + u ** 3 * d[k];
    return { x: mix('x'), y: mix('y') };
  });
}

// measure finds places on a way by their distance from its start.
export function measure(points) {
  const ends = [0];
  for (let i = 1; i < points.length; i++) ends.push(ends[i - 1] + Math.hypot(points[i].x - points[i - 1].x, points[i].y - points[i - 1].y));
  const length = ends.at(-1);
  const at = (s) => {
    if (s < 0 || s > length) return null;
    const i = Math.max(1, ends.findIndex((end) => end >= s));
    const t = (s - ends[i - 1]) / (ends[i] - ends[i - 1] || 1);
    const [a, b] = [points[i - 1], points[i]];
    return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
  };
  return { length, at };
}
