import assert from 'node:assert/strict';
import test from 'node:test';
import { excerpt, find, terms } from '../../docs/assets/js/find.js';

// A page is cut at its headings. The first part has none.
const page = (name, intro, parts = {}) => ({
  u: `/${name.toLowerCase()}/`, n: name, k: name === 'Keys' ? 'credentials' : '', p: [{ t: intro }, ...Object.entries(parts).map(([h, t]) => ({ h, i: h.toLowerCase().replaceAll(' ', '-'), t }))],
});
const pages = [
  page('Keys', 'Every service has a pool of them.', {
    'Set a quota': 'A burst may go at once. After it, requests are spread evenly.',
    'Replace a key': 'Use the endpoint for rotation.',
    'Remove a key': 'Then the key is gone.',
    'Disable a key': 'The key stays, and is not used.',
  }),
  page('Settings', 'All of them are variables.', {
    Limits: 'Name\nMeaning\nLOOM_MAX_BURST\nhow long a burst may be\nburst\nhow many requests at once',
    Streams: 'A stream passes as it comes.',
  }),
];
const urls = (query, limit) => find(pages, query, limit).map((place) => place.url);
const shown = (...cut) => excerpt(...cut).map(({ text, hit }) => (hit ? `[${text}]` : text)).join('');

test('small words only count if there are no others', () => {
  assert.deepEqual(terms('How do I replace a key?'), ['replace', 'key']);
  assert.deepEqual(terms('“Retry-After”, x-api-key (429)'), ['retry-after', 'x-api-key', '429']);
  assert.deepEqual(terms('what is it'), ['what', 'is', 'it']);
  assert.deepEqual([terms(' '), terms('?!')], [[], []]);
});

test('every word has to occur, in the text, its heading or the title', () => {
  assert.deepEqual(urls('burst evenly'), ['/keys/#set-a-quota']);
  assert.deepEqual(urls('variables settings'), ['/settings/']);
  assert.deepEqual(urls('burst elephant'), []);
  assert.deepEqual(urls(''), []);
});

test('a heading counts more than the text, and a term of a table more than a mention', () => {
  assert.equal(urls('replace key')[0], '/keys/#replace-a-key');
  assert.deepEqual(urls('burst'), ['/settings/#limits', '/keys/#set-a-quota']);
  assert.equal(urls('keys')[0], '/keys/');
});

test('a page is found by its keywords, and a word by its other forms', () => {
  assert.equal(urls('credentials')[0], '/keys/');
  for (const word of ['stream', 'streams', 'streaming', 'streamed', 'streami']) assert.equal(urls(word)[0], '/settings/#streams', word);
  for (const word of ['reaming', 'streamm', 'streamer']) assert.deepEqual(urls(word), [], word);
});

test('a page has at most three places in the list', () => {
  assert.equal(urls('key').length, 3);
  assert.equal(urls('key', 1).length, 1);
});

test('an excerpt shows the words with what is around them', () => {
  const text = `${'before '.repeat(20)}it all, a burst may go at once.\n${'after '.repeat(40)}`;
  assert.equal(shown(text, 'burst', 60), '… before before before before before it all, a [burst] may go at …');
  assert.equal(shown('A Burst\nof bursts', 'burst'), 'A [Burst] of [burst]s');
  assert.equal(shown('Streams end.', 'streaming'), '[Stream]s end.');
  assert.equal(shown('Only the heading has it.', 'quota'), 'Only the heading has it.');
  assert.equal(shown(`${'x'.repeat(80)}_burst`, 'burst'), '… [burst]', 'even if there is no space before it');
});
