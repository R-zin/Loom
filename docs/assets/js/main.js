import { copy } from './copy.js';
import { calculator } from './quota.js';
import { search } from './search.js';
import { toc } from './toc.js';

const all = (selector) => [...document.querySelectorAll(selector)];

const said = document.getElementById('said');
const say = (text) => { said.textContent = text; };

search(document.getElementById('search'), say);
all('.toc').forEach(toc);
all('.quota').forEach(calculator);
all('.code:not(.output)').forEach((block) => copy(block, say));

// Code that is too wide can be scrolled with the keyboard as well.
const scrolls = new ResizeObserver((sizes) => sizes.forEach(({ target }) => {
  if (target.scrollWidth > target.clientWidth) target.tabIndex = 0;
  else target.removeAttribute('tabindex');
}));
all('.code pre').forEach((pre) => scrolls.observe(pre));

// Shows the current page in the list. scrollIntoView would do that as well, but
// in some browsers the Tab key then goes on from there instead of from the top.
all('.rail [aria-current]').forEach((link) => {
  const rail = link.closest('.rail');
  rail.scrollTop += Math.max(0, link.getBoundingClientRect().bottom + 24 - rail.getBoundingClientRect().bottom);
});

// Swatches on the start page are woven when they come into view.
const seen = new IntersectionObserver((entries) => entries.filter((e) => e.isIntersecting).forEach(({ target }) => {
  target.classList.add('woven');
  seen.unobserve(target);
}), { threshold: 0.35 });
all('.swatch').forEach((swatch) => seen.observe(swatch));
