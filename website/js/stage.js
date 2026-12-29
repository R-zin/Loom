// A Stage is a canvas with moving parts. It only moves while it is on screen,
// in steps of fixed length so that threads behave the same at any frame rate.
// For visitors who prefer reduced motion it skips to where a movement ends.

const STEPS = 120; // per second
const quiet = matchMedia('(prefers-reduced-motion: reduce)');
let calm = quiet.matches; // Chrome does not report a change that somebody has read before
export const still = () => calm;

const stages = new Set();
const moving = new Set();
const nowhere = { x: -1e4, y: -1e4, dx: 0, dy: 0 };
const hand = { ...nowhere };
let before = 0;
let due = 0; // the steps to make, and the part of one that is left over
let frame = 0;

addEventListener('pointermove', (e) => {
  if (hand.x > -1e4) {
    hand.dx += e.clientX - hand.x;
    hand.dy += e.clientY - hand.y;
  }
  Object.assign(hand, { x: e.clientX, y: e.clientY });
}, { passive: true });
const leave = () => Object.assign(hand, nowhere);
for (const gone of ['pointercancel', 'blur']) addEventListener(gone, leave);
document.documentElement.addEventListener('pointerleave', leave);
quiet.addEventListener('change', () => {
  calm = quiet.matches;
  for (const s of stages) {
    s.show(s.visible);
    s.change();
  }
});

function run(now) {
  due += (Math.min(now - before, 60) / 1000) * STEPS;
  before = now;
  const steps = Math.floor(due);
  if (steps > 0) {
    due -= steps;
    for (const s of moving) s.move(steps);
    Object.assign(hand, { dx: 0, dy: 0 });
  }
  frame = moving.size ? requestAnimationFrame(run) : 0;
}

const seen = new IntersectionObserver((entries) => {
  for (const e of entries) e.target.stage.show(e.isIntersecting);
}, { rootMargin: '80px' });

export class Stage {
  // layout(width, height) places the parts, in CSS pixels. tick(hand) moves them
  // by one step; hand is the pointer relative to the canvas and what it moved.
  // draw(context) paints them; it is skipped while tick returns false.
  constructor(canvas, { layout, tick, draw, density = 2, flat = true }) {
    Object.assign(this, { canvas, tick, draw, arrange: layout, density, visible: false, ready: false });
    this.context = flat && canvas.getContext('2d');
    canvas.stage = this;
    stages.add(this);
    new ResizeObserver(() => this.resize()).observe(canvas);
    seen.observe(canvas);
  }

  resize() {
    const { clientWidth: width, clientHeight: height } = this.canvas;
    if (!width || !height) return;
    const scale = Math.min(devicePixelRatio || 1, this.density);
    if (width === this.width && height === this.height && scale === this.scale) return;
    Object.assign(this, { width, height, scale });
    this.canvas.width = Math.round(width * scale);
    this.canvas.height = Math.round(height * scale);
    this.arrange?.(width, height, scale);
    this.ready = true;
    this.change();
  }

  // change says that something else than time has altered the picture.
  change() {
    if (!this.ready) return;
    if (still()) for (let i = 0; i < 4 * STEPS; i++) this.tick(null);
    this.paint();
  }

  show(visible) {
    this.visible = visible;
    if (visible && !still()) moving.add(this);
    else moving.delete(this);
    if (moving.size && !frame) {
      Object.assign(hand, { dx: 0, dy: 0 });
      before = performance.now();
      frame = requestAnimationFrame(run);
    }
  }

  move(steps) {
    if (!this.ready) return;
    const box = this.canvas.getBoundingClientRect();
    const near = { dx: hand.dx / steps, dy: hand.dy / steps };
    let alive = false;
    for (let left = steps - 1; left >= 0; left--) {
      near.x = hand.x - box.left - near.dx * left;
      near.y = hand.y - box.top - near.dy * left;
      alive = this.tick(near) !== false || alive;
    }
    if (alive) this.paint();
  }

  paint() {
    if (this.context) {
      this.context.setTransform(this.scale, 0, 0, this.scale, 0, 0);
      this.context.clearRect(0, 0, this.width, this.height);
    }
    this.draw(this.context);
  }
}
