// A Stage is a canvas with moving parts. It only moves while it is on screen,
// in steps of fixed length so that threads behave the same at any frame rate.
// For visitors who prefer reduced motion it skips to where a movement ends.

const STEPS = 120; // per second
const quiet = matchMedia('(prefers-reduced-motion: reduce)');
export const still = () => quiet.matches;

const stages = new Set();
const moving = new Set();
const hand = { x: -1e4, y: -1e4, dx: 0, dy: 0, moved: false };
let before = 0;
let frame = 0;

addEventListener('pointermove', (e) => {
  if (hand.moved || hand.x > -1e4) {
    hand.dx += e.clientX - hand.x;
    hand.dy += e.clientY - hand.y;
  }
  Object.assign(hand, { x: e.clientX, y: e.clientY, moved: true });
}, { passive: true });
for (const gone of ['pointercancel', 'blur']) addEventListener(gone, () => Object.assign(hand, { x: -1e4, y: -1e4, dx: 0, dy: 0 }));
document.documentElement.addEventListener('pointerleave', () => Object.assign(hand, { x: -1e4, y: -1e4, dx: 0, dy: 0 }));
quiet.addEventListener('change', () => stages.forEach((s) => s.change()));

function run(now) {
  const passed = Math.min(now - before, 60) / 1000;
  before = now;
  for (const s of moving) s.move(passed);
  Object.assign(hand, { dx: 0, dy: 0, moved: false });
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
    Object.assign(this, { canvas, tick, draw, arrange: layout, density, due: 0, visible: false, ready: false });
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
      before = performance.now();
      frame = requestAnimationFrame(run);
    }
  }

  move(passed) {
    if (!this.ready) return;
    if (still()) {
      moving.delete(this);
      return;
    }
    const box = this.canvas.getBoundingClientRect();
    this.due += passed * STEPS;
    const steps = Math.floor(this.due);
    if (!steps) return;
    this.due -= steps;
    const near = { x: hand.x - box.left, y: hand.y - box.top, dx: hand.dx / steps, dy: hand.dy / steps };
    let alive = false;
    for (let i = 0; i < steps; i++) alive = this.tick(near) !== false || alive;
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
