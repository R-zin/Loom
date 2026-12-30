import { h, announce, redraw } from './dom.js';
import { url } from './api.js';
import { limit } from './logic.js';
import { open, reveal } from './dialog.js';

const day = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const roles = {
  client: 'Client: calls operations',
  agent: 'Agent: also calls with schemas of its own',
  viewer: 'Viewer: sees services and keys, never secrets',
  operator: 'Operator: manages services and keys',
  admin: 'Admin: everything in this tenant',
  platform_admin: 'Platform admin: everything in every tenant',
};
const roleName = (c) => (roles[c.role] ? roles[c.role].split(':')[0] : 'Single permissions');

function standing(c) {
  if (c.status !== 'active') return ['off', 'Disabled'];
  if (!c.expires_at) return ['taut', 'Active'];
  const at = new Date(c.expires_at);
  return at <= Date.now() ? ['off', 'Expired'] : ['taut', `Active until ${day.format(at)}`];
}

// CallersView lists who may use Loom.
export class CallersView {
  constructor(ctx) {
    Object.assign(this, { ctx, title: 'Callers', opened: new Set() });
    this.el = h('article', { class: 'callers' });
  }

  async load() {
    const { callers } = await this.ctx.api.get(url.callers);
    const add = () => h('button', { class: 'primary', onclick: () => this.add() }, 'Add caller');
    const list = callers ?? [];
    redraw(this.el, () => this.el.replaceChildren(
      h('header', {}, h('h1', { tabindex: '-1' }, 'Callers'), h('p', { class: 'lead' }, 'Programs, agents and people that may use Loom, each with a token of its own.'), list.length > 0 && h('div', { class: 'actions' }, add())),
      list.length === 0
        ? h('div', { class: 'empty' }, h('p', {}, 'No callers yet. Add one for each program that should call your services.'), add())
        : h('ul', { class: 'list' }, list.map((c) => this.row(c)))));
  }

  close() {}

  row(c) {
    const id = `caller-${c.id}`;
    const [kind, state] = standing(c);
    const about = h('div', { class: 'about', id, hidden: !this.opened.has(c.id) },
      h('dl', {}, [
        ['Services', c.services?.join(', ') || 'All'],
        ['Limit', limit(c.rate_limit)],
        c.scopes?.length && ['Permissions', c.scopes.join(', ')],
        ['Added', day.format(new Date(c.created_at))],
      ].filter(Boolean).map(([name, value]) => h('div', {}, h('dt', {}, name), h('dd', {}, value)))),
      h('div', { class: 'actions' },
        h('button', { class: 'quiet', onclick: () => this.edit(c) }, 'Edit'),
        h('button', { class: 'quiet', onclick: () => this.replace(c) }, 'Replace token'),
        h('button', { class: 'quiet', onclick: () => this.save(c, { status: c.status === 'active' ? 'disabled' : 'active' }, c.status === 'active' ? 'Caller disabled' : 'Caller enabled') }, c.status === 'active' ? 'Disable' : 'Enable'),
        h('button', { class: 'quiet', onclick: () => this.delete(c) }, 'Delete')));
    const toggle = h('button', { class: 'name', 'aria-expanded': String(!about.hidden), 'aria-controls': id, onclick: () => {
      about.hidden = !about.hidden;
      toggle.setAttribute('aria-expanded', String(!about.hidden));
      if (about.hidden) this.opened.delete(c.id); else this.opened.add(c.id);
    } }, c.name);
    return h('li', { 'data-form': kind }, h('div', { class: 'line' }, toggle, h('span', {}, roleName(c)), h('span', { class: 'state' }, state)), about);
  }

  fields(c) {
    const mine = this.ctx.me.scopes;
    const offered = Object.entries(roles).filter(([role]) => role !== 'platform_admin' || mine.includes('platform:admin'));
    return [
      !c && { name: 'name', label: 'Name', hint: 'Lower case letters, digits, dots and dashes.', props: { placeholder: 'web-app' } },
      { name: 'role', kind: 'choice', label: 'Role', value: c?.role ?? 'client', options: offered.map(([value, label]) => ({ value, label })) },
      this.ctx.services.length > 0 && { name: 'services', kind: 'many', label: 'Services', value: c?.services, options: [...new Set([...this.ctx.services.map((s) => s.name), ...(c?.services ?? [])])], hint: 'Choose none to allow all of them.' },
      { name: 'rate_limit', kind: 'limit', label: 'Limit', optional: true, value: c?.rate_limit, hint: 'What you allow this caller, for all services together.' },
      { name: 'expires_at', kind: 'date', label: 'Works until', optional: true, value: c?.expires_at },
    ];
  }

  add() {
    let issued;
    return open({
      title: 'Add caller', fields: this.fields(null), action: 'Add caller',
      submit: async (v) => { issued = await this.ctx.api.post(url.callers, v); },
    }).then(async (done) => {
      if (!done) return;
      await this.load();
      announce('Caller added');
      reveal({ title: `Token of ${issued.name}`, text: 'Copy it now. Loom keeps only a hash of it and cannot show it again.', token: issued.token });
    });
  }

  edit(c) {
    return open({
      title: `Edit ${c.name}`, fields: this.fields(c), action: 'Save caller',
      submit: (v) => this.put(c, v),
    }).then((done) => done && this.load().then(() => announce('Caller saved')));
  }

  put(c, changes) {
    const { role, scopes, services, rate_limit, status, expires_at } = c;
    return this.ctx.api.put(url.caller(c.id), { role, scopes, services, rate_limit, status, expires_at, ...changes });
  }

  async save(c, changes, message) {
    try {
      await this.put(c, changes);
      await this.load();
      announce(message);
    } catch (err) {
      announce(err.message);
    }
  }

  replace(c) {
    let issued;
    return open({
      title: `Replace the token of ${c.name}?`, intro: 'The old token stops working at once.', action: 'Replace token',
      submit: async () => { issued = await this.ctx.api.post(`${url.caller(c.id)}/rotate`); },
    }).then((done) => done && reveal({ title: `New token of ${c.name}`, text: 'Copy it now. Loom keeps only a hash of it and cannot show it again.', token: issued.token }));
  }

  delete(c) {
    return open({
      title: `Delete ${c.name}?`, intro: 'Its token stops working at once.', action: 'Delete caller',
      submit: () => this.ctx.api.delete(url.caller(c.id)),
    }).then((done) => done && this.load().then(() => announce('Caller deleted')));
  }
}
