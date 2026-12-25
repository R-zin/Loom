// h builds an element. Children that are not elements become text, so nothing
// that Loom stores or a provider answers can turn into markup.
export function h(tag, props = {}, ...children) {
  return fill(document.createElement(tag), props, children);
}

// svg does the same for drawings.
export function svg(tag, props = {}, ...children) {
  return fill(document.createElementNS('http://www.w3.org/2000/svg', tag), props, children);
}

function fill(el, props, children) {
  for (const [name, value] of Object.entries(props)) {
    if (value === undefined || value === null || value === false) continue;
    if (name.startsWith('on')) el.addEventListener(name.slice(2), value);
    else if (name === 'value') el.value = value;
    else el.setAttribute(name, value === true ? '' : value);
  }
  el.append(...children.flat().filter((c) => c !== null && c !== undefined && c !== false));
  return el;
}

// redraw changes a part of the page and leaves the focus where it was: on the
// button of the same name in the same row. If there is none any more, it goes to
// the row, or to the top once that is gone too.
export function redraw(part, draw) {
  const at = document.activeElement;
  const had = part.contains(at);
  const row = at?.closest('.about')?.id;
  draw();
  if (!had || part.contains(at)) return;
  const place = row ? document.getElementById(row) : part;
  const same = [...(place?.querySelectorAll('button') ?? [])].find((b) => b.textContent === at.textContent);
  (same ?? part.querySelector(`[aria-controls="${row}"]`) ?? part.querySelector('h1')).focus({ preventScroll: true });
}

const line = document.getElementById('announce');
let clear;

// announce shows a short message, and has it read out.
export function announce(text) {
  clearTimeout(clear);
  line.textContent = text;
  line.classList.add('shown');
  clear = setTimeout(() => line.classList.remove('shown'), 5000);
}
