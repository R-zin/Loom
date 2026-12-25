import { Fringe } from './fringe.js';
import { Stage, still } from './stage.js';
import { Thread, fray, palette, pluck, spun } from './thread.js';
import { Weaving, yarns } from './weaving.js';

const POINTS = 30;
const STUMP = 38; // what is left of a cut thread at the cloth's side, in pixels

// Lead is the thread from a key to the cloth: a level stretch that can be
// plucked and cut, and a bend from there to the row being woven.
class Lead {
  constructor(yarn) {
    this.yarn = yarn;
    this.thread = new Thread(POINTS);
    this.pull = 0.5; // its own length as a share of the way it spans
    this.state = 'ready';
    this.tying = 0;
    this.knots = [];
    this.run = 0;
    this.sewn = { y: 0, v: 0, goal: 0 }; // where it goes into the cloth
  }

  place(from, to) {
    Object.assign(this, { from, to, span: Math.abs(to.x - from.x) });
    this.thread.head = from;
    this.thread.tail = to;
    this.thread.lay(from, to);
  }

  // use shows that a request came this way and went into the cloth at a height.
  use(height) {
    this.sewn.goal = height;
    if (this.state !== 'ready' || still()) return;
    for (const i of [POINTS - 4, POINTS - 3]) this.thread.nudge(i, 0, -1.5);
  }

  cut(x) {
    const at = Math.round(((x - this.from.x) / (this.to.x - this.from.x)) * (POINTS - 1));
    this.thread.gap = Math.min(Math.max(at, 6), POINTS - 8);
    this.state = 'cut';
    this.tying = 0;
  }

  // twitch shows that a request came to a thread that is cut.
  twitch() {
    if (still()) return;
    for (let i = this.thread.gap + 1; i < POINTS - 1; i++) this.thread.nudge(i, 2.4, -2.2);
  }

  slacken() {
    this.state = 'slack';
  }

  mend() {
    if (this.state === 'cut' && this.thread.gap >= 0) this.tying = 1;
    this.state = 'ready';
  }

  tick(hand) {
    const { thread, span, from, to, sewn } = this;
    sewn.v = (sewn.v + (sewn.goal - sewn.y) * 0.016) * 0.78;
    sewn.y += sewn.v;
    const step = span / (POINTS - 1);
    let options = { weight: 0, rounds: 10, drag: 0.992 };
    let goal = 0.5;
    if (thread.gap >= 0) {
      // One end whips back out of the page, the other hangs from its guide.
      options = { weight: 1, rounds: 14, drag: 0.984, behind: Math.min(step * 0.6, STUMP / (POINTS - 2 - thread.gap)) };
      goal = 0.3;
      if (this.tying) {
        // Both ends are led to where the knot will be.
        this.tying++;
        const i = thread.gap;
        const x = from.x + ((to.x - from.x) * (i + 0.5)) / (POINTS - 1);
        const eager = Math.min(1, this.tying / 70) ** 2;
        for (const end of [i, i + 1]) {
          thread.x[end] += (x - thread.x[end]) * eager;
          thread.y[end] += (from.y - 10 * (1 - eager) - thread.y[end]) * eager;
        }
        if (this.tying > 74) {
          this.knots.push(i);
          if (this.knots.length > 4) this.knots.shift();
          thread.gap = -1;
          this.tying = 0;
        }
      }
    } else if (this.state === 'slack') {
      options = { weight: 0.22, rounds: 14, drag: 0.985 };
      goal = 1;
    }
    this.pull += (goal - this.pull) * (goal > this.pull ? 0.06 : 0.2);
    pluck(thread, hand, from.y);
    if (this.state === 'ready') this.run += 0.35;
    return thread.move(step * this.pull, options);
  }
}

// write puts the headline on the cloth, as large as it fits.
function write(c, width, height) {
  const lines = width < 640 ? ['One key', 'fails.', 'Nobody', 'notices.'] : ['One key fails.', 'Nobody notices.'];
  const set = (size) => {
    c.font = `700 ${size}px "Familjen Grotesk"`;
    c.letterSpacing = `${-0.015 * size}px`;
  };
  set(100);
  const widest = Math.max(...lines.map((l) => c.measureText(l).width)) / 100;
  const side = Math.max(14, width * 0.04);
  const size = Math.min((width - 2 * side) / widest, (height * 0.86) / (0.96 * lines.length));
  set(size);
  const top = (height - size * (0.96 * lines.length - 0.12)) / 2;
  lines.forEach((l, i) => c.fillText(l, side, top + size * (0.7 + 0.96 * i)));
}

export class Hero {
  constructor(root, traffic, say) {
    Object.assign(this, { root, traffic, say, buttons: [...root.querySelectorAll('.key')] });
    this.names = this.buttons.map((b) => b.querySelector('b').textContent);
    this.box = root.querySelector('.cloth');
    this.story = root.querySelector('.story');
    this.invitation = [...this.story.childNodes];
    this.leads = yarns.map((y) => new Lead(y));
    try {
      this.weaving = new Weaving(this.box.querySelector('canvas'), traffic, { write });
    } catch {
      this.box.classList.add('plain'); // the headline is still there as text
    }

    this.threads = new Stage(root.querySelector('.threads'), {
      layout: (w) => this.place(w),
      tick: (hand) => this.pull(hand),
      draw: (c) => this.paint(c),
    });
    if (this.weaving) new Fringe(root.querySelector('.fringe'), root.querySelector('.lead p'));
    this.buttons.forEach((b, i) => b.addEventListener('click', (e) => this.cut(i, e)));
    traffic.watch((r) => this.carry(r));
  }

