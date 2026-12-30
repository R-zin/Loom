import assert from 'node:assert/strict';
import test from 'node:test';
import { loom, open, tooWide } from './browser.mjs';

const server = await loom();

// Each test has a tenant of its own, so that none sees what another one adds.
const signIn = (t, tenant, options) => open(t, server.console, { session: { token: server.token, tenant }, ...options });

// add sets up a service with three keys and an operation, past the console.
async function add(tenant, name = 'acme') {
  const path = '/admin/v1/services';
  await server.call(tenant, 'POST', path, { name, base_url: server.api });
  for (const n of [1, 2, 3]) await server.call(tenant, 'POST', `${path}/${name}/keys`, { label: `key-${n}`, secret: `demo-key-${n}` });
  await server.call(tenant, 'PUT', `${path}/${name}/operations/get-item`, {
    method: 'GET', path: '/v1/items/{id}', request: { path: { properties: { id: { type: 'integer' } } } },
  });
}

const focused = (page) => page.evaluate(() => document.activeElement.textContent);
// A closed dialog has no role any more, but it may still be there for a moment.
const gone = (page) => page.locator('dialog').waitFor({ state: 'detached' });

test('signing in lasts as long as the tab, and a wrong token is explained', async (t) => {
  const page = await open(t, server.console, { expect: /status of 401/ });
  const token = page.getByLabel('Token');
  await token.fill('not-a-token');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByText('Loom does not know this token.').waitFor();
  await token.fill(server.token);
  await token.press('Enter');
  await page.getByRole('heading', { name: 'Services' }).waitFor();
  await page.reload();
  await page.getByRole('heading', { name: 'Services' }).waitFor();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await token.waitFor();
  assert.equal(await page.evaluate(() => sessionStorage.length + localStorage.length + document.cookie.length), 0);
});

test('a service is set up and tried out', async (t) => {
  const page = await signIn(t, 'setup', { expect: /status of 422/ });
  const dialog = page.getByRole('dialog');
  const button = (name, within = page) => within.getByRole('button', { name, exact: true });

  await button('Add service').click();
  await dialog.getByLabel('Name', { exact: true }).fill('acme');
  await dialog.getByLabel('Base URL').fill('http://169.254.169.254');
  await button('Add service', dialog).click();
  const problem = dialog.locator('.field', { hasText: 'Base URL' }).locator('.problem');
  await problem.waitFor();
  assert.equal(await focused(page), '', 'the field to correct has the focus, not a button');
  await dialog.getByLabel('Base URL').fill(server.api);
  await button('Add service', dialog).click();
  await page.getByRole('heading', { name: 'acme' }).waitFor();

  for (const [name, secret] of [['good', 'demo-key-1'], ['bad', 'no-such-key']]) {
    await button('Add key').click();
    await dialog.getByLabel('Name', { exact: true }).fill(name);
    await dialog.getByLabel('Key', { exact: true }).fill(secret);
    await button('Add key', dialog).click();
    await page.locator('.key', { hasText: name }).waitFor();
  }
  await page.getByText('All 2 ready').first().waitFor();

  await button('Add operation').click();
  await dialog.getByLabel('Name', { exact: true }).fill('get-item');
  await button('Add operation', dialog).click();
  await button('get-item').click();
  await button('Send request').click();
  await page.getByText('good answered with 200').waitFor();
  await page.getByText('"name": "Item 1"').waitFor();
  await button('Send request').click();
  await page.getByText('bad was refused with 401').waitFor();

  await page.getByLabel('Parameters').fill('{"path": {"id": "x"}}');
  await button('Send request').click();
  await page.getByText('path/id: got string, want integer').waitFor();
  await page.getByLabel('Parameters').fill('{');
  await button('Send request').click();
  await page.getByText('This is not valid JSON.').waitFor();

  const params = { service: 'acme', operation: 'get-item', params: { path: { id: 1 } } };
  for (let i = 0; i < 4; i++) await server.call('setup', 'POST', '/v1/route', params);
  await page.locator('.key', { hasText: 'bad' }).filter({ hasText: 'Refused, next try in' }).waitFor();
  assert.doesNotMatch(await page.content(), /demo-key-1|no-such-key/, 'a key is never shown again');
});

test('what was tried out stays when something else changes', async (t) => {
  await add('trial');
  const page = await signIn(t, 'trial');
  await page.getByRole('link', { name: 'acme' }).last().click();
  await page.getByRole('button', { name: 'get-item' }).click();
  await page.getByLabel('Parameters').fill('{"path": {"id": 77}}');
  await page.getByRole('button', { name: 'Send request' }).click();
  await page.getByText('"name": "Item 77"').waitFor();
  await page.getByRole('button', { name: 'key-2' }).click();
  await page.locator('.key', { hasText: 'key-2' }).getByRole('button', { name: 'Disable' }).click();
  await page.locator('.key', { hasText: 'key-2' }).filter({ hasText: 'Disabled' }).waitFor();
  assert.equal(await page.getByLabel('Parameters').inputValue(), '{"path": {"id": 77}}');
  assert.ok(await page.getByText('"name": "Item 77"').isVisible());
});

