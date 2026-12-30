import assert from 'node:assert/strict';
import { access, readFile, readdir } from 'node:fs/promises';
import test from 'node:test';
import { find } from '../../docs/assets/js/find.js';
import { docs, open, tooWide } from './browser.mjs';

const root = new URL('../../', import.meta.url);
const files = new URL('docs/public/', root);
const read = (name) => readFile(new URL(name, files), 'utf8').catch(() => assert.fail(`There is no docs/public/${name}. Run "make docs" first.`));
const index = JSON.parse(await read('index.json'));
const addresses = [...(await read('sitemap.xml')).matchAll(/<loc>.*?\/Loom\/(.*?)<\/loc>/g)].map((m) => m[1]);
const site = await docs();

test('every link leads somewhere, also from the README and the website', async () => {
  const names = (await readdir(files, { recursive: true })).filter((name) => name.endsWith('.html'));
  const pages = new Map(await Promise.all(names.map(async (name) => [name, await read(name)])));
  const there = (path, base) => access(new URL(decodeURIComponent(path), base)).then(() => true, () => false);
  const links = [...pages].flatMap(([name, html]) => [...html.matchAll(/ (?:href="|src="|content="(?=https:))([^"]+)"/g)].map((m) => [name, m[1]]));
  for (const name of ['README.md', 'website/index.html']) {
    const text = await readFile(new URL(name, root), 'utf8');
    links.push(...[...text.matchAll(/https:\/\/r-zin\.github\.io\/[^\s"')]*/g)].map(([link]) => [name, link]));
  }
  const dead = [];
  for (const [name, link] of links) {
    const url = new URL(link.replaceAll('&amp;', '&').replace('https://r-zin.github.io/Loom/', site), site + name);
    const [, source] = url.href.match(/^https:\/\/(?:raw\.githubusercontent|github)\.com\/R-zin\/Loom\/(?:(?:blob|edit|raw|tree)\/)?main\/([^#?]+)/) ?? [];
    if (source && !await there(source, root)) dead.push(`${name}: ${link}`);
    if (!url.href.startsWith(site)) continue;
    const file = url.pathname.replace('/Loom/', '').replace(/(^|\/)$/, '$1index.html');
    const found = pages.has(file) ? !url.hash || pages.get(file).includes(` id="${decodeURIComponent(url.hash.slice(1))}"`) : await there(file, files);
    if (!found) dead.push(`${name}: ${link}`);
  }
  assert.ok(links.some(([name]) => name === 'README.md') && links.some(([name]) => name === 'website/index.html'));
  assert.deepEqual(dead, []);
});

test('every page works, and fits every screen', async (t) => {
  assert.ok(addresses.length > index.length, 'the overview and the sections are there, too');
  const titles = new Set();
  await Promise.all([0, 1, 2, 3].map(async (n) => {
    const page = await open(t, site);
    for (const address of addresses.filter((_, i) => i % 4 === n)) {
      await page.goto(site + address);
      titles.add(await page.title());
      assert.equal(await page.locator('h1').count(), 1, address);
      assert.ok(await page.locator('meta[name=description]').getAttribute('content'), address);
      for (const width of [320, 768, 1280]) {
        await page.setViewportSize({ width, height: 800 });
        assert.deepEqual(await tooWide(page), [], `${address} at ${width} pixels`);
      }
    }
  }));
  assert.equal(titles.size, addresses.length, 'every page has a title of its own');
});

test('the search knows what readers ask for', () => {
  const answers = {
    429: 'reference/errors/#a-limit-is-reached',
    no_keys: 'reference/errors/#the-api-is-the-problem',
    LOOM_EGRESS_HOSTS: 'reference/settings/#where-loom-may-connect-to',
    burst: 'reference/service/#rate-limit',
    'master key': 'operate/rotation/#replace-the-master-key',
    'how do I replace a key?': 'operate/rotation/',
    'circuit breaker': 'guides/resilience/',
    'high availability': 'operate/production/',
    'claude code': 'guides/coding-agents/',
    streaming: 'guides/calling/#receive-a-stream',
    kubernetes: 'operate/production/#with-kubernetes',
    openapi: 'guides/operations/#convert-an-openapi-file',
    cors: 'guides/calling/',
    license: 'internals/development/',
  };
  for (const [query, address] of Object.entries(answers)) assert.equal(find(index, query)[0]?.url, `/Loom/${address}`, query);
});

test('the search needs no mouse', async (t) => {
  const page = await open(t, site);
  const dialog = page.getByRole('dialog');
  const results = dialog.getByRole('link');
  const at = () => page.evaluate(() => document.activeElement.textContent || document.activeElement.value);
  await page.keyboard.press('/');
  await page.keyboard.type('replace the key');
  await results.nth(2).waitFor();
  const [first, second] = await results.evaluateAll((all) => all.map((link) => link.textContent));
  for (const [key, expected] of [['ArrowDown', first], ['ArrowDown', second], ['ArrowUp', first], ['ArrowUp', 'replace the key']]) {
    await page.keyboard.press(key);
    assert.equal(await at(), expected);
  }
  await page.locator('#said', { hasText: /^\d+ results$/ }).waitFor({ state: 'attached' });
  await page.keyboard.press('Escape');
  assert.equal(await dialog.isVisible(), false);

  await page.keyboard.press('Control+k');
  await page.keyboard.type('auth_rejected');
  await results.filter({ hasText: 'States' }).first().waitFor();
  await page.keyboard.press('Enter');
  await page.waitForURL(`${site}reference/key-states/#states`);

  // Without a match it says so, and a result on the same page only closes it.
  await page.keyboard.press('/');
  await page.keyboard.type('auth_rejectedd');
  await dialog.getByText('Nothing has all of these words.').waitFor();
  await page.keyboard.press('Backspace');
  await results.filter({ hasText: 'States' }).first().click();
  await dialog.waitFor({ state: 'hidden' });
});

test('code can be copied, or is selected where that is not allowed', async (t) => {
  const code = '. ./.env\nexport LOOM=http://127.0.0.1:8080 ADMIN="Authorization: Bearer $LOOM_ADMIN_TOKEN"';
  const page = await open(t, `${site}start/quickstart/`, { permissions: ['clipboard-read', 'clipboard-write'] });
  const block = page.locator('.code', { hasText: 'ADMIN="Auth' }).first();
  await block.getByRole('button', { name: 'Copy' }).click();
  await block.getByRole('button', { name: 'Copied' }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), code);
  await page.evaluate(() => { navigator.clipboard.writeText = () => Promise.reject(new Error('not allowed')); });
  await block.getByRole('button').click();
  await block.getByRole('button', { name: 'Selected' }).waitFor();
  assert.equal(await page.evaluate(() => getSelection().toString().trimEnd()), code);
  assert.equal(await page.locator('.output button').count(), 0, 'there is no use in copying an output');
});

test('the table of contents follows the reader', async (t) => {
  const page = await open(t, `${site}guides/keys/`, { viewport: { width: 1440, height: 900 } });
  const links = page.locator('.toc a');
  const marked = (text) => page.locator('.toc [aria-current]', { hasText: text }).waitFor();
  for (const n of [2, 0, 1]) {
    await links.nth(n).click();
    await marked(await links.nth(n).innerText());
  }
  await page.keyboard.press('End');
  await marked(await links.last().innerText());

  // Where there is no room beside the text, it is folded.
  await page.setViewportSize({ width: 1000, height: 900 });
  await links.first().waitFor({ state: 'hidden' });
  await page.getByText('On this page').click();
  await links.nth(1).click();
  assert.equal(new URL(page.url()).hash, await links.nth(1).getAttribute('href'));
});

test('on a phone, the list of the pages is behind a button', async (t) => {
  const page = await open(t, `${site}start/quickstart/`, { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  const list = page.getByRole('navigation', { name: 'Documentation' });
  assert.equal(await list.isVisible(), false);
  await page.getByRole('button', { name: 'Menu' }).tap();
  await list.locator('[aria-current=page]', { hasText: 'Quickstart' }).waitFor();
  await list.getByText('Operate').tap();
  await list.getByRole('link', { name: 'Security' }).tap();
  await page.getByRole('heading', { level: 1, name: 'Security' }).waitFor();
  assert.equal(await list.isVisible(), false);
});

test('the calculator divides a limit', async (t) => {
  const page = await open(t, `${site}guides/keys/`);
  const plain = await open(t, `${site}guides/keys/`, { javaScriptEnabled: false });
  const says = (p) => p.locator('.quota :is(ul, code, figcaption)').allInnerTexts();
  assert.deepEqual(await says(page), await says(plain), 'the page shows the same example without scripts');

  const quota = page.locator('.quota');
  await quota.getByLabel('The provider allows').fill('6000');
  await quota.getByLabel('requests per').selectOption('hour');
  await quota.getByLabel('Processes of Loom').fill('2');
  await quota.getByLabel('Your traffic is').fill('20');
  assert.equal(await quota.locator('code').innerText(), '"rate_limit": {"requests": 2400, "per": "1h", "burst": 600}');
  assert.match(await quota.innerText(), /one every 1\.5 seconds, 2,400 in an hour/);
  await quota.getByLabel('The provider allows').fill('3');
  await quota.getByText('Each process needs at least two requests.').waitFor();
});

test('the list shows the current page, and the keyboard still starts at the top', async (t) => {
  const page = await open(t, `${site}reference/commands/`, { viewport: { width: 1280, height: 480 } });
  const [top, bottom, height] = await page.locator('.rail [aria-current]').evaluate((e) => {
    const { top, bottom } = e.getBoundingClientRect();
    return [top, bottom, e.closest('.rail').getBoundingClientRect().bottom];
  });
  assert.ok(top > 0 && bottom <= height, `from ${top} to ${bottom} of ${height} pixels`);
  await page.keyboard.press('Tab');
  assert.equal(await page.evaluate(() => document.activeElement.textContent), 'Skip to the content');
});

test('everything can be reached with the keyboard, and shows it', async (t) => {
  const page = await open(t, `${site}guides/keys/`, { viewport: { width: 1440, height: 900 } });
  const count = await page.locator('a[href], button, summary, input, select').evaluateAll((all) => all
    .filter((e) => e.checkVisibility() && !e.closest('.toc summary')).map((e, i) => { e.dataset.number = i; }).length);
  const reached = new Set();
  for (let steps = 0; reached.size < count && steps < 150; steps++) {
    await page.keyboard.press('Tab');
    const [number, outline, text] = await page.evaluate(() => {
      const at = document.activeElement;
      const { outlineStyle, outlineWidth } = getComputedStyle(at);
      return [at.dataset.number, outlineStyle === 'none' ? 0 : parseFloat(outlineWidth), at.textContent.trim().slice(0, 60)];
    });
    assert.ok(outline >= 2, `"${text}" shows that it has the focus`);
    if (number) reached.add(number);
  }
  assert.equal(reached.size, count);
});

test('the cloth on the overview is woven, and is just there for those who want no motion', async (t) => {
  const page = await open(t, site);
  const cloths = page.locator('.swatch.woven');
  await cloths.first().waitFor();
  await page.waitForFunction(() => document.getAnimations().some((a) => a.animationName === 'weave'));
  for (const swatch of await page.locator('.swatch').all()) await swatch.scrollIntoViewIfNeeded();
  await page.waitForFunction(() => document.querySelectorAll('.swatch.woven').length === document.querySelectorAll('.swatch').length);

  const still = await open(t, site, { reducedMotion: 'reduce' });
  await still.locator('.swatch.woven').first().waitFor();
  assert.deepEqual(await still.evaluate(() => document.getAnimations().map((a) => a.animationName)), []);
  assert.equal(await still.locator('.swatch .cloth').last().evaluate((e) => getComputedStyle(e).clipPath), 'none');
});

test('the pages can be read without scripts', async (t) => {
  const page = await open(t, site, { javaScriptEnabled: false, viewport: { width: 390, height: 844 } });
  assert.equal(await page.locator('.swatch .cloth').last().evaluate((e) => getComputedStyle(e).clipPath), 'none');
  assert.equal(await page.getByRole('button', { name: 'Search' }).count(), 0, 'as nothing would happen');
  await page.getByRole('button', { name: 'Menu' }).click();
  await page.getByRole('navigation', { name: 'Documentation' }).getByText('Reference').click();
  await page.getByRole('link', { name: 'Error codes' }).first().click();
  await page.getByRole('heading', { level: 1, name: 'Error codes' }).waitFor();
});

test('an address that does not exist leads back', async (t) => {
  const page = await open(t, `${site}no/such/page/`, { expect: /status of 404/ });
  await page.getByRole('heading', { name: 'This page does not exist' }).waitFor();
  assert.deepEqual(await tooWide(page), []);
  await page.getByRole('link', { name: 'start page' }).click();
  await page.waitForURL(site);
});
