import { Stage, still } from './stage.js';
import { palette } from './thread.js';

// A card is measured in columns of holes, each as wide as a letter.
const WIDE = 44; // the card
const TEXT = 4; // from its left edge to the first letter
const ROWS = 3.6; // from its upper edge to the first row of holes
const LACE = { x: 1.9, y: 1.2 }; // from a corner to where the cord goes through
const HOLE = 0.31; // the radius of a hole

const GRAVITY = 0.11; // pixels per step, per step
const ABOVE = 60; // the canvas begins this far above the chain, in pixels
const THICK = 5; // from one card to the next in a folded chain, in pixels
const REST = 270; // steps from a download to the end of the old chain

// Deck is the skill as a chain of punched cards, which is how a Jacquard loom was
// told what to weave. Each card is a chapter, and its holes are the letters above
// them, in ASCII. The chain can be pulled. Whoever downloads the skill takes it
// along: it falls and folds up, and another one is let down.
export class Deck {
  // edge tells how far the edge that the chain hangs from is from its place.
  constructor(root, download, edge) {
    this.root = root;
    this.edge = edge;
    this.cards = [...root.querySelectorAll('a')].map((link) => ({ link, text: link.textContent, points: [{}, {}, {}, {}] }));
    this.points = this.cards.flatMap((card) => card.points);
    this.light = { card: this.cards[0], column: -4 };
    this.shown = false;
    this.falling = 0; // steps since the last download, while its chain is there
    this.stage = new Stage(root.querySelector('canvas'), {
      layout: () => this.place(),
      tick: (hand) => this.tick(hand),
      draw: (c) => this.draw(c),
    });
    for (const card of this.cards) this.grip(card);
    download.addEventListener('click', () => this.drop());
    // The chain is let down when it comes into view. If it is in view from the
    // start, it hangs there already.
    let early = true;
    new IntersectionObserver(([{ isIntersecting }], observer) => {
      root.classList.add('drawn');
      if (isIntersecting || still()) {
        observer.disconnect();
        this.stage.resize();
        if (early) this.lay();
        else this.fold();
        this.shown = true;
        this.stage.change();
      }
      early = false;
    }, { rootMargin: '0px 0px -25%' }).observe(root);
  }

  // grip lets a card be pulled. The card is a link too, and a pull is no click.
  grip(card) {
    const { link } = card;
    let from = null;
    let pulled = false;
    const at = (e) => {
      const box = this.stage.canvas.getBoundingClientRect();
      return { x: e.clientX - box.left, y: e.clientY - box.top };
    };
    link.draggable = false;
    link.addEventListener('pointerdown', (e) => {
      pulled = false;
      if (e.button || !this.shown || this.falling || still()) return;
      from = at(e);
      this.held = { card, spot: this.pose(card).inverse().transformPoint(from), to: from };
      link.setPointerCapture(e.pointerId);
    });
    link.addEventListener('pointermove', (e) => {
      if (!from) return;
      const to = at(e);
      pulled ||= Math.hypot(to.x - from.x, to.y - from.y) > 6;
      if (this.held) this.held.to = to;
      this.root.classList.toggle('held', pulled);
    });
    for (const end of ['pointerup', 'pointercancel']) {
      link.addEventListener(end, () => {
        from = this.held = null;
        this.root.classList.remove('held');
      });
    }
    link.addEventListener('click', (e) => { if (pulled && e.detail) e.preventDefault(); });
    link.addEventListener('focus', () => { this.light = { card, column: -1 }; });
  }

