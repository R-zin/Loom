import { palette } from './thread.js';
import { Weaving } from './weaving.js';

const colors = [
  [palette.sapphire, palette.sapphire],
  [palette.dusk, palette.dusk],
  [palette.deep, palette.dusk],
];

const count = (n, one, many = `${one}s`) => `${n.toLocaleString('en')} ${n === 1 ? one : many}`;

// foot weaves the name at the end of the page, and sums up the visit.
export function foot(root, traffic) {
  const box = root.querySelector('.cloth');
  const name = new Path2D(box.querySelector('path').getAttribute('d'));
  const write = (c, width, height) => {
    const size = Math.min((width * 0.94) / 2091, (height * 0.88) / 800);
    c.translate(width * 0.03, height / 2 + 400 * size);
    c.scale(size, size);
    c.fill(name);
  };
  let weaving;
  try {
    weaving = new Weaving(box.querySelector('canvas'), traffic, { colors, write, waits: true, shade: palette.night });
  } catch {
    box.classList.add('plain');
  }
  new IntersectionObserver(([e], observer) => {
    if (!e.isIntersecting) return;
    observer.disconnect();
    weaving?.begin();
  }, { threshold: 0.35 }).observe(box);

  const visit = root.querySelector('.visit');
  setInterval(() => {
    const { requests, saved, lost, cut } = traffic.count;
    const parts = [`${count(requests, 'request')} while you were here.`];
    parts.push(cut ? `You cut ${count(cut, 'thread')}.` : 'You cut no thread.');
    if (saved) parts.push(`${count(saved, 'request')} moved to another key.`);
    parts.push(lost ? `${count(lost, 'request')} found no key at all.` : 'None failed.');
    visit.textContent = parts.join(' ');
  }, 1000);
}
