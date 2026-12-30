import { h } from './dom.js';
import { divide, periodOptions, total } from './logic.js';

let count = 0;

// Each kind of field makes its controls and reads a value back from them.
const kinds = {
  text: (f, id) => {
    const input = h('input', { id, type: 'text', autocomplete: 'off', spellcheck: 'false', value: f.value ?? '', ...f.props });
    return { controls: input, read: () => input.value.trim() };
  },
  secret: (f, id) => {
    const input = h('input', { id, type: 'password', autocomplete: 'off', class: 'mono', ...f.props });
    const show = h('button', { type: 'button', class: 'quiet', 'aria-pressed': 'false', onclick: () => {
      const hidden = input.type === 'password';
      input.type = hidden ? 'text' : 'password';
      show.textContent = hidden ? 'Hide' : 'Show';
      show.setAttribute('aria-pressed', String(hidden));
    } }, 'Show');
    return { controls: h('div', { class: 'pair' }, input, show), read: () => input.value };
  },
  number: (f, id) => {
    const input = h('input', { id, type: 'number', min: 1, step: 1, value: f.value ?? '', ...f.props });
    return {
      controls: input,
      read: () => {
        // Browsers report something like 1e as an empty value too, but only a field
        // that is really empty means that nothing is set.
        if (input.value === '' && !input.validity.badInput) return undefined;
        const n = input.valueAsNumber;
        // Loom would complain about a Go type, or about the two numbers of a limit,
        // which nobody has typed.
        if (!Number.isInteger(n) || n < 1) throw Object.assign(new Error('must be a whole number above 0'), { field: f.name });
        return n;
      },
    };
  },
  choice: (f, id) => {
    const select = h('select', { id, ...f.props }, f.options.map((o) => h('option', { value: o.value, selected: o.value === f.value }, o.label)));
    return { controls: select, read: () => select.value };
  },
  many: (f, id) => {
    const boxes = f.options.map((o) => h('input', { type: 'checkbox', value: o, checked: f.value?.includes(o) }));
    return {
      controls: h('div', { id, class: 'many', role: 'group' }, boxes.map((b) => h('label', {}, b, b.value))),
      read: () => boxes.filter((b) => b.checked).map((b) => b.value),
    };
  },
  date: (f, id) => {
    // Loom stores a moment, and here is the day it falls on for the reader. The
    // moment stays as it is unless another day is chosen.
    const at = f.value && new Date(f.value);
    const shown = at ? new Date(at - at.getTimezoneOffset() * 60_000).toISOString().slice(0, 10) : '';
    const input = h('input', { id, type: 'date', value: shown });
    const chosen = () => (input.value ? new Date(`${input.value}T00:00:00`).toISOString() : undefined);
    return { controls: input, read: () => (input.value === shown ? f.value : chosen()) };
  },
  limit: (f, id) => {
    // One number stands for the two that Loom keeps. They stay as they are unless
    // another limit is entered.
    const shown = f.value && total(f.value);
    const requests = kinds.number({ name: f.name, value: shown, props: { placeholder: 'No limit' } }, id);
    const known = periodOptions.some((o) => o.value === f.value?.per);
    const options = f.value && !known ? [...periodOptions, { value: f.value.per, label: f.value.per }] : periodOptions;
    const per = h('select', { 'aria-label': 'Period' }, options.map((o) => h('option', { value: o.value, selected: o.value === (f.value?.per ?? '1m0s') }, `per ${o.label}`)));
    return {
      controls: h('div', { class: 'pair' }, requests.controls, per),
      read: () => {
        const n = requests.read();
        if (n === undefined) return undefined;
        if (n === shown && per.value === f.value.per) return f.value;
        return divide(n, per.value, f.value);
      },
    };
  },
  json: (f, id) => {
    const area = h('textarea', { id, class: 'mono', spellcheck: 'false', rows: f.rows ?? 14, value: JSON.stringify(f.value, null, 2) });
    return {
      controls: area,
      read: () => {
        try {
          return JSON.parse(area.value);
        } catch (err) {
          throw Object.assign(new Error(`This is not valid JSON. ${err.message}`), { field: f.name });
        }
      },
    };
  },
};

