import { curve, measure, slub } from './line.js';
import { Stage, still } from './stage.js';
import { Thread, fray, palette } from './thread.js';

const POINTS = 22;

// Punch is a request in front of a punched card, as on a Jacquard loom. A field
// that fits the schema finds a hole and its thread runs through. One that does
// not is stopped, and then nothing is sent.
export class Punch {
  constructor(root) {
    this.root = root;
    this.title = root.querySelector('.answer b');
    this.text = root.querySelector('.answer ul');
    this.fields = [...root.querySelectorAll('.value')].map((button) => {
      const field = { button, good: true, thread: new Thread(POINTS), open: 1, caught: 1 };
      button.addEventListener('click', () => this.toggle(field));
      return field;
    });
    this.sent = 1; // how much of the way behind the card is there
    this.time = 0;
    this.stage = new Stage(root.querySelector('canvas'), {
      layout: (w) => this.place(w),
      tick: () => this.tick(),
      draw: (c) => this.draw(c),
    });
  }

  toggle(field) {
    field.good = !field.good;
    const { button, thread } = field;
    button.textContent = field.good ? button.dataset.good : button.dataset.bad;
    button.classList.toggle('bad', !field.good);
    this.tie(field);
    if (field.good) field.caught = 0;
    else thread.tail = null;
    this.answer();
    this.stage.change();
  }

  // tie starts a field's thread where its line ends.
  tie(field) {
    const line = document.createRange();
    line.selectNodeContents(field.button.parentElement);
    const box = line.getBoundingClientRect();
    const origin = this.stage.canvas.getBoundingClientRect();
    const y = (box.top + box.bottom) / 2 - origin.top + 1;
    field.from = field.thread.head = { x: box.right - origin.left + 12, y };
    field.hole = { x: this.card.x + this.card.width / 2, y };
    field.length = (field.hole.x - field.from.x) / (POINTS - 1);
  }

  // answer says what Loom would.
  answer() {
    const bad = this.fields.filter((f) => !f.good).map((f) => f.button.dataset);
    this.title.textContent = bad.length ? 'Nothing was sent' : 'Sent to the provider';
    const lines = bad.length ? bad.map((d) => `${d.field}: ${d.says}`) : ['POST /v1/messages'];
    this.text.replaceChildren(...lines.map((line) => {
      const li = document.createElement('li');
      li.textContent = line;
      return li;
    }));
  }

  place(width) {
    const origin = this.stage.canvas.getBoundingClientRect();
    const at = (el) => {
      const box = el.getBoundingClientRect();
      return { left: box.left - origin.left, right: box.right - origin.left, top: box.top - origin.top, bottom: box.bottom - origin.top, y: (box.top + box.bottom) / 2 - origin.top };
    };
    const call = at(this.root.querySelector('.call'));
    const answer = at(this.root.querySelector('.answer'));
    this.narrow = answer.top >= call.bottom - 4;
    const room = answer.left - call.right;
    const wide = this.narrow ? 46 : Math.min(92, room * 0.4);
    const x = this.narrow ? width - 84 : call.right + room * 0.42;
    this.card = { x: x - wide / 2, y: call.top + 8, width: wide, height: call.bottom - call.top - 16 };
    this.goal = this.narrow ? { x: width - 26, y: answer.top - 14 } : { x: answer.left - 26, y: answer.y };
    for (const f of this.fields) {
      this.tie(f);
      f.thread.tail = f.good ? f.hole : null;
      f.thread.lay(f.from, f.hole);
    }
  }

