import { h, announce, redraw } from './dom.js';
import { url } from './api.js';
import { condition, form, limit, params, story, verdict } from './logic.js';
import { Thread, changes } from './thread.js';
import { clear, explain, field, open } from './dialog.js';

const day = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' });
const schemes = {
  bearer: 'as a bearer token',
  header: 'in a header',
  query: 'in a query parameter',
  basic: 'as user and password',
  none: 'not at all',
};
const strategies = {
  round_robin: 'Take turns',
  weighted_round_robin: 'Take turns by weight',
  least_in_flight: 'Least busy first',
};
const starter = {
  method: 'GET',
  path: '/v1/items/{id}',
  request: { path: { properties: { id: { type: 'integer' } } } },
};

// serviceFields are the settings of a service, for a new one if svc is null.
function serviceFields(svc) {
  const { strategy, ...policy } = svc?.policy ?? {};
  return [
    !svc && { name: 'name', label: 'Name', hint: 'Lower case letters, digits, dots and dashes. Clients use it to call the service.', props: { placeholder: 'acme' } },
    { name: 'base_url', label: 'Base URL', value: svc?.base_url, props: { type: 'url', placeholder: 'https://api.example.com' } },
    { name: 'description', label: 'Description', optional: true, value: svc?.description, hint: 'Tells AI agents what the service is for.' },
    { name: 'auth.type', kind: 'choice', label: 'Keys are sent', value: svc?.auth.type ?? 'bearer', options: options(schemes) },
    { name: 'auth.name', label: 'Name of the header or parameter', value: svc?.auth.name, when: (v) => ['header', 'query'].includes(v['auth.type']) },
    { name: 'auth.prefix', label: 'Text before the key', optional: true, value: svc?.auth.prefix, when: (v) => v['auth.type'] === 'header' },
    svc && { name: 'policy.strategy', kind: 'choice', label: 'How keys are picked', value: strategy ?? 'round_robin', options: options(strategies) },
    svc && { name: 'policy', kind: 'json', rows: 8, label: 'Routing policy', value: policy, hint: 'Limits, timeouts, retries and hedging. What you leave out keeps its default.' },
  ];
}

const options = (labels) => Object.entries(labels).map(([value, label]) => ({ value, label }));

function serviceInput(v, svc) {
  const auth = { type: v['auth.type'] };
  if (v['auth.name']) auth.name = v['auth.name'];
  if (v['auth.prefix']) auth.prefix = v['auth.prefix'];
  return {
    name: svc?.name ?? v.name, description: v.description, base_url: v.base_url, auth, status: svc?.status,
    policy: svc && { ...v.policy, strategy: v['policy.strategy'] },
  };
}

export function addService(ctx) {
  let name;
  return open({
    title: 'Add service',
    intro: 'A service is an API that Loom calls for your clients.',
    fields: serviceFields(null),
    action: 'Add service',
    submit: async (v) => { ({ name } = await ctx.api.post(url.services, serviceInput(v, null))); },
  }).then(async (done) => {
    if (!done) return;
    await ctx.refresh();
    location.hash = `#/services/${name}`;
    announce('Service added');
  });
}

const keyFields = (svc, key) => [
  { name: 'label', label: 'Name', value: key?.label, hint: 'Something you will recognize, such as the account it belongs to.' },
  !key && svc.auth.type !== 'none' && {
    name: 'secret', kind: 'secret', label: svc.auth.type === 'basic' ? 'User and password' : 'Key',
    hint: `${svc.auth.type === 'basic' ? 'Written as user:password. ' : ''}Loom encrypts it and never shows it again.`,
  },
  { name: 'quota.rate_limit', kind: 'limit', label: 'Limit', optional: true, value: key?.quota.rate_limit, hint: 'What the provider allows this key. Loom stays below it instead of running into it.' },
  { name: 'quota.max_in_flight', kind: 'number', label: 'Requests at once', optional: true, value: key?.quota.max_in_flight },
  svc.policy.strategy === 'weighted_round_robin' && { name: 'weight', kind: 'number', label: 'Weight', value: key?.weight ?? 1, hint: 'A key with twice the weight gets twice the requests.' },
];

