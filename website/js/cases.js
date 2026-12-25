import { Line, slub } from './line.js';
import { Stage, still } from './stage.js';
import { palette } from './thread.js';

// What Loom does in five cases, drawn as a trace: time runs from left to right,
// and each of the three lines is a key. All places are shares of the width.
//
// tries are what the requests went through. One that follows another starts
// where that ended. after is what becomes of the keys.
const plays = [
  { // a key hits its limit
    tries: [
      { line: 0, from: 0.08, to: 0.24, says: '429' },
      { line: 1, from: 0.265, to: 0.55, says: '200', follows: true },
    ],
    after: [{ line: 0, form: 'slack', from: 0.24, to: 0.84 }],
  },
  { // a key is refused
    tries: [
      { line: 0, from: 0.06, to: 0.14, says: '401' },
      { line: 1, from: 0.165, to: 0.29, says: '200', follows: true },
      { line: 0, from: 0.37, to: 0.45, says: '401' },
      { line: 1, from: 0.475, to: 0.6, says: '200', follows: true },
      { line: 0, from: 0.68, to: 0.76, says: '401' },
      { line: 1, from: 0.785, to: 0.91, says: '200', follows: true },
    ],
    after: [{ line: 0, form: 'cut', from: 0.8, to: 1.2 }],
  },
  { // the provider breaks
    tries: [
      { line: 0, from: 0.08, to: 0.25, says: '503' },
      { line: 1, from: 0.28, to: 0.45, says: '503', follows: true },
      { line: 2, from: 0.49, to: 0.74, says: '200', follows: true },
    ],
    after: [],
  },
  { // an answer takes too long
    tries: [
      { line: 0, from: 0.08, to: 0.66, says: 'canceled' },
      { line: 1, from: 0.38, to: 0.66, says: '200', branches: true },
    ],
    after: [],
  },
  { // no key is left
    tries: [
      { line: -1, from: 0.16, to: 0.16, says: '429, try again in 4 s' },
      { line: 0, from: 0.7, to: 0.88, says: '200' },
    ],
    after: [
      { line: 0, form: 'slack', from: 0.03, to: 0.6 },
      { line: 1, form: 'slack', from: 0.07, to: 0.82 },
      { line: 2, form: 'slack', from: 0.11, to: 1.1 },
    ],
  },
];

const LENGTH = 3.4; // seconds that a play takes
const colors = { taut: '#d0dff4', slack: '#d0dff4', cut: palette.paper }; // haze and paper, half and half
const GAP = 33;

class Play {
  constructor(root, play) {
    Object.assign(this, { play, time: still() ? 1 : 0, playing: false });
    this.lines = [0, 1, 2].map(() => new Line(9));
    const canvas = root.querySelector('canvas');
    this.stage = new Stage(canvas, {
      layout: (width) => {
        this.width = width;
        this.lines.forEach((l, i) => l.place(width, 28 + GAP * i));
      },
      tick: (hand) => this.tick(hand),
      draw: (c) => this.draw(c),
    });
    const start = () => {
      this.time = still() ? 1 : 0;
      this.playing = true;
      this.stage.change();
    };
    root.addEventListener('click', start);
    new IntersectionObserver(([e], observer) => {
      if (!e.isIntersecting) return;
      observer.disconnect();
      if (this.time === 0) start();
    }, { threshold: 0.7 }).observe(root);
  }

  tick(hand) {
    let alive = false;
    const before = this.time;
    if (this.playing) {
      this.time = Math.min(1, this.time + 1 / 120 / LENGTH);
      this.playing = this.time < 1;
      alive = true;
    }
    for (const t of this.play.tries) {
      const line = this.lines[t.line];
      if (line && t.says !== '200' && before < t.to && this.time >= t.to && !still()) line.shake(t.to * this.width, 5);
    }
    this.lines.forEach((line, i) => {
      line.stretches = this.play.after.filter((a) => a.line === i && a.from <= this.time).map((a) => {
        // The thread falls, and swings a little before it hangs.
        const t = still() ? 9 : (this.time - a.from) * LENGTH;
        return { form: a.form, from: a.from * this.width, to: a.to * this.width, grown: 1 - Math.exp(-4.5 * t) * Math.cos(9 * t) };
      });
      alive = line.tick(hand) || alive;
    });
    return alive;
  }

  draw(c) {
    const { lines, width, time } = this;
    for (const line of lines) line.draw(c, colors);
    c.font = '600 14px "Reddit Mono"';
    c.fillStyle = palette.paper;
    let last;
    for (const t of this.play.tries) {
      if (time < t.from && !(t.follows && time > last.to)) break;
      const line = lines[t.line];
      const from = t.from * width;
      const to = Math.max(from, Math.min(t.to, time) * width);
      if (line) {
        c.strokeStyle = palette.paper;
        c.lineCap = 'round';
        if (t.follows || t.branches) {
          // The request moves over to another key.
          const left = t.follows ? last.to * width : from - 0.03 * width;
          const y = lines[last.line].at(left);
          const middle = (left + from) / 2;
          c.beginPath();
          c.moveTo(left, y);
          c.bezierCurveTo(middle + 4, y, middle - 4, line.at(from), from, line.at(from));
          c.lineWidth = 3;
          c.stroke();
        }
        if (time >= t.from) {
          c.beginPath();
          line.trace(c, from, to);
          c.lineWidth = 6;
          c.stroke();
        }
        if (time > t.from && time < t.to) slub(c, (x) => (x < from ? null : { x, y: line.at(x) }), to, 15, 40);
      } else {
        c.beginPath();
        c.arc(from, 12, 5, 0, 7);
        c.fill();
      }
      if (time >= t.to) {
        const text = c.measureText(t.says).width;
        c.fillText(t.says, line ? Math.max(4, to - text) : from + 12, line ? line.y - 10 : 17);
      }
      last = t;
    }
  }
}

export const cases = (root) => [...root.querySelectorAll('.case')].map((el, i) => new Play(el, plays[i]));
