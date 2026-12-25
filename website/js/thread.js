// Threads that hang, swing and snap: points that keep their momentum, tied to
// their neighbours at a certain distance.

export const palette = {
  paper: '#fdfdfd',
  haze: '#a8c4ec',
  dusk: '#5379ae',
  sapphire: '#0474c4',
  deep: '#06457f',
  spruce: '#2c444c',
  night: '#262b40',
};

const GRAVITY = 0.11; // pixels per step, per step

export class Thread {
  constructor(count) {
    this.count = count;
    for (const axis of ['x', 'y', 'px', 'py']) this[axis] = new Float64Array(count);
    this.gap = -1; // where the thread is cut: after this point
    this.head = null; // {x, y}: what the first point is tied to
    this.tail = null;
  }

  // lay stretches the thread out between two places.
  lay(a, b) {
    for (let i = 0; i < this.count; i++) {
      const t = i / (this.count - 1);
      this.x[i] = this.px[i] = a.x + (b.x - a.x) * t;
      this.y[i] = this.py[i] = a.y + (b.y - a.y) * t;
    }
  }

  nudge(i, dx, dy) {
    this.px[i] -= dx;
    this.py[i] -= dy;
  }

  // move advances one step. length is the thread's own length between two
  // points: it resists being stretched beyond it, and not being bunched up.
  // Behind a cut it may have another.
  move(length, { weight = 1, drag = 0.985, rounds = 10, behind = length } = {}) {
    const { x, y, px, py, count } = this;
    let most = 0;
    for (let i = 0; i < count; i++) {
      const vx = (x[i] - px[i]) * drag;
      const vy = (y[i] - py[i]) * drag + GRAVITY * weight;
      px[i] = x[i];
      py[i] = y[i];
      x[i] += vx;
      y[i] += vy;
    }
    for (let round = 0; round < rounds; round++) {
      this.tie();
      for (let i = 0; i < count - 1; i++) {
        if (i === this.gap) continue;
        const dx = x[i + 1] - x[i];
        const dy = y[i + 1] - y[i];
        const d = Math.hypot(dx, dy);
        const own = this.gap >= 0 && i > this.gap ? behind : length;
        if (d <= own) continue;
        const f = (d - own) / d / 2;
        x[i] += dx * f;
        y[i] += dy * f;
        x[i + 1] -= dx * f;
        y[i + 1] -= dy * f;
      }
    }
    this.tie();
    for (let i = 0; i < count; i++) most = Math.max(most, Math.abs(x[i] - px[i]) + Math.abs(y[i] - py[i]));
    return most > 0.004;
  }

  tie() {
    if (this.head) {
      this.x[0] = this.head.x;
      this.y[0] = this.head.y;
    }
    if (this.tail) {
      this.x[this.count - 1] = this.tail.x;
      this.y[this.count - 1] = this.tail.y;
    }
  }

  // trace adds the thread to the current path, as one line or two.
  trace(c, from = 0, to = this.count - 1) {
    const { x, y } = this;
    c.moveTo(x[from], y[from]);
    for (let i = from + 1; i <= to; i++) {
      if (i === this.gap + 1 && this.gap >= 0) {
        c.lineTo(x[i - 1], y[i - 1]);
        c.moveTo(x[i], y[i]);
      } else if (i === to || i === this.gap) {
        c.lineTo(x[i], y[i]);
      } else {
        c.quadraticCurveTo(x[i], y[i], (x[i] + x[i + 1]) / 2, (y[i] + y[i + 1]) / 2);
      }
    }
  }
}

// fray adds the loose fibres at a cut end: point i, coming from point j.
export function fray(c, thread, i, j) {
  const angle = Math.atan2(thread.y[i] - thread.y[j], thread.x[i] - thread.x[j]);
  for (const turn of [-0.5, 0, 0.45]) {
    c.moveTo(thread.x[i], thread.y[i]);
    c.lineTo(thread.x[i] + 8 * Math.cos(angle + turn), thread.y[i] + 8 * Math.sin(angle + turn));
  }
}

// pluck lets the hand carry the points of a level thread along while it is
// close to where the thread belongs. Moving on lets go of it. A quick hand may
// be past the thread within a step, and then pulls it as far as it reaches. It
// grips more of a long thread, which would hardly move otherwise.
export function pluck(thread, hand, y, reach = 13) {
  if (!hand) return;
  const now = hand.y - y;
  const before = now - hand.dy;
  if (Math.min(now, before) > reach || Math.max(now, before) < -reach) return;
  const goal = y + Math.min(Math.max(now, -reach), reach);
  const grip = Math.abs(now) > reach ? 0.8 : 0.35;
  const wide = Math.max(70, Math.abs(thread.tail.x - thread.head.x) * 0.15);
  for (let i = 1; i < thread.count - 1; i++) {
    const near = 1 - Math.abs(thread.x[i] - hand.x) / wide;
    if (near > 0) thread.y[i] += (goal - thread.y[i]) * near * near * grip;
  }
}

// spun strokes the current path as yarn. The second color of a marled yarn runs
// along with it by offset.
export function spun(c, yarn, width, offset = 0) {
  c.lineWidth = width;
  c.lineCap = 'round';
  c.lineJoin = 'round';
  c.strokeStyle = yarn[0];
  c.stroke();
  if (yarn[1] === yarn[0]) return;
  c.lineCap = 'butt';
  c.strokeStyle = yarn[1];
  c.setLineDash([5, 5]);
  c.lineDashOffset = offset;
  c.stroke();
  c.setLineDash([]);
}