const keyInput = (v) => ({
  label: v.label, secret: v.secret, weight: v.weight,
  quota: { rate_limit: v['quota.rate_limit'], max_in_flight: v['quota.max_in_flight'] },
});

// Row is one key of the pool. It stays in place while its state changes.
class Row {
  constructor(view, key) {
    Object.assign(this, { view, key });
    const id = `about-${key.id}`;
    this.thread = new Thread();
    this.state = h('span', { class: 'state' });
    this.load = h('span', { class: 'load' });
    this.about = h('div', { class: 'about', id, hidden: true });
    this.toggle = h('button', { class: 'name', 'aria-expanded': 'false', 'aria-controls': id, onclick: () => this.open(this.about.hidden) }, key.label);
    this.el = h('li', { class: 'key' },
      h('div', { class: 'line' }, this.toggle, h('span', { class: 'mono faint' }, key.hint), this.load, this.state),
      this.thread.el, this.about);
  }

  open(yes) {
    this.about.hidden = !yes;
    this.toggle.setAttribute('aria-expanded', String(yes));
    if (yes) this.describe();
  }

  update(status, history, now) {
    Object.assign(this, { status, history });
    this.thread.update(history, status, now);
    this.tick(now);
    if (!this.about.hidden) this.past.replaceChildren(...changes(history));
  }

  tick(now) {
    if (!this.status) return;
    const kind = form(this.status.state);
    this.el.dataset.form = kind;
    this.state.textContent = condition(this.status, now);
    // While a key rests, how long it does says more than how full its quota is.
    const quota = this.key.quota.rate_limit && kind === 'taut';
    const left = Math.round(this.status.headroom * 100);
    this.load.replaceChildren(...[
      this.status.in_flight > 0 && h('span', {}, `${this.status.in_flight} in flight`),
      quota && h('span', { class: 'meter' }, bar(left), `${left}% of limit left`),
    ].filter(Boolean));
  }

  describe() {
    const { key, view } = this;
    const facts = [
      ['Limit', limit(key.quota.rate_limit)],
      key.quota.max_in_flight && ['At once', key.quota.max_in_flight],
      view.svc.policy.strategy === 'weighted_round_robin' && ['Weight', key.weight],
      key.base_url && ['Base URL', key.base_url],
      key.expires_at && ['Expires', day.format(new Date(key.expires_at))],
      ['Added', day.format(new Date(key.created_at))],
      key.secret_version > 1 && ['Key replaced', day.format(new Date(key.rotated_at))],
      ['ID', h('span', { class: 'mono' }, key.id)],
    ];
    this.past = h('ul', { class: 'past' }, this.history ? changes(this.history) : []);
    this.about.replaceChildren(...[
      h('dl', {}, facts.filter(Boolean).map(([name, value]) => h('div', {}, h('dt', {}, name), h('dd', {}, value)))),
      h('div', { class: 'recent' }, h('h3', {}, 'Recent changes'), this.past),
      view.writes && h('div', { class: 'actions' },
        h('button', { class: 'quiet', onclick: () => view.editKey(key) }, 'Edit'),
        h('button', { class: 'quiet', onclick: () => view.replaceKey(key) }, 'Replace key'),
        h('button', { class: 'quiet', onclick: () => view.switchKey(key) }, key.status === 'active' ? 'Disable' : 'Enable'),
        h('button', { class: 'quiet', onclick: () => view.deleteKey(key) }, 'Delete')),
    ].filter(Boolean));
  }
}

function bar(percent) {
  const fill = h('i');
  fill.style.width = `${percent}%`;
  return h('span', { class: 'bar', 'aria-hidden': 'true' }, fill);
}

// ServiceView is the page of one service: its keys and its operations.
export class ServiceView {
  constructor(ctx, name) {
    Object.assign(this, { ctx, name, title: name, rows: new Map(), shown: new Map() });
    this.writes = ctx.can('vault:write');
    this.el = h('article', { class: 'service' });
    this.pool = h('ul', { class: 'pool' });
    this.sum = h('span', { class: 'sum' });
    this.ops = h('ul', { class: 'operations' });
  }

