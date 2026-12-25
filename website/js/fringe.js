import { Stage } from './stage.js';
import { Thread, palette } from './thread.js';

const POINTS = 7;

// Fringe is the end of the warp below a cloth: threads that hang loose and give
// way to the hand. They are short above the text and get longer beyond it.
export class Fringe {
  constructor(canvas, text) {
    this.text = text;
    this.threads = [];
    this.time = 0;
    this.stage = new Stage(canvas, {
      layout: (width, height) => this.place(width, height),
      tick: (hand) => this.sway(hand),
      draw: (c) => this.paint(c),
    });
  }

  place(width, height) {
    const pitch = width < 640 ? 6 : 9;
    const clear = Math.min(this.text.getBoundingClientRect().right - this.stage.canvas.getBoundingClientRect().left, width - 60);
    this.threads = Array.from({ length: Math.ceil(width / pitch) }, (_, i) => {
      const x = i * pitch + 1.5;
      const thread = new Thread(POINTS);
      // The lengths are uneven, but the same on every visit.
      const chance = Math.abs(Math.sin(i * 12.9898) * 43758.5453) % 1;
      const free = Math.max(0, x - clear) / (width - clear);
      thread.length = 18 + 22 * chance + (height - 70) * free ** 1.2 * (0.62 + 0.38 * chance);
      thread.head = { x, y: 0 };
      thread.lay(thread.head, { x, y: thread.length });
      return thread;
    });
  }

  sway(hand) {
    this.time += 1 / 120;
    for (const t of this.threads) {
      const x = t.head.x;
      const air = 0.004 * Math.sin(this.time * 0.9 + x * 0.006) + 0.003 * Math.sin(this.time * 2.3 - x * 0.017);
      for (let i = 1; i < POINTS; i++) {
        t.nudge(i, air * i, 0);
        if (!hand || Math.abs(hand.x - t.x[i]) > 60 || Math.abs(hand.y - t.y[i]) > 60) continue;
        const near = 1 - Math.hypot(hand.x - t.x[i], hand.y - t.y[i]) / 60;
        if (near > 0) t.nudge(i, hand.dx * near * 0.3, hand.dy * near * 0.12);
      }
      t.move(t.length / (POINTS - 1), { drag: 0.982, rounds: 3 });
    }
  }

  paint(c) {
    c.beginPath();
    for (const t of this.threads) t.trace(c);
    c.lineWidth = 1.8;
    c.lineCap = 'round';
    c.strokeStyle = palette.paper;
    c.stroke();
  }
}