test('a key at its limit says how long it rests', async (t) => {
  await server.call('limits', 'POST', '/admin/v1/services', { name: 'acme', base_url: server.api });
  await server.call('limits', 'POST', '/admin/v1/services/acme/keys', {
    label: 'key-1', secret: 'demo-key-1', quota: { rate_limit: { requests: 1, per: '1m', burst: 1 } },
  });
  await server.call('limits', 'PUT', '/admin/v1/services/acme/operations/list', { method: 'GET', path: '/v1/items/1' });
  const page = await signIn(t, 'limits');
  await page.goto(`${server.console}#/services/acme`);
  const key = page.locator('.key');
  await key.filter({ hasText: '100% of limit left' }).filter({ hasText: 'Ready' }).waitFor();
  await server.call('limits', 'POST', '/v1/route', { service: 'acme', operation: 'list' });
  await key.filter({ hasNotText: 'of limit left' }).filter({ hasText: /At its limit, back in \d+ s/ }).waitFor();
  await page.getByText('0 of 1 ready').first().waitFor();
});

test('a limit is entered as the provider names it, and read back like that', async (t) => {
  await add('typed');
  const page = await signIn(t, 'typed');
  await page.goto(`${server.console}#/services/acme`);
  const dialog = page.getByRole('dialog');
  const field = dialog.getByLabel('Limit');
  const key = page.locator('.key', { hasText: 'key-1' });
  await key.getByRole('button', { name: 'key-1' }).click();
  let shown = '';
  for (const [typed, parts] of [['100', { requests: 90, burst: 10 }], ['2', { requests: 1, burst: 1 }], ['1', { requests: 1 }]]) {
    await key.getByRole('button', { name: 'Edit' }).click();
    assert.equal(await field.inputValue(), shown);
    await field.fill(typed);
    await dialog.getByRole('button', { name: 'Save key' }).click();
    await key.getByText(`${typed} per minute`, { exact: true }).waitFor();
    const { keys } = await server.call('typed', 'GET', '/admin/v1/services/acme/keys');
    assert.deepEqual(keys[0].quota, { rate_limit: { per: '1m0s', ...parts } });
    shown = typed;
  }

  await page.getByRole('link', { name: 'Callers' }).click();
  await page.getByRole('button', { name: 'Add caller' }).click();
  await dialog.getByLabel('Name', { exact: true }).fill('web-app');
  await field.fill('100');
  await dialog.getByRole('button', { name: 'Add caller' }).click();
  await dialog.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('button', { name: 'web-app' }).click();
  await page.getByText('100 per minute', { exact: true }).waitFor();
  const { callers } = await server.call('typed', 'GET', '/admin/v1/callers');
  assert.deepEqual(callers[0].rate_limit, { requests: 90, per: '1m0s', burst: 10 }, 'a limit means the same for a caller');
});

test('a burst that was set through the API stays', async (t) => {
  await add('bursts');
  const path = '/admin/v1/services/acme/keys';
  const { keys: [{ id }] } = await server.call('bursts', 'GET', path);
  const rate_limit = { requests: 20, per: '1m0s', burst: 80 };
  await server.call('bursts', 'PATCH', `${path}/${id}`, { quota: { rate_limit } });
  const page = await signIn(t, 'bursts');
  await page.goto(`${server.console}#/services/acme`);
  const dialog = page.getByRole('dialog');
  const key = page.locator('.key', { hasText: 'key-1' });
  await key.getByRole('button', { name: 'key-1' }).click();
  await key.getByText('100 per minute', { exact: true }).waitFor();
  // edit returns the quota once the page shows the change.
  const edit = async (change, shown) => {
    await key.getByRole('button', { name: 'Edit' }).click();
    await change();
    await dialog.getByRole('button', { name: 'Save key' }).click();
    await key.getByText(shown, { exact: true }).waitFor();
    return (await server.call('bursts', 'GET', path)).keys[0].quota;
  };

  let quota = await edit(() => dialog.getByLabel('Requests at once').fill('4'), 'At once');
  assert.deepEqual(quota, { rate_limit, max_in_flight: 4 }, 'when something else is changed');
  quota = await edit(() => dialog.getByLabel('Limit').fill('1000'), '1,000 per minute');
  assert.deepEqual(quota.rate_limit, { requests: 920, per: '1m0s', burst: 80 }, 'when the limit is raised');
  quota = await edit(() => dialog.getByLabel('Period').selectOption({ label: 'per hour' }), '1,000 per hour');
  assert.deepEqual(quota.rate_limit, { requests: 920, per: '1h0m0s', burst: 80 }, 'when it is for another time');
  quota = await edit(() => dialog.getByLabel('Limit').fill(''), 'None set');
  assert.deepEqual(quota, { max_in_flight: 4 }, 'until the limit is removed');
});