  async load() {
    const { api } = this.ctx;
    const [svc, { keys }, { operations }] = await Promise.all([
      api.get(url.service(this.name)), api.get(url.keys(this.name)), api.get(url.operations(this.name))]);
    Object.assign(this, { svc, keys, operations: operations ?? [] });
    redraw(this.el, () => this.render());
    this.ctx.pulse.focus = this.name;
    this.unwatch ??= this.ctx.pulse.watch(this.name, (pool) => this.update(pool));
    this.clock ??= setInterval(() => { for (const r of this.rows.values()) r.tick(api.now()); }, 1000);
  }

  close() {
    this.unwatch?.();
    clearInterval(this.clock);
  }

  // change runs an action that alters the service, then shows the result.
  async change(message, action) {
    try {
      await action();
    } catch (err) {
      announce(err.message);
      return;
    }
    await this.load();
    this.ctx.pulse.soon();
    announce(message);
  }

  render() {
    const { svc, keys, writes } = this;
    this.el.replaceChildren(
      h('header', {},
        h('h1', { tabindex: '-1' }, svc.name),
        h('p', { class: 'mono' }, svc.base_url),
        svc.description && h('p', { class: 'lead' }, svc.description),
        svc.status !== 'active' && h('p', { class: 'notice' }, 'This service is disabled. Loom refuses every request to it.'),
        writes && h('div', { class: 'actions' },
          h('button', { class: 'quiet', onclick: () => this.edit() }, 'Settings'),
          h('button', { class: 'quiet', onclick: () => this.switch() }, svc.status === 'active' ? 'Disable' : 'Enable'),
          h('button', { class: 'quiet', onclick: () => this.delete() }, 'Delete'))),
      h('section', { 'aria-labelledby': 'keys' },
        h('div', { class: 'head' }, h('h2', { id: 'keys' }, 'Keys'), this.sum, writes && keys.length > 0 && h('button', { class: 'primary', onclick: () => this.addKey() }, 'Add key')),
        keys.length === 0
          ? h('div', { class: 'empty' }, h('p', {}, 'Loom needs at least one key to call this service. With several, it moves on when one hits its limit.'), writes && h('button', { class: 'primary', onclick: () => this.addKey() }, 'Add key'))
          : [this.pool, h('p', { class: 'axis', 'aria-hidden': 'true' }, h('span', {}, '2 minutes ago'), h('span', {}, 'now'))]),
      h('section', { 'aria-labelledby': 'operations' },
        h('div', { class: 'head' }, h('h2', { id: 'operations' }, 'Operations'), writes && this.operations.length > 0 && h('button', { class: 'quiet', onclick: () => this.editOperation() }, 'Add operation')),
        this.operations.length === 0
          ? h('div', { class: 'empty' }, h('p', {}, 'An operation is one request that clients may make, with a schema for its parameters.'), writes && h('button', { class: 'quiet', onclick: () => this.editOperation() }, 'Add operation'))
          : this.ops));

    const rows = new Map();
    for (const key of keys) {
      const old = this.rows.get(key.id);
      const row = new Row(this, key);
      if (old?.status) row.update(old.status, old.history, this.ctx.api.now());
      if (old && !old.about.hidden) row.open(true);
      rows.set(key.id, row);
    }
    this.rows = rows;
    this.pool.replaceChildren(...[...rows.values()].map((r) => r.el));
    // An operation that is still the same keeps what was tried out with it.
    const shown = new Map();
    for (const op of this.operations) {
      const old = this.shown.get(op.name);
      const what = JSON.stringify([svc.status, op]);
      if (old?.what === what) shown.set(op.name, old);
      else shown.set(op.name, { what, ...this.operation(op, old?.about.hidden === false) });
    }
    this.shown = shown;
    this.ops.replaceChildren(...[...shown.values()].map((s) => s.el));
    if (keys.length === 0) this.sum.textContent = '';
  }

