import { Line } from './line.js';
import { Stage, still } from './stage.js';
import { palette } from './thread.js';
import { PAST } from './traffic.js';

const forms = { ready: 'taut', limited: 'slack', failing: 'cut' };
const words = { ready: 'Ready', limited: 'Rate limited', failing: 'Failing' };
const colors = { taut: palette.sapphire, slack: palette.dusk, cut: palette.night };

// Watch shows the keys of this page as Loom's console would: what each of them
// went through in the last two minutes, with now at the right.
export class Watch {
  constructor(root, traffic) {
    this.rows = [...root.querySelectorAll('.row')];
    const title = root.querySelector('h2');
    this.rows.forEach((row, i) => {
      const key = traffic.keys[i];
      const past = traffic.past.get(key.name);
      const line = new Line();
      const state = row.querySelector('.state');
      const canvas = row.querySelector('canvas');
      const tip = row.querySelector('.tip');
      let gutter = 0;
      const x = (time) => (line.width - gutter) * (1 - (Date.now() - time) / PAST);
      const stage = new Stage(canvas, {
        layout: (width) => {
          line.place(width, 12);
          gutter = parseFloat(getComputedStyle(row).paddingRight);
        },
        tick: (hand) => {
          line.tick(hand);
          return true;
        },
        draw: (c) => {
          const now = x(Date.now());
          line.stretches = past.map((s, n) => ({
            form: forms[s.state],
            from: x(s.from),
            // A resting key hangs until the moment it comes back.
            to: n < past.length - 1 ? x(s.to) : s.state === 'limited' ? x(key.until) : now,
            grown: s.state === 'failing' ? Math.min(1, (now - x(s.from)) / 24) : 1,
          }));
          line.draw(c, colors, now);
          this.mark(c, now, line.at(now), traffic.pool.state(key, Date.now()));
        },
      });
      traffic.watch((r) => {
        const text = traffic.words(key, r.at);
        if (state.textContent !== text) {
          state.textContent = text;
          if (still()) stage.change();
        }
        if (traffic.count.cut && title.textContent !== title.dataset.seen && canvas.getBoundingClientRect().top > innerHeight) {
          title.textContent = title.dataset.seen;
        }
      });
      row.addEventListener('pointermove', (e) => {
        const time = Date.now() - PAST * (1 - e.clientX / (line.width - gutter));
        const then = past.find((s) => s.from <= time && time <= s.to + 200);
        tip.hidden = !then;
        if (!then) return;
        tip.textContent = `${Math.round((Date.now() - time) / 1000)} s ago: ${words[then.state]}`;
        tip.style.left = `${Math.min(Math.max(e.clientX, 90), line.width - 90)}px`;
      });
      row.addEventListener('pointerleave', () => { tip.hidden = true; });
    });
  }

  // mark is the state at the end of the thread, told by its shape.
  mark(c, x, y, state) {
    c.beginPath();
    c.lineWidth = 3;
    if (state === 'failing') {
      c.moveTo(x - 5, y - 5);
      c.lineTo(x + 5, y + 5);
      c.moveTo(x + 5, y - 5);
      c.lineTo(x - 5, y + 5);
      c.strokeStyle = palette.night;
      c.stroke();
      return;
    }
    c.arc(x, y, state === 'ready' ? 6.5 : 6, 0, 7);
    c.fillStyle = state === 'ready' ? palette.sapphire : palette.paper;
    c.fill();
    c.strokeStyle = state === 'ready' ? palette.sapphire : palette.dusk;
    if (state !== 'ready') c.stroke();
  }
}