  tick() {
    this.time += 1 / 120;
    const passing = this.fields.every((f) => f.good && f.caught === 1);
    this.sent += ((passing ? 1 : 0) - this.sent) * (passing ? 0.05 : 0.09);
    for (const f of this.fields) {
      f.open += ((f.good ? 1 : 0) - f.open) * 0.07;
      const { thread } = f;
      const last = POINTS - 1;
      if (f.good && f.caught < 1) {
        // The end finds its way back into the hole.
        f.caught = Math.min(1, f.caught + 1 / 66);
        const eager = f.caught ** 2;
        thread.x[last] += (f.hole.x - thread.x[last]) * eager;
        thread.y[last] += (f.hole.y - thread.y[last]) * eager;
        if (f.caught === 1) thread.tail = f.hole;
      }
      const taut = thread.tail !== null;
      thread.move(f.length * (taut ? 0.6 : Math.min(0.62, 84 / (f.hole.x - f.from.x))), { weight: taut ? 0 : 0.8, drag: taut ? 0.99 : 0.984, rounds: 12 });
    }
    return true;
  }

  // ways are the two halves of a field's way to the provider: up to the card,
  // and from there on.
  ways({ thread, hole }) {
    const { goal } = this;
    const { x, y } = thread;
    const [a, b] = this.narrow
      ? [{ x: goal.x + 12, y: hole.y }, { x: goal.x, y: hole.y + 20 }]
      : [{ x: hole.x + (goal.x - hole.x) * 0.55, y: hole.y }, { x: hole.x + (goal.x - hole.x) * 0.5, y: goal.y }];
    return [Array.from(x, (px, i) => ({ x: px, y: y[i] })), [hole, ...curve(hole, a, b, goal, 24)]];
  }

  draw(c) {
    const { card } = this;
    c.lineCap = 'round';
    c.lineJoin = 'round';
    for (const f of this.fields) this.behind(c, f);
    c.beginPath();
    c.roundRect(card.x, card.y, card.width, card.height, 5);
    c.fillStyle = palette.haze;
    c.fill();
    // The small holes are for the cord that ties one card to the next.
    c.fillStyle = palette.paper;
    for (const [x, y] of [[0.2, 12], [0.8, 12], [0.2, card.height - 12], [0.8, card.height - 12]]) {
      c.beginPath();
      c.arc(card.x + card.width * x, card.y + y, 3, 0, 7);
      c.fill();
    }
    for (const f of this.fields) {
      c.beginPath();
      c.arc(f.hole.x, f.hole.y, 12, 0, 7);
      c.lineWidth = 2;
      c.strokeStyle = palette.dusk;
      c.setLineDash(f.open < 0.5 ? [3, 5] : []);
      c.stroke();
      c.setLineDash([]);
      c.beginPath();
      c.arc(f.hole.x, f.hole.y, 12 * Math.max(0, f.open), 0, 7);
      c.fillStyle = palette.paper;
      c.fill();
    }
    for (const f of this.fields) {
      c.beginPath();
      f.thread.trace(c);
      c.lineWidth = 3;
      c.strokeStyle = f.good ? palette.sapphire : palette.night;
      c.stroke();
      if (f.good) continue;
      c.beginPath();
      fray(c, f.thread, POINTS - 1, POINTS - 2);
      c.lineWidth = 1.2;
      c.stroke();
    }
    if (this.sent > 0.9 && !still()) {
      // All fields reach the card together, and then the provider.
      const share = ((this.time / 1.9) % 1) * 2.4;
      for (const f of this.fields) this.pulse(c, f, share);
    }
  }

  behind(c, f) {
    c.beginPath();
    for (const { x, y } of this.ways(f)[1]) c.lineTo(x, y);
    c.lineWidth = 3;
    c.strokeStyle = this.sent > 0.5 ? palette.sapphire : palette.haze;
    c.setLineDash(this.sent > 0.5 ? [] : [2, 9]);
    c.stroke();
    c.setLineDash([]);
  }

  // pulse shows a request on its way. It passes below the card.
  pulse(c, f, share) {
    const [front, back] = this.ways(f).map(measure);
    slub(c, front.at, share * front.length, 9, 40, palette.sapphire);
    c.save();
    c.beginPath();
    c.rect(this.card.x + this.card.width, 0, 1e4, 1e4);
    c.clip();
    slub(c, back.at, (share - 1) * back.length, 9, 40, palette.sapphire);
    c.restore();
  }
}