  update(pool) {
    if (!pool) return this.ctx.missing(this.name);
    for (const status of pool.keys) this.rows.get(status.key_id)?.update(status, pool.histories.get(status.key_id), pool.at);
    if (pool.keys.length > 0) this.sum.textContent = verdict(pool.keys);
  }

  edit() {
    const { svc, ctx } = this;
    return open({
      title: `Settings of ${svc.name}`,
      fields: serviceFields(svc),
      action: 'Save settings',
      submit: (v) => ctx.api.put(url.service(svc.name), serviceInput(v, svc)),
    }).then((done) => done && this.change('Settings saved', () => {}));
  }

  switch() {
    const { svc, ctx } = this;
    const active = svc.status === 'active';
    const set = () => ctx.api.put(url.service(svc.name), {
      name: svc.name, description: svc.description ?? '', base_url: svc.base_url, auth: svc.auth, policy: svc.policy, status: active ? 'disabled' : 'active',
    });
    if (!active) return this.change('Service enabled', set);
    return open({ title: `Disable ${svc.name}?`, intro: 'Loom will refuse every request to it until you enable it again.', action: 'Disable service', submit: set })
      .then((done) => done && this.change('Service disabled', () => {}));
  }

  delete() {
    const { svc, ctx, keys, operations } = this;
    const n = (list, word) => `${list.length} ${word}${list.length === 1 ? '' : 's'}`;
    return open({
      title: `Delete ${svc.name}?`,
      intro: `This also deletes ${n(keys, 'key')} and ${n(operations, 'operation')}. Loom cannot bring them back.`,
      action: 'Delete service',
      submit: () => ctx.api.delete(url.service(svc.name)),
    }).then(async (done) => {
      if (!done) return;
      this.close();
      await ctx.refresh();
      location.hash = '#/';
      announce('Service deleted');
    });
  }

  addKey() {
    return open({
      title: 'Add key', fields: keyFields(this.svc, null), action: 'Add key',
      submit: (v) => this.ctx.api.post(url.keys(this.name), keyInput(v)),
    }).then((done) => done && this.change('Key added', () => {}));
  }

  editKey(key) {
    return open({
      title: `Edit ${key.label}`, fields: keyFields(this.svc, key), action: 'Save key',
      submit: (v) => this.ctx.api.patch(url.key(this.name, key.id), keyInput(v)),
    }).then((done) => done && this.change('Key saved', () => {}));
  }

  replaceKey(key) {
    return open({
      title: `Replace ${key.label}`,
      intro: 'Requests in flight finish with the old key. Everything after that uses the new one.',
      fields: [{ name: 'secret', kind: 'secret', label: 'New key', hint: 'Loom encrypts it and never shows it again.' }],
      action: 'Replace key',
      submit: (v) => this.ctx.api.post(`${url.key(this.name, key.id)}/rotate`, v),
    }).then((done) => done && this.change('Key replaced', () => {}));
  }

  switchKey(key) {
    const active = key.status === 'active';
    return this.change(active ? 'Key disabled' : 'Key enabled', () => this.ctx.api.post(`${url.key(this.name, key.id)}/${active ? 'disable' : 'enable'}`));
  }

  deleteKey(key) {
    return open({
      title: `Delete ${key.label}?`,
      intro: 'Loom cannot bring it back. If you may need it again, disable it instead.',
      action: 'Delete key',
      submit: () => this.ctx.api.delete(url.key(this.name, key.id)),
    }).then((done) => done && this.change('Key deleted', () => {}));
  }

  operation(op, open) {
    const id = `op-${op.name}`;
    const about = h('div', { class: 'about', id });
    const set = (yes) => {
      about.hidden = !yes;
      toggle.setAttribute('aria-expanded', String(yes));
      if (yes && about.childElementCount === 0) about.replaceChildren(...this.describeOperation(op));
    };
    const toggle = h('button', { class: 'name', 'aria-controls': id, onclick: () => set(about.hidden) }, op.name);
    set(open);
    const el = h('li', { class: 'operation' },
      h('div', { class: 'line' }, toggle, h('span', { class: 'mono' }, `${op.spec.method} ${op.spec.path}`), op.spec.tool && h('span', { class: 'state' }, 'Agents can use it')),
      about);
    return { el, about };
  }

