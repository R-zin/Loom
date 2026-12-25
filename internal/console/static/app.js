import { API, url } from './api.js';
import { announce, h } from './dom.js';
import { verdict } from './logic.js';
import { Pulse } from './pulse.js';
import { Thread, warp } from './thread.js';
import { ServiceView, addService } from './service.js';
import { CallersView } from './callers.js';
import { open } from './dialog.js';

const root = document.getElementById('app');
const mark = document.getElementById('mark').content;
// The token lives as long as the tab. Closing it signs out.
const store = sessionStorage;

// Overview lists every service with the threads of its keys.
class Overview {
  constructor(ctx) {
    Object.assign(this, { ctx, title: 'Services', stops: [] });
    this.el = h('article', { class: 'overview' });
  }

  async load() {
    this.close();
    const { ctx } = this;
    await ctx.refresh();
    const writes = ctx.can('vault:write');
    const add = () => writes && h('button', { class: 'primary', onclick: () => addService(ctx) }, 'Add service');
    this.el.replaceChildren(
      h('header', {}, h('h1', { tabindex: '-1' }, 'Services'), ctx.services.length > 0 && h('div', { class: 'actions' }, add())),
      ctx.services.length === 0
        ? h('div', { class: 'empty' }, h('p', {}, 'No services yet. Add an API, give it a few keys, and describe the requests that clients may make.'), add())
        : h('ul', { class: 'list' }, ctx.services.map((s) => this.row(s))));
  }

  row(svc) {
    const sum = h('span', { class: 'state' });
    const threads = new Map();
    const cloth = h('div', { class: 'swatch' });
    const row = h('li', {},
      h('div', { class: 'line' }, h('a', { class: 'name', href: `#/services/${svc.name}` }, svc.name), h('span', { class: 'mono faint' }, svc.base_url), sum),
      cloth);
    this.stops.push(this.ctx.pulse.watchSeen(row, svc.name, (pool) => {
      if (!pool) return;
      sum.textContent = svc.status === 'active' ? verdict(pool.keys) : 'Disabled';
      for (const status of pool.keys) {
        if (!threads.has(status.key_id)) threads.set(status.key_id, new Thread(4));
        threads.get(status.key_id).update(pool.histories.get(status.key_id), status, pool.at);
      }
      const shown = pool.keys.slice(0, 12).map((k) => threads.get(k.key_id).el);
      if (shown.length !== cloth.childElementCount || shown.some((el, i) => cloth.children[i] !== el)) cloth.replaceChildren(...shown);
    }));
    return row;
  }

  close() {
    for (const stop of this.stops.splice(0)) stop();
  }
}

// Notice stands in for a page that there is not, and says what to do instead.
class Notice {
  constructor(title, text, action = h('a', { href: '#/' }, 'All services')) {
    this.title = title;
    this.el = h('article', {}, h('header', {}, h('h1', { tabindex: '-1' }, title), h('p', { class: 'lead' }, text)), action);
  }

  load() {}
  close() {}
}

class Console {
  constructor(api, me) {
    Object.assign(this, { api, me, services: [], stops: [] });
    this.pulse = new Pulse(api, (ok) => { this.offline.hidden = ok; });
    this.offline = h('p', { class: 'offline', role: 'alert', hidden: true }, 'Loom cannot be reached. Trying again every 2 seconds.');
    this.list = h('ul');
    this.main = h('main', {}, this.offline);
    this.follow = () => this.go();
    addEventListener('hashchange', this.follow);
  }

  can(scope) {
    return this.me.scopes.includes(scope);
  }

  stop() {
    removeEventListener('hashchange', this.follow);
    this.view?.close();
    this.pulse.stop();
  }

  show() {
    const { me } = this;
    const role = me.role ? me.role.replace('_', ' ') : 'single permissions';
    root.replaceChildren(h('div', { class: 'shell' },
      h('header', { class: 'rail' },
        h('a', { class: 'mark', href: '#/', 'aria-label': 'Loom, all services' }, mark.cloneNode(true)),
        this.can('vault:read') && h('nav', { class: 'services', 'aria-label': 'Services' }, this.list),
        h('nav', { class: 'rest', 'aria-label': 'Console' },
          this.can('vault:read') && h('a', { href: '#/', class: 'narrow' }, 'Services'),
          this.can('callers:manage') && h('a', { href: '#/callers' }, 'Callers'),
          h('div', { class: 'who' },
            h('span', {}, me.name === role.replace(' ', '-') ? me.name : `${me.name}, ${role}`),
            this.can('platform:admin')
              ? h('button', { class: 'quiet', onclick: () => this.switchTenant() }, `Tenant ${me.tenant}`)
              : me.tenant !== 'default' && h('span', {}, `Tenant ${me.tenant}`)),
          h('button', { class: 'quiet', onclick: () => signOut() }, 'Sign out'))),
      this.main));
    this.go();
  }

