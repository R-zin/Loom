import assert from 'node:assert/strict';
import { access, readFile, readdir } from 'node:fs/promises';
import test from 'node:test';
import { open, tooWide, website } from './browser.mjs';

const files = new URL('../../website/', import.meta.url);
const site = await website();
const sections = ['.hero', '.watch', '.schema', '.cases', '.agents', '.run', 'footer'];

// picture returns what a canvas shows, to compare it with a later one.
const picture = (page, selector) => page.locator(selector).first().evaluate((c) => c.toDataURL());

test('scripts are fetched ahead, and the preview image is there', async () => {
  const html = await readFile(new URL('index.html', files), 'utf8');
  const ahead = [...html.matchAll(/rel="modulepreload" href="js\/([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(ahead, (await readdir(new URL('js/', files))).filter((name) => name !== 'main.js').sort());
  const [, preview] = html.match(/property="og:image" content="[^"]+\/main\/website\/([^"]+)"/);
  await access(new URL(preview, files));
});

test('every section comes alive', async (t) => {
  const page = await open(t, site);
  await page.locator('.hero .cloth.woven, .hero .cloth.plain').waitFor();
  for (const section of sections) await page.locator(section).scrollIntoViewIfNeeded();
  for (const drawing of ['.threads', '.row canvas', '.punch canvas', '.case canvas', '.rings canvas']) {
    await page.locator(drawing).first().scrollIntoViewIfNeeded();
    const before = await picture(page, drawing);
    await page.waitForFunction(([selector, old]) => document.querySelector(selector).toDataURL() !== old, [drawing, before]);
  }
});

test('a cut thread leaves its requests to the other keys, and the console sees it', async (t) => {
  const page = await open(t, site);
  const cut = page.getByRole('button', { name: 'Cut the thread of key-2' });
  await cut.click();
  await page.locator('#said', { hasText: 'The thread of key-2 is cut. Its requests go to the other keys.' }).waitFor({ state: 'attached' });
  await cut.filter({ hasText: /Failing, next try in \d+ s/ }).waitFor();
  assert.equal(await cut.getAttribute('aria-disabled'), 'true');
  assert.doesNotMatch(await page.locator('.key').filter({ hasNotText: 'key-2' }).allTextContents().then((all) => all.join()), /Fail/);
  await page.locator('.row', { hasText: 'key-2' }).filter({ hasText: /Failing, next try in \d+ s/ }).waitFor();
  await page.getByRole('heading', { name: 'The console saw that' }).waitFor();
});

test('a value that breaks the schema stops the request', async (t) => {
  const page = await open(t, site);
  const answer = page.locator('.answer');
  assert.match(await answer.innerText(), /^Sent to the provider\s+POST \/v1\/messages$/);
  await page.getByRole('button', { name: '"small"' }).click();
  await page.getByRole('button', { name: '200' }).click();
  assert.match(await answer.innerText(), /^Nothing was sent\s+body\/model: value must be one of 'small', 'large'\s+body\/max_tokens: got string, want integer$/);
  await page.getByRole('button', { name: '"huge"' }).click();
  await page.getByRole('button', { name: '"lots"' }).click();
  assert.match(await answer.innerText(), /^Sent to the provider/);
});

test('commands can be copied', async (t) => {
  const page = await open(t, site, { permissions: ['clipboard-read', 'clipboard-write'] });
  const command = page.locator('.command', { hasText: 'make up' });
  await command.getByRole('button', { name: 'Copy' }).click();
  await command.getByRole('button', { name: 'Copied' }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), 'make up');
});

test('everything can be reached and used with the keyboard', async (t) => {
  const page = await open(t, site);
  // By number, as the text of a control may change on the way.
  const count = await page.locator('a[href], button').evaluateAll((all) => all.map((e, i) => { e.dataset.number = i; }).length);
  const reached = new Set();
  for (let steps = 0; reached.size < count && steps < 50; steps++) {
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
  await page.locator('.key').first().press('Enter');
  await page.locator('.key', { hasText: 'key-1' }).filter({ hasText: 'Failing' }).waitFor();
});

test('the page fits every screen', async (t) => {
  const page = await open(t, site);
  for (const width of [320, 390, 768, 820, 960, 1024, 1440, 2200]) {
    await page.setViewportSize({ width, height: 800 });
    assert.deepEqual(await tooWide(page), [], `at ${width} pixels`);
  }
});

test('nothing moves by itself for those who asked for that', async (t) => {
  const page = await open(t, site, { reducedMotion: 'reduce' });
  await page.locator('.hero .cloth.woven, .hero .cloth.plain').waitFor();
  for (const drawing of ['.punch canvas', '.case canvas', '.rings canvas']) {
    await page.locator(drawing).first().scrollIntoViewIfNeeded();
    await page.waitForTimeout(200);
    const before = await picture(page, drawing);
    await page.waitForTimeout(400);
    assert.equal(await picture(page, drawing), before, drawing);
  }
});

test('an address that does not exist leads back to the page', async (t) => {
  const page = await open(t, `${site}no/such/page`, { expect: /status of 404/ });
  await page.getByRole('heading', { name: 'This thread ends here' }).waitFor();
  assert.deepEqual(await tooWide(page), []);
  await page.getByRole('link', { name: 'Go to the start' }).click();
  await page.getByRole('heading', { name: 'One key fails.' }).waitFor();
});

test('the page can be read without scripts', async (t) => {
  const page = await open(t, site, { javaScriptEnabled: false });
  const title = page.getByRole('heading', { level: 1 });
  assert.equal(await title.innerText(), 'One key fails.\nNobody notices.');
  assert.equal(await page.getByText('Cut a thread.').isVisible(), false, 'as nothing would happen');
});