  describeOperation(op) {
    return [
      this.ctx.can('route:operation') && this.svc.status === 'active' && this.trial(op),
      h('details', {}, h('summary', {}, 'Definition'), h('pre', { class: 'mono', tabindex: '0' }, JSON.stringify(op.spec, null, 2))),
      this.writes && h('div', { class: 'actions' },
        h('button', { class: 'quiet', onclick: () => this.editOperation(op) }, 'Edit'),
        h('button', { class: 'quiet', onclick: () => this.deleteOperation(op) }, 'Delete')),
    ].filter(Boolean);
  }

  // trial sends a real request and shows which keys it went through.
  trial(op) {
    const input = field({ name: 'params', kind: 'json', rows: 6, label: 'Parameters', value: params(op.spec), hint: `Sends a real request to ${this.svc.name}.` });
    const general = h('div', { class: 'problem', role: 'alert', hidden: true });
    const result = h('div', { class: 'result', 'aria-live': 'polite' });
    const go = h('button', { type: 'submit', class: 'primary' }, 'Send request');
    const label = (id) => this.rows.get(id)?.key.label ?? id;
    const path = (attempts) => h('ol', { class: 'story' }, story(attempts, label).map((s) => h('li', { 'data-form': s.form }, h('span', {}, s.text), h('span', { class: 'faint' }, `${s.ms} ms`))));
    return h('form', { class: 'trial', novalidate: true, onsubmit: async (e) => {
      e.preventDefault();
      go.disabled = true;
      try {
        const values = input.read();
        clear([input], general);
        const res = await this.ctx.api.post(url.route, { service: this.svc.name, operation: op.name, params: values });
        const body = res.body === undefined ? (res.body_base64 ? 'The answer is not text.' : 'The answer has no body.') : JSON.stringify(res.body, null, 2);
        result.replaceChildren(path(res.attempts), h('pre', { class: 'mono', tabindex: '0' }, body));
      } catch (err) {
        // Loom names a parameter by its place, such as path/id.
        explain(err.fields?.length ? { fields: err.fields.map((d) => ({ field: `params/${d.field}`, message: d.message })) } : err, [input], general);
        result.replaceChildren(...(err.attempts?.length ? [path(err.attempts)] : []));
      } finally {
        go.disabled = false;
        this.ctx.pulse.soon();
      }
    } }, input.el, general, h('div', { class: 'actions' }, go), result);
  }

  editOperation(op) {
    return open({
      title: op ? `Edit ${op.name}` : 'Add operation',
      intro: op ? null : 'The method, the path, and a JSON Schema for each part of the request.',
      fields: [
        !op && { name: 'name', label: 'Name', props: { placeholder: 'get-item' } },
        { name: 'spec', kind: 'json', rows: 16, label: 'Definition', value: op?.spec ?? starter, hint: 'Add a "tool" with a "description" to let AI agents use it.' },
      ],
      action: op ? 'Save operation' : 'Add operation',
      submit: async (v) => {
        const name = op?.name ?? v.name;
        if (!name) throw Object.assign(new Error('Give the operation a name'), { field: 'name' });
        try {
          await this.ctx.api.put(url.operation(this.name, name), v.spec);
        } catch (err) {
          for (const d of err.fields ?? []) if (d.field !== 'name') d.field = `spec.${d.field}`;
          throw err;
        }
      },
    }).then((done) => done && this.change(op ? 'Operation saved' : 'Operation added', () => {}));
  }

  deleteOperation(op) {
    return open({
      title: `Delete ${op.name}?`,
      intro: 'Clients that call it will get an error.',
      action: 'Delete operation',
      submit: () => this.ctx.api.delete(url.operation(this.name, op.name)),
    }).then((done) => done && this.change('Operation deleted', () => {}));
  }
}
