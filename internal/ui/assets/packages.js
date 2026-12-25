import { pageText } from './api.js';
import { badge, facts, fold, h, list } from './dom.js';
import { ownSection, programForm, secretForm, serverRow, valueRows } from './servers.js';

const installed = (state) => state.sources.flatMap((source) => source.marketplace.packages.map((pkg) => ({
  pkg, key: `${pkg.name}@${source.marketplace.name}`,
})));

export const packageKeys = (state) => installed(state).map((entry) => entry.key).sort();

// offeredState says for an item what the picked directory and role get.
function offeredState(seen, key, item) {
  if (!seen) return undefined;
  const same = (entry) => entry.package === key && entry.kind === item.kind && entry.name.split(':').pop() === item.name;
  if (seen.offered.some(same)) return badge('offered', 'good');
  const held = seen.not_offered.find(same);
  return held ? badge(`not offered: ${pageText(held.reason)}`, 'warn') : badge('not turned on');
}

const itemRow = (seen, key) => (item) => h('div', {}, h('strong', {}, item.name), ' ', badge(item.kind), ' ',
  item.person_only && badge('only a person can run it'), ' ', offeredState(seen, key, item),
  h('div', { class: 'muted' }, item.description));

function body({ pkg, key }, context, items) {
  const { state, picked, act } = context;
  const servers = state.servers.servers.filter((entry) => entry.package === key);
  const options = state.options.options.filter((option) => option.package === key || option.package === pkg.name);
  const programs = state.programs.programs.filter((program) => program.package === key);
  const components = (pkg.components ?? []).filter((component) => component.kind !== 'user-config');
  return [
    facts([['Description', pkg.description], ['License', pkg.license], ['Grant', state.grants[key] && 'yes, see Rules and projects'],
      ['Not available', pkg.unavailable && pageText(pkg.unavailable)]]),
    h('h4', {}, `Items (${items.length})`),
    list(items.map(itemRow(picked.seen, key)), 'No item.'),
    components.length > 0 && [h('h4', {}, 'What it can run, and what Beech does not run'),
      list(components.map((component) => h('div', {}, badge(component.kind), ' ', component.name, ' ',
        h('span', { class: 'muted' }, component.file))), '')],
    servers.length > 0 && [h('h4', {}, 'MCP servers'), list(servers.map((server) => serverRow(server, context)), '')],
    options.length > 0 && [h('h4', {}, 'Options'), list(options.map((option) => h('div', { class: 'line' },
      h('span', { class: 'grow' }, h('strong', {}, option.title || option.key), ' ', badge(option.state,
        option.state === 'missing' ? 'warn' : undefined), option.value && [' ', h('span', { class: 'exact' }, option.value)]),
      h('button', {
        type: 'button',
        onclick: () => act({
          action: 'option-set', body: { package: option.package, key: option.key },
          title: `Set ${option.key} of ${option.package}`, button: 'Set option',
        }),
      }, 'Set'),
      (option.state === 'set' || option.state === 'not used') && h('button', {
        type: 'button', class: 'danger',
        onclick: () => act({
          action: 'option-remove', body: { package: option.package, key: option.key },
          title: `Remove ${option.key} of ${option.package}`, button: 'Remove option', danger: true,
          note: 'Beech forgets the value of this option.',
        }),
      }, 'Remove'))), '')],
    h('h4', {}, 'Secrets'),
    valueRows(state.secrets.values.filter((value) => value.package === pkg.name), context),
    fold('Set a secret', () => secretForm(context, key, servers.map((server) => server.server))),
    h('h4', {}, 'Declared programs'),
    list(programs.map((program) => h('div', { class: 'line' },
      h('span', { class: 'grow' }, h('strong', {}, program.name), ' ', h('code', {}, program.command.join(' ')),
        program.arguments && ' with arguments of the agent', program.problem && h('div', { class: 'warning' }, program.problem)),
      h('button', {
        type: 'button', class: 'danger',
        onclick: () => act({
          action: 'program-remove', body: { name: program.name }, title: `Remove the program ${program.name}`,
          button: 'Remove program', danger: true, note: 'An agent can then not run it as a read-only program.',
        }),
      }, 'Remove'))), 'No declared program.'),
    fold('Declare a program', () => programForm(context, key)),
  ];
}

export function packages(context) {
  const { state, target } = context;
  const all = installed(state);
  const results = h('div', {});
  const search = h('input', { type: 'search', id: 'filter', autocomplete: 'off', spellcheck: 'false' });
  const draw = () => {
    const wanted = search.value.trim().toLowerCase();
    const has = (text) => String(text ?? '').toLowerCase().includes(wanted);
    const found = all.map((entry) => {
      const every = entry.pkg.items ?? [];
      if (!wanted || has(entry.key) || has(entry.pkg.description)) return { entry, items: every };
      return { entry, items: every.filter((item) => has(item.name) || has(item.description)) };
    }).filter((match) => !wanted || match.items.length > 0 || has(match.entry.key));
    results.replaceChildren(list(found.map(({ entry, items }) => fold(
      [h('strong', {}, entry.key), ' ', badge(entry.pkg.version ?? 'no version'), ' ', `${items.length} items`],
      () => body(entry, context, items),
      entry.key === target || (wanted !== '' && found.length < 4),
    )), all.length === 0 ? 'There is no package yet. Add a source first.' : 'No package matches.'));
  };
  search.addEventListener('input', draw);
  draw();
  return [
    h('h2', {}, 'Packages'),
    h('div', { class: 'field' }, h('label', { for: 'filter' }, 'Find a package or an item'), search),
    results,
    ownSection(context),
  ];
}
