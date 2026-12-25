// Each text reaches the page through here, as a text node. Nothing is ever read as markup or code.

// exact shows control, format and other unprintable characters as the terminal does.
function exact(value) {
  return String(value).replace(/[^\p{L}\p{M}\p{N}\p{P}\p{S} ]/gu, (found) => {
    let escaped = '';
    for (let i = 0; i < found.length; i += 1) escaped += `\\u${found.charCodeAt(i).toString(16).padStart(4, '0')}`;
    return escaped;
  });
}

// safe is exact, and a long run of spaces becomes a mark, as in the terminal.
export const safe = (value) => exact(value).replace(/ {9,}/g, (run) => `[${run.length} spaces]`);

// asIs is a line of the difference of files, which keeps its spaces.
export const asIs = (text) => document.createTextNode(`${exact(text)}\n`);

export function h(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) {
    if (value === undefined || value === null || value === false) continue;
    if (name.startsWith('on')) node.addEventListener(name.slice(2), value);
    else if (name === 'value') node.value = value;
    else if (name === 'checked') node.checked = true;
    else node.setAttribute(name, value === true ? '' : safe(value));
  }
  node.append(...children.flat(Infinity)
    .filter((child) => child !== undefined && child !== null && child !== false && child !== '')
    .map((child) => (child instanceof Node ? child : safe(child))));
  return node;
}

// block shows each text as a block of its own, with the lines that wrap indented, so that no part of a text can pass
// for a line of its own. A line break inside a text stays visible.
export const block = (texts) => texts.map((text) => h('span', { class: 'text' }, text));

// link makes a link only of an https address. All else stays text.
export function link(address) {
  let https = false;
  try {
    https = new URL(address).protocol === 'https:';
  } catch {
    https = false;
  }
  return https ? h('a', { href: address, rel: 'noopener noreferrer', target: '_blank' }, address) : h('span', {}, address);
}

// facts is a list of names and values. A value that is empty is left out.
export function facts(pairs) {
  const shown = pairs.filter(([, value]) => value !== undefined && value !== null && value !== '' && value !== false
    && !(Array.isArray(value) && value.length === 0));
  return h('dl', { class: 'facts' }, shown.map(([name, value]) => h('div', {}, h('dt', {}, name),
    h('dd', {}, Array.isArray(value) && typeof value[0] === 'string' ? value.join(', ') : value))));
}

export const list = (items, empty) => (items.length === 0
  ? h('p', { class: 'empty' }, empty)
  : h('ul', { class: 'rows' }, items.map((item) => h('li', {}, item))));

export const badge = (text, tone) => h('span', { class: tone ? `badge ${tone}` : 'badge' }, text);

// fold builds its content when a person opens it first, so that long lists cost nothing until then.
export function fold(summary, build, open = false) {
  const node = h('details', {}, h('summary', {}, summary));
  let built = false;
  const fill = () => {
    if (built || !node.open) return;
    built = true;
    node.append(h('div', { class: 'folded' }, build()));
  };
  node.addEventListener('toggle', fill);
  if (open) {
    node.open = true;
    fill();
  }
  return node;
}

export const day = (time) => (time ? String(time).slice(0, 16).replace('T', ' ') : '');
