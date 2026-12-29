import assert from 'node:assert/strict';
import { access, readFile, readdir } from 'node:fs/promises';
import test from 'node:test';
import { open, tooWide, website } from './browser.mjs';

const files = new URL('../../website/', import.meta.url);
const site = await website();
const sections = ['.hero', '.watch', '.schema', '.cases', '.agents', '.skill', '.run', 'footer'];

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
  // Limits only hit key-1 this way. The row of a key without any would stand still.
  const page = await open(t, site, { prepare: () => { Math.random = () => 0; } });
  await page.locator('.hero .cloth.woven, .hero .cloth.plain').waitFor();
  for (const section of sections) await page.locator(section).scrollIntoViewIfNeeded();
  for (const drawing of ['.threads', '.row canvas', '.punch canvas', '.case canvas', '.rings canvas', '.deck canvas']) {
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

test('the skill can be downloaded', async (t) => {
  const page = await open(t, site);
  const link = page.getByRole('link', { name: 'Download the skill' });
  const [download] = await Promise.all([page.waitForEvent('download'), link.click()]);
  assert.equal(download.suggestedFilename(), 'loom-proxy.zip');
  assert.deepEqual(await readFile(await download.path()), await readFile(new URL('loom-proxy.zip', files)));
});

test('the chain falls when the skill is downloaded, and another one is let down', async (t) => {
  // The first window shows the whole chain, the others only its upper part.
  const windows = [[1280, 1000, '.skill'], [1280, 600, '.skill'], [390, 844, '.skill .actions']];
  await Promise.all(windows.map(async ([width, height, top]) => {
    const page = await open(t, site, { viewport: { width, height } });
    const hangs = (y) => page.waitForFunction((y) => [...document.querySelectorAll('.deck a')].every((a) => a.style.opacity === '1')
      && Math.abs(document.querySelector('.deck a').getBoundingClientRect().y - y) < 20, y);
    await page.locator(top).evaluate((e) => e.scrollIntoView({ block: 'start', behavior: 'instant' }));
    const place = await page.evaluate(() => document.querySelector('.deck li').getBoundingClientRect().y);
    await hangs(place);
    await page.evaluate(() => {
      window.highest = Infinity;
      const watch = () => {
        window.highest = Math.min(window.highest, document.querySelector('.deck a').getBoundingClientRect().y);
        requestAnimationFrame(watch);
      };
      watch();
    });
    await page.getByRole('link', { name: 'Download the skill' }).click();
    // Folded up, it lies on the lower edge of the window or the section.
    await page.waitForFunction(() => {
      const { y, height } = document.querySelector('.deck a').getBoundingClientRect();
      const edge = Math.min(innerHeight, document.querySelector('.skill').getBoundingClientRect().bottom);
      return height < 5 && y > edge - 60 && y < edge;
    });
    assert.ok(await page.evaluate(() => window.highest) > place - 20, `it flies up in a window of ${width} by ${height}`);
    await hangs(place);
  }));
});

test('each card is a chapter of the skill', async () => {
  const html = await readFile(new URL('index.html', files), 'utf8');
  const skill = await readFile(new URL('../../skills/loom-proxy/SKILL.md', import.meta.url), 'utf8');
  const cards = [...html.matchAll(/<li><a href="[^"]+\/main\/skills\/loom-proxy\/SKILL\.md#([^"]+)">([^<]+)</g)].map((m) => [m[1], m[2]]);
  const chapters = [...skill.matchAll(/^## (.+)$/gm)].map((m) => [m[1].toLowerCase().replaceAll(' ', '-'), m[1]]);
  assert.deepEqual(cards, chapters);
});

test('the holes of a card are its letters', async (t) => {
  const page = await open(t, site, { reducedMotion: 'reduce' });
  await page.locator('.deck a[style*="opacity: 1"]').first().waitFor();
  const cards = await page.evaluate(() => {
    const canvas = document.querySelector('.deck canvas');
    const origin = canvas.getBoundingClientRect();
    return [...document.querySelectorAll('.deck a')].map((link) => {
      const box = link.getBoundingClientRect();
      const pitch = box.width / 44;
      const open = (column, row) => {
        const at = [box.left - origin.left + (column + 4.5) * pitch, box.top - origin.top + (row + 4.1) * pitch];
        return canvas.getContext('2d').getImageData(...at, 1, 1).data[3] === 0;
      };
      const codes = Array.from({ length: 36 }, (_, column) => [0, 1, 2, 3, 4, 5, 6].reduce((code, row) => 2 * code + open(column, row), 0));
      return { text: link.textContent, holes: String.fromCharCode(...codes.filter(Boolean)) };
    });
  });
  assert.equal(cards.length, 7);
  for (const { text, holes } of cards) assert.equal(holes, text);
});

test('a card can be pulled without following its link', async (t) => {
  const page = await open(t, site, { viewport: { width: 390, height: 844 } });
  const card = page.getByRole('link', { name: 'Offer it to AI agents' });
  await card.scrollIntoViewIfNeeded();
  await page.waitForFunction(() => document.querySelector('.deck li:last-child a').style.opacity === '1');
  await page.waitForTimeout(1500);
  await page.evaluate(() => {
    window.followed = [];
    addEventListener('click', (e) => {
      window.followed.push(!e.defaultPrevented);
      e.preventDefault();
    });
  });
  const box = await card.boundingBox();
  const [x, y] = [box.x + box.width / 2, box.y + box.height / 2];
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 160, y, { steps: 12 });
  await page.waitForFunction(([link, from]) => link.getBoundingClientRect().x > from + 60, [await card.elementHandle(), box.x]);
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390, 'the page is as wide as before');
  await page.mouse.up();
  await page.waitForFunction(([link, from]) => link.getBoundingClientRect().x < from + 10, [await card.elementHandle(), box.x]);
  await card.press('Enter');
  // It still swings a little, so Playwright would wait for it to stop.
  await page.mouse.click(x, y);
  assert.deepEqual(await page.evaluate(() => window.followed), [false, true, true], 'pulled, pressed, clicked');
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
  for (let steps = 0; reached.size < count && steps < 70; steps++) {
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

test('the words of a key keep clear of its thread', async (t) => {
  const page = await open(t, site);
  for (const width of [821, 1024, 1200, 1440]) {
    await page.setViewportSize({ width, height: 800 });
    const room = await page.evaluate(() => {
      const state = document.querySelector('.key .state');
      state.textContent = 'Rate limited, back in 5 s'; // the longest there is
      const words = document.createRange();
      words.selectNodeContents(state);
      return document.querySelector('.hero .cloth').getBoundingClientRect().left - words.getBoundingClientRect().right;
    });
    assert.ok(room >= 80, `${room} pixels at ${width}`);
  }
});

test('nothing moves by itself for those who asked for that', async (t) => {
  const page = await open(t, site, { reducedMotion: 'reduce' });
  await page.locator('.hero .cloth.woven, .hero .cloth.plain').waitFor();
  for (const drawing of ['.punch canvas', '.case canvas', '.rings canvas', '.deck canvas']) {
    await page.locator(drawing).first().scrollIntoViewIfNeeded();
    await page.waitForTimeout(200);
    const before = await picture(page, drawing);
    await page.waitForTimeout(400);
    assert.equal(await picture(page, drawing), before, drawing);
  }
  assert.equal(await page.getByText('Pull a card.').isVisible(), false, 'as it would not move');
});

test('motion can be switched off and on while the page is open', async (t) => {
  const page = await open(t, site);
  const folded = (n) => page.waitForFunction((n) => [...document.querySelectorAll('.deck a')]
    .filter((a) => a.getBoundingClientRect().height < a.offsetHeight - 1).length === n, n);
  await page.locator('.deck').scrollIntoViewIfNeeded();
  await folded(7); // the chain is only just coming down
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await folded(0);
  const before = await picture(page, '.deck canvas');
  await page.waitForTimeout(400);
  assert.equal(await picture(page, '.deck canvas'), before);
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.waitForFunction((old) => document.querySelector('.deck canvas').toDataURL() !== old, before);
});

test('a quick swipe plucks a thread', async (t) => {
  // Limits only hit key-3 this way, so that the thread of key-1 stays taut.
  const page = await open(t, site, { prepare: () => { Math.random = () => 0.9; } });
  await page.locator('.hero .cloth.woven').waitFor();
  const key = await page.getByRole('button', { name: 'Cut the thread of key-1' }).boundingBox();
  const level = key.y + key.height - 4;
  // swing watches the thread for a while and tells how far it was from its level.
  const swing = () => page.evaluate(({ level, x }) => new Promise((done) => {
    const canvas = document.querySelector('.threads');
    const top = Math.round(level - canvas.getBoundingClientRect().top) - 30;
    const until = performance.now() + 300;
    let most = 0;
    const look = () => {
      const column = canvas.getContext('2d').getImageData(x, top, 1, 60).data;
      const ink = Array.from({ length: 60 }, (_, i) => i).filter((i) => column[4 * i + 3] > 127);
      if (ink.length) most = Math.max(most, Math.abs((ink[0] + ink.at(-1)) / 2 - 30));
      if (performance.now() < until) requestAnimationFrame(look);
      else done(most);
    };
    look();
  }), { level, x: 150 });

  assert.ok(await swing() < 4, 'the thread is at rest');
  await page.mouse.move(150, level - 70);
  for (const y of [level + 50, level - 70]) {
    const swung = swing();
    await page.mouse.move(150, y);
    const far = await swung;
    assert.ok(far > 7, `the thread swung ${far} pixels`);
  }
});

const hurdles = {
  'without WebGL': () => {
    const get = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (kind, ...rest) { return kind === 'webgl2' ? null : get.call(this, kind, ...rest); };
  },
  'where a canvas cannot be read': () => {
    OffscreenCanvasRenderingContext2D.prototype.getImageData = (x, y, w, h) => new ImageData(new Uint8ClampedArray(w * h * 4).fill(255), w, h);
  },
};
for (const [where, prepare] of Object.entries(hurdles)) {
  test(`the headline is there ${where}`, async (t) => {
    const page = await open(t, site, { prepare });
    await page.locator('.hero .cloth.plain').waitFor();
    const [color, ground] = await page.getByRole('heading', { level: 1 }).evaluate((title) => {
      const style = getComputedStyle(title);
      return [style.color, style.backgroundColor];
    });
    assert.deepEqual([color, ground], ['rgb(253, 253, 253)', 'rgb(4, 116, 196)']);
    const cut = page.getByRole('button', { name: 'Cut the thread of key-1' });
    await cut.click();
    await cut.filter({ hasText: 'Failing' }).waitFor();
  });
}

test('a little noise in what a canvas returns does not stop the cloth', async (t) => {
  const page = await open(t, site, {
    prepare: () => {
      const get = OffscreenCanvasRenderingContext2D.prototype.getImageData;
      OffscreenCanvasRenderingContext2D.prototype.getImageData = function (...area) {
        const picture = get.apply(this, area);
        for (let i = 0; i < picture.data.length; i += 3) picture.data[i] ^= 1;
        return picture;
      };
    },
  });
  await page.locator('.hero .cloth.woven').waitFor();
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
  for (const name of ['Download the skill', 'Put an API behind Loom']) assert.ok(await page.getByRole('link', { name }).isVisible(), name);
});