// field puts a label, a hint and a place for errors around the controls.
export function field(f) {
  const id = `f${++count}`;
  const { controls, read } = kinds[f.kind ?? 'text'](f, id);
  const problem = h('p', { class: 'problem', id: `${id}-p`, hidden: true });
  const hint = f.hint && h('p', { class: 'hint', id: `${id}-h` }, f.hint);
  const control = controls.id === id ? controls : controls.querySelector(`#${id}`);
  control.setAttribute('aria-describedby', `${hint ? `${id}-h ` : ''}${id}-p`);
  return {
    name: f.name,
    when: f.when,
    read,
    control,
    el: h('div', { class: 'field' }, h('label', { for: id }, f.label, f.optional && h('span', { class: 'optional' }, ' optional')), controls, hint, problem),
    complain(text) {
      problem.textContent = text;
      problem.hidden = !text;
      if (text) control.setAttribute('aria-invalid', 'true');
      else control.removeAttribute('aria-invalid');
    },
  };
}

const sentence = (text) => text.charAt(0).toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? '' : '.');

// clear takes back what explain said.
export function clear(fields, general) {
  for (const f of fields) f.complain('');
  general.hidden = true;
}

// explain shows a failure where it belongs: at the field it is about, or in
// general if there is none.
export function explain(err, fields, general) {
  const rest = [];
  clear(fields, general);
  const place = (name, message) => {
    const owner = fields.filter((f) => name === f.name || name.startsWith(`${f.name}.`) || name.startsWith(`${f.name}/`))
      .sort((a, b) => b.name.length - a.name.length)[0];
    const part = owner ? name.slice(owner.name.length + 1) : name;
    const text = part ? `${part}: ${message}` : sentence(message);
    if (owner) owner.complain(text);
    else rest.push(text);
  };
  if (err.field) place(err.field, err.message);
  else if (err.fields?.length) err.fields.forEach((d) => place(d.field, d.message));
  else rest.push(sentence(err.message));
  general.replaceChildren(...rest.map((t) => h('p', {}, t)));
  general.hidden = rest.length === 0;
  fields.find((f) => f.control.getAttribute('aria-invalid'))?.control.focus();
}

// open shows a dialog with a form. submit gets the values by field name; the
// dialog stays open if it fails. The result tells whether it succeeded. A field
// with a when is only there, and only has a value, while that is true.
export function open({ title, intro, fields = [], action, submit }) {
  const made = fields.filter(Boolean).map(field);
  const values = () => {
    const out = {};
    for (const f of made) if (!f.when || f.when(out)) out[f.name] = f.read();
    return out;
  };
  const adapt = () => {
    const choices = {};
    for (const f of made) {
      if (f.control.tagName === 'SELECT') choices[f.name] = f.read();
      if (f.when) f.el.hidden = !f.when(choices);
    }
  };
  const general = h('div', { class: 'problem', role: 'alert', hidden: true });
  const go = h('button', { type: 'submit', class: 'primary' }, action);
  const cancel = h('button', { type: 'button', class: 'quiet', onclick: () => dialog.close() }, 'Cancel');
  let done = false;
  const form = h('form', { novalidate: true, onchange: adapt, onsubmit: async (e) => {
    e.preventDefault();
    go.disabled = true;
    try {
      await submit(values());
      done = true;
      dialog.close();
    } catch (err) {
      explain(err, made, general);
    } finally {
      go.disabled = false;
    }
  } }, h('h2', { id: 'dialog-title' }, title), intro && h('p', { class: 'intro' }, intro), general, made.map((f) => f.el), h('div', { class: 'actions' }, go, cancel));
  const dialog = h('dialog', { 'aria-labelledby': 'dialog-title' }, form);
  adapt();
  document.body.append(dialog);
  dialog.showModal();
  (made[0]?.control ?? cancel).focus();
  return new Promise((resolve) => {
    dialog.addEventListener('close', () => {
      dialog.remove();
      resolve(done);
    });
  });
}

// reveal shows a token for the only time it can be seen.
export function reveal({ title, text, token }) {
  const out = h('output', { class: 'token mono' }, token);
  const copy = h('button', { class: 'primary', onclick: async () => {
    try {
      await navigator.clipboard.writeText(token);
      copy.textContent = 'Copied';
    } catch { // without TLS a browser gives no access to the clipboard
      getSelection().selectAllChildren(out);
      copy.textContent = 'Selected, now copy it';
    }
  } }, 'Copy token');
  const dialog = h('dialog', { 'aria-labelledby': 'dialog-title' }, h('div', {},
    h('h2', { id: 'dialog-title' }, title), h('p', { class: 'intro' }, text), out,
    h('div', { class: 'actions' }, copy, h('button', { class: 'quiet', onclick: () => dialog.close() }, 'Close'))));
  document.body.append(dialog);
  dialog.showModal();
  dialog.addEventListener('close', () => dialog.remove());
}