  place() {
    const origin = this.stage.canvas.getBoundingClientRect();
    for (const card of this.cards) {
      card.link.style.transform = '';
      const box = card.link.getBoundingClientRect();
      Object.assign(card, { left: box.left - origin.left, top: box.top - origin.top, width: box.width, height: box.height });
    }
    const [{ left, top, width, height }, next] = this.cards;
    const pitch = width / WIDE;
    const [x, y] = [LACE.x * pitch, LACE.y * pitch];
    Object.assign(this, {
      pitch,
      // Beside the text the chain hangs from the edge of the section, below it from the text.
      edged: this.root.getBoundingClientRect().top - this.root.parentElement.getBoundingClientRect().top < 1,
      hooks: [left + x, left + width - x].map((at) => ({ x: at, y: ABOVE, z: 0 })),
      offset: origin.left,
      cord: top + y - ABOVE,
      across: width - 2 * x,
      along: height - 2 * y,
      lace: next.top - top - height + 2 * y,
    });
    for (const card of this.cards) this.punch(card);
    if (this.shown) this.lay();
  }

  // punch cuts the holes of a card: for its text, the cords and the pegs.
  punch(card) {
    const { pitch: p } = this;
    const { text, width, height } = card;
    card.holes = [...text].flatMap((letter, i) => [0, 1, 2, 3, 4, 5, 6]
      .filter((row) => (letter.charCodeAt(0) >> (6 - row)) & 1)
      .map((row) => ({ i, x: (TEXT + i + 0.5) * p, y: (ROWS + row + 0.5) * p })));
    card.face = new Path2D();
    card.face.roundRect(0, 0, width, height, p * 0.55);
    for (const { x, y } of card.holes) hole(card.face, x, y, p * HOLE);
    for (const x of [LACE.x * p, width - LACE.x * p]) {
      hole(card.face, x, height / 2, p * 0.95);
      for (const y of [LACE.y * p, height - LACE.y * p]) hole(card.face, x, y, p * 0.34);
    }
  }

  // put places the cards. where returns the height and the depth of the upper or
  // the lower side of a card.
  put(where) {
    this.falling = 0;
    this.held = null;
    this.cards.forEach((card, i) => card.points.forEach((point, n) => {
      const { x } = this.hooks[n % 2];
      const [y, z] = where(card, i, n > 1);
      Object.assign(point, { x, y, z, px: x, py: y, pz: z });
    }));
  }

  // lay hangs the chain where it comes to rest.
  lay() {
    this.put(({ top }, i, low) => [top + LACE.y * this.pitch + (low ? this.along : 0), 0]);
  }

  // fold puts the chain above the edge and folds it, for it to fall from there.
  fold() {
    this.put((card, i, low) => [ABOVE - 30 - THICK * i, (i % 2 === 1) === low ? 0 : this.along]);
    this.light = { card: this.cards[0], column: -30 };
  }

  // drop lets go of the chain. It lands on the edge of the window or the section,
  // but for the part that hangs below that edge already.
  drop() {
    if (!this.shown || !this.stage.visible || this.falling || still()) return;
    const { top } = this.stage.canvas.getBoundingClientRect();
    this.floor = Math.min(this.stage.height, innerHeight - top) - 6;
    this.falling = 1;
    this.held = null;
    this.points.forEach((point, i) => {
      point.below = point.y > this.floor;
      point.pz += (i + 2) % 8 < 4 ? 0.5 : -0.5; // every other fold goes to the front
    });
    this.landing = this.cards.filter(({ points: [upper] }) => !upper.below).length;
  }

  tick(hand) {
    if (!this.shown) return false;
    if (still()) {
      this.lay();
      return true;
    }
    if (this.falling && this.falling++ > REST) this.floor = Infinity;
    if (this.falling && this.points.every(({ y }) => y > this.stage.height)) this.fold();
    if (this.edged) for (const hook of this.hooks) hook.y = ABOVE + this.edge(this.offset + hook.x);
    if (this.held) this.pull();
    else if (hand) this.push(hand);
    for (const p of this.points) {
      // The air holds up a card that moves flat against it more than one that falls.
      const [vx, vy, vz] = [(p.x - p.px) * 0.9945, (p.y - p.py) * 0.9945 + GRAVITY, (p.z - p.pz) * 0.98];
      Object.assign(p, { px: p.x, py: p.y, pz: p.z, x: p.x + vx, y: p.y + vy, z: p.z + vz });
    }
    for (let round = 0; round < 18; round++) this.bind();
    this.read(hand);
    return true;
  }

