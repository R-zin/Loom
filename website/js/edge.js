import { Stage } from './stage.js';
import { Thread, pluck } from './thread.js';

const POINTS = 49;
const HALF = 60; // the edge can swing this far, in pixels

// edge makes the line between two parts of the page a thread: it can be
// plucked, and the colors on both sides follow. It returns a function that tells
// how far the thread is from its place at some x.
export function edge(section) {
  const canvas = document.createElement('canvas');
  canvas.className = 'edge';
  canvas.setAttribute('aria-hidden', 'true');
  section.prepend(canvas);
  const ground = (el) => getComputedStyle(el).backgroundColor;
  const above = section.previousElementSibling ?? section.parentElement.previousElementSibling ?? document.querySelector('main > :last-child');
  const thread = new Thread(POINTS);
  let step = 0;
  let calm = true;
  new Stage(canvas, {
    layout: (width) => {
      thread.head = { x: 0, y: HALF };
      thread.tail = { x: width, y: HALF };
      thread.lay(thread.head, thread.tail);
      step = (width / (POINTS - 1)) * 0.5;
    },
    tick: (hand) => {
      pluck(thread, hand, HALF, 30);
      for (let i = 0; i < POINTS; i++) thread.y[i] = Math.min(Math.max(thread.y[i], 4), 2 * HALF - 4);
      const moving = thread.move(step, { weight: 0, rounds: 9, drag: 0.993 });
      const paint = moving || !calm;
      calm = !moving;
      return paint;
    },
    draw: (c) => {
      if (calm) return; // at rest the page itself has the edge
      const width = thread.tail.x;
      for (const [el, far] of [[above, 0], [section, 2 * HALF]]) {
        c.beginPath();
        thread.trace(c);
        c.lineTo(width, far);
        c.lineTo(0, far);
        c.closePath();
        c.fillStyle = ground(el);
        c.fill();
      }
    },
  });
  return (x) => (step ? thread.y[Math.round((x / thread.tail.x) * (POINTS - 1))] - HALF : 0);
}