  // place finds where the threads run: level from the edge of the page to the
  // side of the cloth, or on a small screen from the right to the left margin.
  place(width) {
    const origin = this.threads.canvas.getBoundingClientRect();
    const cloth = this.box.getBoundingClientRect();
    this.narrow = cloth.left - origin.left < 200;
    this.edge = { x: cloth.left - origin.left, y: cloth.top - origin.top };
    this.leads.forEach((lead, i) => {
      const y = this.buttons[i].getBoundingClientRect().bottom - origin.top - 4;
      if (this.narrow) lead.place({ x: width + 4, y }, { x: 20 - 6 * i, y });
      else lead.place({ x: -4, y }, { x: this.edge.x - 96, y });
    });
    for (const lead of this.leads) lead.sewn.y = lead.sewn.goal = this.height();
  }

  // height is where the row being woven is.
  height() {
    return this.edge.y + (this.weaving?.height() ?? 20);
  }

  // carry shows what one request meant for the threads.
  carry(result) {
    const { traffic } = this;
    for (const a of result.attempts) {
      const lead = this.leads[this.names.indexOf(a.key)];
      if (a.status === 200) lead.use(this.height());
      else if (lead.state === 'cut') lead.twitch();
    }
    traffic.keys.forEach((k, i) => {
      const state = traffic.pool.state(k, result.at);
      const lead = this.leads[i];
      if (state === 'limited' && lead.state === 'ready') lead.slacken();
      if (state === 'ready' && (lead.state === 'slack' || (lead.state === 'cut' && !traffic.broken.has(k.name)))) {
        if (lead.state === 'cut') {
          this.tell(`${k.name} works again.`);
          this.say(`${k.name} works again.`);
          this.buttons[i].removeAttribute('aria-disabled');
        }
        lead.mend();
      }
      this.label(i, traffic.words(k, result.at));
    });
    if (result.attempts.some((a) => a.status !== 200) || result.status !== 200) this.explain(result);
    if (still()) this.threads.change();
  }

  label(i, words) {
    const state = this.buttons[i].querySelector('.state');
    if (state.textContent !== words) state.textContent = words;
  }

  // explain tells what became of a request that did not go straight through.
  explain({ status, attempts, retryAfter }) {
    const done = attempts.map((a) => {
      const what = { 200: 'answered with 200', 429: 'was rate limited with 429', 503: 'failed with 503' }[a.status];
      return `${a.key} ${what}.`;
    });
    if (status !== 200) done.push(`No key is left. Loom answers with ${status}${retryAfter ? ' and says when to try again' : ''}. Now somebody notices.`);
    this.tell(done.join(' '));
  }

  // tell shows what happened, once the visitor has taken part, and goes back to
  // the invitation after a while.
  tell(text) {
    if (!this.traffic.count.cut) return;
    this.story.textContent = text;
    clearTimeout(this.telling);
    this.telling = setTimeout(() => this.story.replaceChildren(...this.invitation), 15_000);
  }

  cut(i, event) {
    const lead = this.leads[i];
    if (lead.state === 'cut') return;
    const canvas = this.threads.canvas.getBoundingClientRect();
    const middle = lead.from.x + (lead.to.x - lead.from.x) * 0.6;
    lead.cut(event.detail ? event.clientX - canvas.left : middle);
    this.traffic.cut(this.names[i]);
    this.buttons[i].setAttribute('aria-disabled', 'true');
    this.weaving?.cloth.push(0, this.weaving.height(), 2.6, 70);
    this.say(`The thread of ${this.names[i]} is cut. Its requests go to the other keys.`);
    if (still()) this.threads.change();
  }

  pull(hand) {
    const running = this.weaving && !this.weaving.ready;
    for (const lead of this.leads) {
      if (running && lead.state === 'ready') lead.use(this.height());
      lead.tick(hand);
    }
    return true;
  }

  paint(c) {
    const { edge } = this;
    for (const { thread, to, yarn, run, knots, sewn } of this.leads) {
      // The guide that the thread runs through.
      c.beginPath();
      c.arc(to.x, to.y, 6.5, 0, 7);
      c.lineWidth = 2;
      c.strokeStyle = palette.paper;
      c.stroke();
      c.beginPath();
      thread.trace(c);
      if (this.narrow) {
        c.arcTo(to.x - 6, to.y, to.x - 6, sewn.y, 6);
        c.arcTo(to.x - 6, sewn.y, edge.x, sewn.y, 6);
        c.lineTo(edge.x + 1, sewn.y);
      } else {
        const bend = (edge.x - to.x) * 0.5;
        c.bezierCurveTo(to.x + bend, to.y, edge.x - bend, sewn.y, edge.x + 1, sewn.y);
      }
      spun(c, yarn, 3, -run);
      if (thread.gap >= 0) {
        c.beginPath();
        fray(c, thread, thread.gap, thread.gap - 1);
        fray(c, thread, thread.gap + 1, thread.gap + 2);
        c.lineWidth = 1;
        c.stroke();
      }
      c.fillStyle = yarn[0];
      for (const k of knots) {
        c.beginPath();
        c.ellipse(thread.x[k], thread.y[k], 5, 4, 0, 0, 7);
        c.fill();
      }
    }
  }
}
