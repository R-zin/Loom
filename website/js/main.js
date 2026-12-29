import { cases } from './cases.js';
import { copy } from './copy.js';
import { Deck } from './deck.js';
import { edge } from './edge.js';
import { foot } from './foot.js';
import { Hero } from './hero.js';
import { Punch } from './punch.js';
import { Rings } from './rings.js';
import { BEAT, Traffic } from './traffic.js';
import { Watch } from './watch.js';

const find = (selector) => document.querySelector(selector);
const said = find('#said');
const say = (text) => { said.textContent = text; };

document.querySelectorAll('.command').forEach((box) => copy(box, say));

// The cloth needs the letters. If they do not arrive, others have to do.
const letters = ['700 100px "Familjen Grotesk"', '600 14px "Reddit Mono"'].map((f) => document.fonts.load(f));
await Promise.race([Promise.allSettled(letters), new Promise((done) => { setTimeout(done, 3000); })]);

const traffic = new Traffic(Date.now());
new Hero(find('.hero'), traffic, say);
new Watch(find('.watch'), traffic);
new Punch(find('.punch'));
cases(find('.cases'));
new Rings(find('.rings'));
for (const part of ['.watch', '.cases', '.agents', '.run']) edge(find(part));
new Deck(find('.deck'), find('.skill [download]'), edge(find('.skill')));
foot(find('footer'), traffic);
setInterval(() => traffic.request(Date.now()), BEAT);