test('the console adds the same burst to a limit without one as Loom does', async (t) => {
  await server.call('unset', 'POST', '/admin/v1/services', { name: 'acme', base_url: server.api });
  await server.call('unset', 'POST', '/admin/v1/services/acme/keys', {
    label: 'key-1', secret: 'demo-key-1', quota: { rate_limit: { requests: 29, per: '24h' } },
  });
  await server.call('unset', 'PUT', '/admin/v1/services/acme/operations/list', { method: 'GET', path: '/v1/items/1' });
  const page = await signIn(t, 'unset');
  await page.goto(`${server.console}#/services/acme`);
  const key = page.locator('.key');
  await key.getByRole('button', { name: 'key-1' }).click();
  await key.getByText('31 per day', { exact: true }).waitFor();
  await server.call('unset', 'POST', '/v1/route', { service: 'acme', operation: 'list' });
  await key.filter({ hasText: '50% of limit left' }).waitFor(); // one of two
});

test('a number that makes no sense is refused, and what was set stays', async (t) => {
  const path = '/admin/v1/services';
  const rate_limit = { requests: 90, per: '1m0s', burst: 10 };
  const set = { weight: 3, quota: { rate_limit, max_in_flight: 4 } };
  await server.call('nonsense', 'POST', path, { name: 'acme', base_url: server.api, policy: { strategy: 'weighted_round_robin' } });
  await server.call('nonsense', 'POST', `${path}/acme/keys`, { label: 'key-1', secret: 'demo-key-1', ...set });
  const stored = async () => {
    const { keys: [{ weight, quota }] } = await server.call('nonsense', 'GET', `${path}/acme/keys`);
    return { weight, quota };
  };
  const page = await signIn(t, 'nonsense');
  await page.goto(`${server.console}#/services/acme`);
  const dialog = page.getByRole('dialog');
  await page.getByRole('button', { name: 'key-1' }).click();
  // enter changes one field of the key and sends the form.
  const enter = async (label, typed) => {
    await page.getByRole('button', { name: 'Edit' }).click();
    await dialog.getByLabel(label).fill('');
    await dialog.getByLabel(label).pressSequentially(typed);
    await page.keyboard.press('Enter');
  };

  for (const label of ['Limit', 'Requests at once', 'Weight']) {
    for (const typed of ['0', '2.5', '1e']) { // the browser takes the last one for an empty field
      await enter(label, typed);
      await dialog.locator('.field', { hasText: label }).getByText('Must be a whole number above 0.').waitFor();
      await page.keyboard.press('Escape');
      await gone(page);
    }
  }
  assert.deepEqual(await stored(), set);

  await enter('Requests at once', '');
  await gone(page);
  assert.deepEqual(await stored(), { weight: 3, quota: { rate_limit } }, 'a field that is really empty removes the setting');
});

test('the focus stays where the work is', async (t) => {
  await add('focus');
  const page = await signIn(t, 'focus');
  await page.goto(`${server.console}#/services/acme`);
  const key = page.locator('.key', { hasText: 'key-1' });
  await key.getByRole('button', { name: 'key-1' }).press('Enter');

  await key.getByRole('button', { name: 'Edit' }).press('Enter');
  await page.keyboard.press('Escape');
  assert.equal(await focused(page), 'Edit', 'after a dialog was closed');

  await page.keyboard.press('Enter');
  await page.getByRole('dialog').getByLabel('Requests at once').fill('4');
  await page.keyboard.press('Enter');
  await page.getByText('Key saved').waitFor();
  assert.equal(await focused(page), 'Edit', 'after a change was saved');

  await key.getByRole('button', { name: 'Disable' }).press('Enter');
  await page.getByText('Key disabled').waitFor();
  assert.equal(await focused(page), 'key-1', 'after the button became another one');

  await key.getByRole('button', { name: 'Delete' }).press('Enter');
  await page.getByRole('dialog').getByRole('button', { name: 'Delete key' }).press('Enter');
  await page.getByText('Key deleted').waitFor();
  assert.equal(await focused(page), 'acme', 'after the row is gone');
});

test('a viewer sees everything and can change nothing', async (t) => {
  await add('viewers');
  const { token } = await server.call('viewers', 'POST', '/admin/v1/callers', { name: 'on-call', role: 'viewer' });
  const page = await open(t, `${server.console}#/services/acme`, { session: { token } });
  await page.getByRole('button', { name: 'key-1' }).click();
  await page.getByRole('button', { name: 'get-item' }).click();
  await page.getByText('Definition').click();
  assert.deepEqual(await page.locator('main button').allTextContents(), ['key-1', 'key-2', 'key-3', 'get-item']);
  assert.doesNotMatch(await page.locator('main').innerText(), /\b(true|false|null|undefined|NaN)\b/);
  assert.equal(await page.getByRole('link', { name: 'Callers' }).count(), 0);
});

