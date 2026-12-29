// What the browser tests share: the website as Vercel serves it, the documentation
// as GitHub Pages does, a Loom with a fake API behind it, and pages that fail a
// test if something goes wrong in them.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { readFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { extname } from 'node:path';
import { createInterface } from 'node:readline';
import { after } from 'node:test';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright';

const root = new URL('../../', import.meta.url);
const browser = await chromium.launch();
after(() => browser.close());

const types = {
  '.html': 'text/html; charset=utf-8', '.css': 'text/css', '.js': 'text/javascript', '.json': 'application/json', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.png': 'image/png', '.zip': 'application/zip',
};

async function listen(handler) {
  const server = createServer(handler).listen(0, '127.0.0.1');
  await once(server, 'listening');
  return [server, `127.0.0.1:${server.address().port}`];
}

// serve offers a folder below a path as static hosts do, with 404.html for what
// does not exist.
async function serve(folder, base, headers = () => []) {
  const file = (name) => readFile(new URL(folder + name, root));
  const [server, address] = await listen(async (req, res) => {
    const { pathname } = new URL(req.url, 'http://site');
    const path = pathname.startsWith(base) && pathname.slice(base.length).replace(/(^|\/)$/, '$1index.html');
    for (const { key, value } of headers(pathname)) res.setHeader(key, value);
    const body = path && await file(path).catch(() => null);
    const type = types[body ? extname(path) : '.html'] ?? 'text/plain';
    res.writeHead(body ? 200 : 404, { 'Content-Type': type }).end(body ?? await file('404.html'));
  });
  after(() => {
    server.close();
    server.closeAllConnections();
  });
  return `http://${address}${base}`;
}

// website serves website/ as Vercel does, with the headers that vercel.json
// asks for.
export async function website() {
  const { headers } = JSON.parse(await readFile(new URL('vercel.json', root), 'utf8'));
  return serve('website/', '/', (path) => headers.filter((h) => new RegExp(`^${h.source}$`).test(path)).flatMap((rule) => rule.headers));
}

// docs serves what `make docs` has built, at the path that it has on GitHub.
export const docs = () => serve('docs/public/', '/Loom/');

function start(name, args, env) {
  const child = spawn(fileURLToPath(new URL(`bin/${name}`, root)), args, { env, stdio: ['ignore', 'pipe', 'inherit'] });
  child.on('error', (err) => { throw new Error(`Run "make build" first. ${err.message}`); });
  after(() => child.kill());
  return child;
}

// loom starts Loom with an empty vault, and a fake API that knows demo-key-1 to
// demo-key-3.
export async function loom() {
  const [server, address] = await listen();
  await new Promise((done) => { server.close(done); });
  start('mockupstream', ['-addr', address, '-latency', '0', '-limit', '0']);

  const token = randomBytes(24).toString('hex');
  const child = start('loom', [], {
    LOOM_ADDR: '127.0.0.1:0',
    LOOM_OPS_ADDR: '127.0.0.1:0',
    LOOM_DATABASE_URL: 'memory',
    LOOM_MASTER_KEYS: `k1:${randomBytes(32).toString('base64')}`,
    LOOM_ADMIN_TOKEN: token,
    LOOM_EGRESS_ALLOW_HTTP: 'true',
    LOOM_EGRESS_CIDRS: '127.0.0.0/8',
    LOOM_SHUTDOWN_DRAIN: '0s',
  });
  const base = await new Promise((found, failed) => {
    child.on('exit', (code) => failed(new Error(`Loom ended with code ${code}`)));
    createInterface({ input: child.stdout }).on('line', (line) => {
      const entry = JSON.parse(line);
      if (entry.listener === 'api') found(`http://${entry.addr}`);
    });
  });

  // call uses the admin API past the console.
  const call = async (tenant, method, path, body, as = token) => {
    const headers = { Authorization: `Bearer ${as}` };
    if (tenant) headers['X-Loom-Tenant'] = tenant;
    const res = await fetch(base + path, { method, headers, body: body && JSON.stringify(body) });
    const answer = res.status === 204 ? null : await res.json();
    assert.ok(res.ok, `${method} ${path}: ${JSON.stringify(answer)}`);
    return answer;
  };
  return { console: `${base}/console/`, api: `http://${address}`, token, call };
}

// open gives a test a page of its own. An error in the page, something that its
// policy forbids, or a request to another host fails the test, except for what
// the test expects to see on the browser's console. prepare is a function that
// runs in the page before its own scripts.
export async function open(t, url, { expect = /^$/, session = {}, prepare = () => {}, ...options } = {}) {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, ...options });
  const page = await context.newPage();
  page.setDefaultTimeout(10_000);
  const problems = [];
  page.on('pageerror', (err) => problems.push(err.stack || `${err.name}: ${err.message}`));
  page.on('console', (m) => m.type() === 'error' && !expect.test(m.text()) && problems.push(m.text()));
  page.on('request', (r) => r.url().startsWith(new URL(url).origin) || problems.push(`a request to ${r.url()}`));
  t.after(async () => {
    await context.close();
    problems.forEach((problem) => t.diagnostic(problem)); // for a test that has failed already
    assert.deepEqual(problems, []);
  });
  await page.addInitScript((values) => {
    for (const [name, value] of Object.entries(values)) sessionStorage.setItem(name, value);
  }, session);
  await page.addInitScript(prepare);
  await page.goto(url);
  return page;
}

// tooWide lists what sticks out of the page on the right. A drawing may, as its
// box cuts it off, and so may the lines of a text that scrolls.
export const tooWide = (page) => page.evaluate(() => {
  const out = [...document.body.querySelectorAll('*')].filter((e) => {
    const box = e.getBoundingClientRect();
    return box.width > 0 && box.height > 0 && box.right > document.documentElement.clientWidth + 1 && !e.closest('svg, .sr') && !e.parentElement.closest('pre');
  });
  return out.map((e) => `${e.tagName} ${e.className}: ${e.textContent.trim().slice(0, 40)}`);
});
