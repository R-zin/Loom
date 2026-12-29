// Finding the places in the documentation that answer a query.

const filler = new Set('a an and are be can do does for from how i in is it my of on or should the to what when where why with'.split(' '));

const plain = (text) => text.toLowerCase().replaceAll('’', "'");

// terms returns the words to look for. Words like "how" only count if there
// are no others.
export function terms(query) {
  const all = plain(query).split(/\s+/).map((word) => word.replace(/^["'“”(,;:?!]+|["'“”),;:?!]+$/g, '')).filter(Boolean);
  const telling = all.filter((word) => !filler.has(word));
  return telling.length ? telling : all;
}

// stem cuts off an ending, even a half typed one, so that "streaming" finds
// "streams" as well, and "mapping" finds "maps".
function stem(word) {
  const short = word.replace(/^(\p{L}{3,}?)(?:ies|ing|ed|es|s|y|e)$|^(\p{L}{4,}?)in?$/u, '$1$2');
  return short === word ? word : short.replace(/([bdgmnprt])\1$/, '$1');
}

// worth says how well a word fits a text: 0 for not at all, 0.9 for a word of
// its own, and 2 for one that has a line for itself, like a term in a table.
function worth(text, word, inside = true) {
  let best = 0;
  for (let at = text.indexOf(word); at >= 0 && best < 2; at = text.indexOf(word, at + 1)) {
    const [before, behind] = [text[at - 1] ?? '\n', text[at + word.length] ?? '\n'];
    const [starts, ends] = [before, behind].map((c) => /[^\p{L}\p{N}]/u.test(c));
    if (!starts && !inside) continue;
    best = Math.max(best, before === '\n' && behind === '\n' ? 2 : 0.3 + (starts ? 0.35 : 0) + (ends ? 0.25 : 0));
  }
  return best;
}

const fit = (text, word) => worth(text, word) || 0.8 * worth(text, stem(word), false);

// often is close to 1 for a short text that has a word many times.
function often(text, word) {
  const times = text.split(stem(word)).length - 1;
  return times / (times + 1 + text.length / 1000);
}

// find returns the best places for a query, at most three of the same page.
// Every word has to occur, in the title, the heading or the text. The fewer
// places have a word, the more it counts.
export function find(pages, query, limit = 12) {
  const wanted = terms(query);
  if (!wanted.length) return [];
  const phrase = wanted.join(' ');
  const all = pages.flatMap((page) => {
    const title = plain(`${page.n}\n${page.k ?? ''}`);
    return page.p.map((part, n) => {
      const [heading, text] = [plain(part.h ?? ''), plain(part.t)];
      const fits = wanted.map((word) => 12 * fit(heading, word) + 3 * fit(text, word) * (1 + often(text, word)) + (n === 0 ? 14 : 5) * fit(title, word));
      const together = wanted.length === 1 ? 0 : heading.includes(phrase) || (n === 0 && title.includes(phrase)) ? 30 : text.includes(phrase) ? 10 : 0;
      return { page, part, fits, together, url: page.u + (part.i ? `#${part.i}` : '') };
    });
  });
  const weights = wanted.map((_, i) => Math.log(1 + all.length / (1 + all.filter(({ fits }) => fits[i]).length)));
  const places = all.filter(({ fits }) => fits.every(Boolean));
  for (const place of places) place.score = place.together + place.fits.reduce((sum, f, i) => sum + f * weights[i], 0);
  const taken = new Map();
  return places.sort((a, b) => b.score - a.score).filter(({ page }) => {
    taken.set(page, (taken.get(page) ?? 0) + 1);
    return taken.get(page) <= 3;
  }).slice(0, limit);
}

// excerpt cuts out of a text what surrounds the first word that was looked for,
// as pieces that say whether they are such a word.
export function excerpt(whole, query, length = 150) {
  const text = whole.replace(/\s/g, ' ');
  const low = plain(text);
  const wanted = terms(query).map((word) => (low.includes(word) ? word : stem(word))).sort((a, b) => b.length - a.length);
  const first = Math.min(...wanted.map((word) => low.indexOf(word)).filter((at) => at >= 0));
  let from = Number.isFinite(first) ? Math.max(0, first - 50) : 0;
  if (from > 0) from = Math.min(first, text.indexOf(' ', from) + 1 || first);
  let to = Math.min(text.length, from + length);
  if (to < text.length) to = Math.max(text.lastIndexOf(' ', to), from + length / 2);
  const pieces = [];
  let at = from;
  while (at < to) {
    const next = wanted.map((word) => [low.indexOf(word, at), word.length]).filter(([i]) => i >= 0 && i < to).sort((a, b) => a[0] - b[0] || b[1] - a[1])[0];
    if (!next) break;
    if (next[0] > at) pieces.push({ text: text.slice(at, next[0]) });
    pieces.push({ text: text.slice(next[0], next[0] + next[1]), hit: true });
    at = next[0] + next[1];
  }
  if (at < to) pieces.push({ text: text.slice(at, to) });
  if (from > 0) pieces.unshift({ text: '… ' });
  if (to < text.length) pieces.push({ text: ' …' });
  return pieces;
}