  // push sets the cards swinging when a hand passes by.
  push({ x, y, dx, dy }) {
    const speed = Math.min(14, Math.hypot(dx, dy));
    if (!speed) return;
    for (const p of this.points) {
      const near = Math.max(0, 1 - Math.hypot(p.x - x, p.y - y) / (this.across * 0.65)) ** 2;
      p.x += Math.max(-14, Math.min(14, dx)) * near * 0.035;
      p.z -= speed * near * 0.07;
    }
  }

  // pull takes the held card to the hand, as far as the cords let it.
  pull() {
    const { card, spot, to } = this.held;
    const now = this.pose(card).transformPoint(spot);
    const [dx, dy] = [to.x - now.x, to.y - now.y].map((d) => Math.max(-40, Math.min(40, d)) * 0.12);
    const [u, v] = [spot.x / card.width, spot.y / card.height];
    [(1 - u) * (1 - v), u * (1 - v), (1 - u) * v, u * v].forEach((share, n) => {
      card.points[n].x += dx * (0.4 + share);
      card.points[n].y += dy * (0.4 + share);
    });
  }

  // bind keeps the cards stiff, tied to each other and above the floor.
  bind() {
    const { cards, hooks, falling, across, along } = this;
    const slant = Math.hypot(across, along);
    cards.forEach(({ points: [a, b, c, d] }, i) => {
      if (i) [a, b].forEach((p, n) => join(cards[i - 1].points[2 + n], p, this.lace, true));
      else if (!falling) [a, b].forEach((p, n) => join(hooks[n], p, this.cord, true, 1));
      join(a, b, across);
      join(c, d, across);
      join(a, c, along);
      join(b, d, along);
      join(a, d, slant);
      join(b, c, slant);
      if (!falling) return;
      const floor = this.floor - THICK * (this.landing - 1 - i);
      for (const p of [a, b, c, d]) {
        if (p.below || p.y < floor) continue;
        p.y = floor;
        p.px += (p.x - p.px) * 0.2;
        p.pz += (p.z - p.pz) * 0.02;
      }
    });
  }

  // read moves the light along the text, or to where the hand is.
  read(hand) {
    const { light, cards } = this;
    for (const card of hand && !this.held ? cards : []) {
      const { x, y } = this.pose(card).inverse().transformPoint(hand);
      if (!(x > 0 && x < card.width && y > 0 && y < card.height)) continue;
      light.column += (x / this.pitch - TEXT - light.column) * (card === light.card ? 0.2 : 1);
      light.card = card;
      return;
    }
    light.column += 0.17;
    if (light.column < light.card.text.length + 9) return;
    const next = cards[cards.indexOf(light.card) + 1];
    light.card = next ?? cards[0];
    light.column = next ? -3 : -40;
  }

  // pose tells where a card is, seen from far away: a matrix for its own pixels.
  pose({ points: [a, b, c, d], width, height }) {
    const [rx, ry] = ['x', 'y'].map((k) => (b[k] - a[k] + d[k] - c[k]) / 2 / this.across);
    const [dx, dy] = ['x', 'y'].map((k) => (c[k] - a[k] + d[k] - b[k]) / 2 / this.along);
    const [x, y] = ['x', 'y'].map((k) => (a[k] + b[k] + c[k] + d[k]) / 4);
    return new DOMMatrix([rx, ry, dx, dy, x - (rx * width + dx * height) / 2, y - (ry * width + dy * height) / 2]);
  }

  draw(c) {
    if (!this.shown) return;
    const { cards, hooks, stage: { width, height } } = this;
    c.save();
    c.beginPath();
    c.rect(0, Math.min(hooks[0].y, hooks[1].y), width, height);
    c.clip();
    const depth = ({ points: [a, , , d] }) => a.z + d.z;
    for (const card of [...cards].sort((a, b) => depth(a) - depth(b))) this.paint(c, card);
    c.beginPath();
    if (!this.falling) hooks.forEach((hook, n) => cord(c, hook, cards[0].points[n], this.cord));
    for (let i = 1; i < cards.length; i++) {
      for (const n of [0, 1]) cord(c, cards[i - 1].points[2 + n], cards[i].points[n], this.lace);
    }
    c.lineWidth = 2.5;
    c.lineCap = 'round';
    c.strokeStyle = palette.paper;
    c.stroke();
    c.restore();
  }