test('a client is told that the console is not for its token', async (t) => {
  const { token } = await server.call('clients', 'POST', '/admin/v1/callers', { name: 'web-app', role: 'client' });
  const page = await open(t, server.console, { session: { token } });
  await page.getByRole('heading', { name: 'No access' }).waitFor();
  await page.getByRole('button', { name: 'Use another token' }).click();
  await page.getByLabel('Token').waitFor();
});

test('a new token is shown once', async (t) => {
  const page = await signIn(t, 'tokens');
  await page.getByRole('link', { name: 'Callers' }).click();
  await page.getByRole('button', { name: 'Add caller' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name', { exact: true }).fill('agent-7');
  await dialog.getByLabel('Role').selectOption('agent');
  await dialog.getByRole('button', { name: 'Add caller' }).click();
  await page.getByRole('heading', { name: 'Token of agent-7' }).waitFor();
  const token = await page.locator('output').innerText();
  const me = await server.call('', 'GET', '/admin/v1/me', undefined, token);
  assert.deepEqual([me.name, me.role, me.tenant], ['agent-7', 'agent', 'tokens']);
  await dialog.getByRole('button', { name: 'Close' }).click();
  await gone(page);
  await page.getByRole('button', { name: 'agent-7' }).waitFor();
  assert.ok(!(await page.content()).includes(token));
});

for (const timezoneId of ['Asia/Kolkata', 'America/Los_Angeles']) {
  test(`the day a caller expires is the same everywhere in ${timezoneId}`, async (t) => {
    const tenant = timezoneId.replace(/\W/, '-').toLowerCase();
    const body = { name: 'guest', role: 'client', expires_at: '2098-03-01T20:15:00Z' };
    await server.call(tenant, 'POST', '/admin/v1/callers', body);
    const page = await signIn(t, tenant, { timezoneId, locale: 'en-US' });
    await page.goto(`${server.console}#/callers`);
    const shown = await page.getByText(/^Active until/).innerText();
    await page.getByRole('button', { name: 'guest' }).click();
    await page.getByRole('button', { name: 'Edit' }).click();
    const dialog = page.getByRole('dialog');
    const date = dialog.getByLabel('Works until');
    const day = timezoneId === 'Asia/Kolkata' ? 2 : 1;
    assert.deepEqual([shown, await date.inputValue()], [`Active until Mar ${day}, 2098`, `2098-03-0${day}`]);

    const saved = async () => {
      await dialog.getByRole('button', { name: 'Save caller' }).click();
      await gone(page);
      return (await server.call(tenant, 'GET', '/admin/v1/callers')).callers[0].expires_at;
    };
    assert.equal(await saved(), body.expires_at, 'saving something else leaves the moment alone');
    await page.getByRole('button', { name: 'Edit' }).click();
    await date.fill('2098-04-09');
    await saved();
    await page.getByText('Active until Apr 9, 2098').waitFor();
  });
}

test('a lost connection is shown until it is back', async (t) => {
  await add('offline');
  const page = await signIn(t, 'offline', { expect: /ERR_INTERNET_DISCONNECTED/ });
  await page.getByText('All 3 ready').first().waitFor();
  const notice = page.getByText('Loom cannot be reached. Trying again every 2 seconds.');
  await page.context().setOffline(true);
  await notice.waitFor();
  await page.context().setOffline(false);
  await notice.waitFor({ state: 'hidden' });
});

test('every page fits a small screen', async (t) => {
  await add('small');
  await server.call('small', 'PUT', '/admin/v1/services/acme/operations/described', {
    method: 'GET', path: '/v1/items/1', tool: { description: 'A long line '.repeat(20) },
  });
  await server.call('small', 'POST', '/admin/v1/callers', { name: 'a-caller-with-quite-a-long-name', role: 'viewer', expires_at: '2098-03-01T00:00:00Z' });
  const page = await signIn(t, 'small');
  for (const [hash, first] of [['#/', 'acme'], ['#/services/acme', 'key-1'], ['#/callers', 'a-caller-with-quite-a-long-name']]) {
    await page.goto(server.console + hash);
    await page.locator('main .name', { hasText: first }).waitFor();
    for (const toggle of await page.locator('main button.name').all()) await toggle.click();
    for (const more of await page.getByText('Definition').all()) await more.click();
    for (const width of [320, 768, 821, 1280]) {
      await page.setViewportSize({ width, height: 800 });
      assert.deepEqual(await tooWide(page), [], `${hash} at ${width} pixels`);
    }
  }
});