  // refresh reads the services again and rebuilds the list beside the page.
  async refresh() {
    if (!this.can('vault:read')) return;
    const { services } = await this.api.get(url.services);
    this.services = services ?? [];
    for (const stop of this.stops.splice(0)) stop();
    this.list.replaceChildren(...this.services.map((s) => {
      const threads = h('span', {});
      const link = h('a', { href: `#/services/${s.name}` }, h('span', {}, s.name), threads);
      this.stops.push(this.pulse.watchSeen(link, s.name, (pool) => threads.replaceChildren(pool ? warp(pool.keys) : '')));
      return h('li', {}, link);
    }));
    this.point();
  }

  // point marks the page that is open in the navigation.
  point() {
    const here = location.hash || '#/';
    for (const a of root.querySelectorAll('.rail nav a')) {
      if (a.getAttribute('href') === here) a.setAttribute('aria-current', 'page');
      else a.removeAttribute('aria-current');
    }
  }

  make() {
    const [, page, name] = location.hash.split('/');
    if (page === 'services' && name) return new ServiceView(this, decodeURIComponent(name));
    if (page === 'callers' && this.can('callers:manage')) return new CallersView(this);
    if (page) return new Notice('Not found', 'There is nothing at this address.');
    if (this.can('vault:read')) return new Overview(this);
    if (this.can('callers:manage')) return new CallersView(this);
    return new Notice('No access',
      'This token can call operations, but it may not see how Loom is set up. Sign in with the token of a viewer, an operator or an admin.',
      h('button', { class: 'primary', onclick: () => signOut() }, 'Use another token'));
  }

  async go() {
    const view = this.make();
    this.next = view;
    this.pulse.focus = null;
    this.point();
    try {
      if (this.services.length === 0) await this.refresh();
      await view.load();
    } catch (err) {
      if (err.status === 401 || this.next !== view) return view.close();
      return err.status === 404 ? this.missing(view.title) : this.failed(err);
    }
    if (this.next !== view) return view.close(); // overtaken by a later click
    this.swap(view);
  }

  swap(view) {
    const first = !this.view;
    if (this.view !== view) this.view?.close();
    this.view = view;
    this.main.replaceChildren(this.offline, view.el);
    document.title = `${view.title} · Loom`;
    if (first) return;
    scrollTo(0, 0);
    view.el.querySelector('h1')?.focus({ preventScroll: true });
  }

  missing(name) {
    this.swap(new Notice('Not found', `There is no service called ${name}.`));
  }

  failed(err) {
    this.swap(new Notice('This page could not be loaded', err.message, h('button', { class: 'primary', onclick: () => this.go() }, 'Try again')));
  }

  switchTenant() {
    return open({
      title: 'Switch tenant',
      intro: 'Each tenant has services and callers of its own. One comes into being when you add something to it.',
      fields: [{ name: 'tenant', label: 'Tenant', value: this.me.tenant }],
      action: 'Switch tenant',
      submit: async ({ tenant }) => {
        await new API(this.api.token, tenant, () => {}).get(url.me).catch((err) => {
          throw err.status === 403 ? Object.assign(new Error('Use lower case letters, digits, dots and dashes'), { field: 'tenant' }) : err;
        });
        store.setItem('tenant', tenant);
      },
    }).then((done) => {
      if (!done) return;
      if (location.hash.length > 2) history.replaceState(null, '', '#/');
      start();
    });
  }
}

let current;

function signOut(message) {
  store.clear();
  current?.stop();
  current = null;
  signIn(message);
}

function signIn(message) {
  document.title = 'Sign in · Loom';
  const input = h('input', { id: 'token', type: 'password', class: 'mono', autocomplete: 'current-password', required: true, 'aria-describedby': 'token-hint token-problem' });
  const problem = h('p', { class: 'problem', id: 'token-problem', role: 'alert', hidden: !message }, message);
  const go = h('button', { type: 'submit', class: 'primary' }, 'Sign in');
  root.replaceChildren(h('main', { class: 'door' }, h('form', { onsubmit: async (e) => {
    e.preventDefault();
    go.disabled = true;
    problem.hidden = true;
    try {
      await start(input.value.trim());
    } catch (err) {
      problem.textContent = err.status === 401 ? 'Loom does not know this token. Check that you copied all of it.' : err.message;
      problem.hidden = false;
      input.select();
    } finally {
      go.disabled = false;
    }
  } }, h('h1', { 'aria-label': 'Loom' }, mark.cloneNode(true)),
  h('label', { for: 'token' }, 'Token'), input,
  h('p', { class: 'hint', id: 'token-hint' }, 'The value of LOOM_ADMIN_TOKEN, or the token of a caller. It stays in this tab and is forgotten when you close it.'),
  problem, go)));
  input.focus();
}

// start opens the console with a token: a new one, or that of this tab.
async function start(token = store.getItem('token')) {
  if (!token) return signIn();
  const api = new API(token, store.getItem('tenant'), () => current && signOut('Loom no longer accepts your token. Sign in again.'));
  const me = await api.get(url.me);
  store.setItem('token', token);
  current?.stop();
  current = new Console(api, me);
  current.show();
}

start().catch((err) => {
  if (err.status !== 401 && err.status !== 403) return signIn(err.message);
  store.clear();
  signIn('Loom no longer accepts your token. Sign in again.');
});

addEventListener('unhandledrejection', (e) => announce(e.reason?.message ?? 'Something went wrong. Reload the page.'));