  paint(c, card) {
    const { link, face, left, top, width, height, points: [high, , low] } = card;
    const pose = this.pose(card);
    const front = pose.a * pose.d - pose.b * pose.c > 0;
    link.style.transform = new DOMMatrix([pose.a, pose.b, pose.c, pose.d, pose.e - left, pose.f - top]);
    link.style.opacity = front ? 1 : 0;
    c.save();
    c.transform(pose.a, pose.b, pose.c, pose.d, pose.e, pose.f);
    c.fillStyle = palette.haze;
    c.fill(face, 'evenodd');
    // The light comes from above: a card that looks up is brighter.
    const lean = Math.max(-1, Math.min(1, (low.z - high.z) / this.along));
    c.globalAlpha = Math.abs(lean) * 0.75;
    c.fillStyle = lean > 0 ? palette.paper : palette.dusk;
    c.fill(face, 'evenodd');
    c.globalAlpha = 1;
    if (front && card === this.light.card && !still()) this.shine(c, card);
    c.restore();
    if (Math.abs(lean) < 0.3) return;
    // Seen from the side, a card is as thick as cardboard.
    c.beginPath();
    for (const y of [0, height]) {
      const [a, b] = [5, width - 5].map((x) => pose.transformPoint({ x, y }));
      c.moveTo(a.x, a.y);
      c.lineTo(b.x, b.y);
    }
    c.lineWidth = 3.6 * lean ** 2;
    c.strokeStyle = lean > 0 ? palette.haze : palette.dusk;
    c.stroke();
  }

  // shine lights the letter that is being read, and its holes.
  shine(c, { text, holes }) {
    const { pitch: p, light: { column } } = this;
    const letter = Math.max(0, Math.min(text.length - 1, column - 0.5));
    c.fillStyle = palette.paper;
    c.globalAlpha = Math.max(0, 1 - Math.abs(column - 0.5 - letter) / 1.5);
    c.beginPath();
    c.roundRect((TEXT + letter) * p, p, p, 2 * p, p * 0.2);
    c.fill();
    c.globalAlpha = 1;
    c.beginPath();
    for (const { i, x, y } of holes) {
      const near = 1 - Math.abs(i + 0.5 - column) / 1.9;
      if (near > 0) hole(c, x, y, p * HOLE * Math.sqrt(near));
    }
    c.fill();
  }
}

function hole(path, x, y, radius) {
  path.moveTo(x + radius, y);
  path.arc(x, y, radius, 0, 7);
}

// cord draws a cord of a certain length. It sags as far as that leaves it room.
function cord(c, a, b, length) {
  const room = Math.sqrt(Math.max(0, length ** 2 - (b.x - a.x) ** 2 - (b.y - a.y) ** 2 - (b.z - a.z) ** 2));
  c.moveTo(a.x, a.y);
  c.quadraticCurveTo((a.x + b.x) / 2, (a.y + b.y) / 2 + room * 0.6, b.x, b.y);
}

// join moves two points until their distance is right. A loose joint only keeps
// them from getting further apart. share is what the second one does of the way.
function join(a, b, length, loose = false, share = 0.5) {
  const [dx, dy, dz] = [b.x - a.x, b.y - a.y, b.z - a.z];
  const d = Math.hypot(dx, dy, dz) || 1e-6;
  if (loose && d <= length) return;
  const way = (d - length) / d;
  a.x += dx * way * (1 - share);
  a.y += dy * way * (1 - share);
  a.z += dz * way * (1 - share);
  b.x -= dx * way * share;
  b.y -= dy * way * share;
  b.z -= dz * way * share;
}
