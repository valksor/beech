import { h } from './dom.js';

let count = 0;

// One line is one value, and spaces are part of it. Only a line with nothing in it is left out.
const lines = (text) => text.split('\n').filter(Boolean);

const readers = {
  // What a person did not change stays as it was stored.
  text: (input, start) => (input.value === start ? start : input.value.trim()),
  area: (input) => input.value,
  list: (input) => lines(input.value),
  pairs: (input) => Object.fromEntries(lines(input.value).map((line) => {
    const at = line.indexOf('=');
    return at < 0 ? [line, ''] : [line.slice(0, at), line.slice(at + 1)];
  })),
  check: (input) => input.checked,
  select: (input) => input.value,
};

function control(field, value, id) {
  const common = { id, name: field.name, required: field.required, 'aria-describedby': field.hint && `${id}-hint` };
  switch (field.kind) {
    case 'check':
      return h('input', { ...common, type: 'checkbox', checked: value });
    case 'select':
      return h('select', common, field.options.map(([option, label]) => h('option', { value: option }, label)));
    case 'list':
    case 'pairs':
    case 'area':
      return h('textarea', { ...common, rows: field.rows ?? 3, spellcheck: 'false' });
    default:
      return h('input', {
        ...common, type: field.type ?? 'text', readonly: field.fixed, autocomplete: 'off', spellcheck: 'false',
      });
  }
}

const asText = (kind, value) => {
  if (kind === 'list') return (value ?? []).join('\n');
  if (kind === 'pairs') return Object.entries(value ?? {}).map(([name, set]) => `${name}=${set}`).join('\n');
  return value ?? '';
};

// given leaves out what is empty, so that a save adds no field that the entry did not have.
export const given = (entry) => Object.fromEntries(Object.entries(entry).filter(([, value]) => (
  typeof value !== 'object' || value === null || Object.keys(value).length > 0)));

// A field or a list keeps one value on each line, so a line break inside a value does not come through it.
const broken = (value) => (typeof value === 'string' ? /[\r\n]/.test(value)
  : Boolean(value) && typeof value === 'object' && Object.entries(value).flat().some(broken));

// unkeepable says why the page would change an entry that it saves again, and where to change it.
export const unkeepable = (why, where) => h('p', { class: 'note' },
  `${why}, so this page cannot keep it as it is. To change this entry, use ${where}.`);

// form makes labeled fields and one button. submit gets the values by the names of the fields.
// A change form has in start the entry as it is, and in command what can change it when the page cannot.
export function form(fields, button, submit, start = {}, command = '') {
  if (fields.some((field) => broken(start[field.name]))) {
    return unkeepable('A value has a line break', `"${command}" in a terminal`);
  }
  const inputs = [];
  const rows = fields.map((field) => {
    count += 1;
    const id = `field-${count}`;
    const input = control(field, start[field.name], id);
    if (field.kind !== 'check' && start[field.name] !== undefined) input.value = asText(field.kind, start[field.name]);
    inputs.push([field, input, input.value]);
    const label = h('label', { for: id }, field.label);
    const hint = field.hint && h('p', { class: 'hint', id: `${id}-hint` }, field.hint);
    return field.kind === 'check'
      ? h('div', { class: 'field check' }, input, label, hint)
      : h('div', { class: 'field' }, label, input, hint);
  });
  return h('form', {
    onsubmit: (event) => {
      event.preventDefault();
      submit(Object.fromEntries(inputs.map(([field, input, first]) => [
        field.name, readers[field.kind ?? 'text'](input, first),
      ])));
    },
  }, rows, h('button', { type: 'submit' }, button));
}
