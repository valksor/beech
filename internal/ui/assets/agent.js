// What an agent gets in one directory with one role, why not the rest, and what is not enforced.
import { pageText } from './api.js';
import { badge, facts, fold, h, list } from './dom.js';

const gaps = (entries) => (entries ?? []).map((gap) => h('div', { class: 'warning' },
  `Not enforced in ${gap.profile}: ${gap.reason}`));

const named = (name, ...rest) => h('div', {}, h('strong', {}, name), ' ', rest);

const why = (entry) => entry.reason && h('div', {}, `Why not: ${pageText(entry.reason)}`);

const item = (entry) => named(entry.name, badge(entry.kind), ' ', h('span', { class: 'muted' }, entry.package),
  h('div', { class: 'muted' }, entry.description), why(entry));

const hook = (entry) => named(entry.name, badge(entry.event), ' ', entry.matcher && `on ${entry.matcher} `,
  h('span', { class: 'muted' }, entry.package), entry.required && badge('required', 'warn'),
  h('div', {}, entry.state === 'on' ? 'Runs' : `Does not run: ${pageText(entry.state)}`),
  entry.command && h('code', {}, entry.command), gaps(entry.not_enforced));

const projectHook = (entry) => named(entry.event, entry.matcher && `on ${entry.matcher} `,
  h('span', { class: 'muted' }, entry.file), h('div', {}, pageText(entry.state)), entry.command && h('code', {}, entry.command),
  gaps(entry.not_enforced), entry.wrapper && h('div', { class: 'warning' }, entry.wrapper));

const server = (entry) => named(entry.name, h('span', { class: 'muted' }, entry.package),
  entry.missing?.length > 0 && h('div', { class: 'warning' }, `Missing: ${entry.missing.join(', ')}`),
  why(entry) || h('div', {}, 'Offered'));

const program = (entry) => named(entry.name, h('span', { class: 'muted' }, entry.package),
  h('div', {}, h('code', {}, entry.command.join(' '))), why(entry));

const value = (entry) => named(entry.name, `= ${entry.value}`,
  h('div', { class: 'muted' }, `from the rule ${entry.rule} for ${entry.package || entry.server}`));

const profile = (entry) => named(entry.id, badge(entry.status, ['present', 'host'].includes(entry.status) ? 'good' : 'warn'),
  facts([['Entry', entry.detail], ['Hooks', [entry.hook_status, entry.hook_detail].filter(Boolean).join(': ')],
    ['Shell wrapper', [entry.wrapper_status, entry.wrapper_detail].filter(Boolean).join(': ')]]));

const sandboxed = (entry) => named(entry.package, entry.other_source && badge('grant of another source', 'warn'),
  entry.seems_to_need?.length > 0 && h('div', { class: 'muted' }, `Seems to need: ${entry.seems_to_need.join(' ')}`));

function sections(seen) {
  const part = (title, entries, row, empty) => fold(`${title} (${entries.length})`,
    () => list(entries.map(row), empty));
  return [
    seen.problems.length > 0 && h('ul', { class: 'problems' }, seen.problems.map((text) => h('li', {}, pageText(text)))),
    facts([['Rules that match', seen.rules], ['Sends data', seen.can_send_data], ['May need a mirrored home',
      seen.fixed_paths]]),
    part('Offered to the agent', seen.offered, item, 'The agent gets no item here.'),
    part('Turned on, and not offered', seen.not_offered, item, 'Nothing is held back.'),
    part('Packages not chosen', seen.not_chosen, (entry) => named(entry.package, h('div', {}, pageText(entry.reason))),
      'Each package was read.'),
    part('Not run by Beech', seen.not_run, (entry) => named(entry.name, badge(entry.kind), ' ',
      h('span', { class: 'muted' }, entry.package || entry.marketplace)), 'Beech runs all that is there.'),
    part('Hooks', seen.hooks, hook, 'No installed package has a hook.'),
    part('Project hooks', seen.project_hooks, projectHook, 'The project declares no hook.'),
    part('MCP servers', seen.servers, server, 'No MCP server here.'),
    part('Programs', seen.programs, program, 'No declared program.'),
    part('Sandboxed packages', seen.sandbox, sandboxed, 'No package runs in the sandbox here.'),
    part('Values from rules', seen.values, value, 'The rules give no value.'),
    part('Client profiles', seen.profiles, profile, 'No client is connected. Run "beech connect".'),
  ];
}

// agentPanel has the picker. show reads the directory answer, and keeps what a person picked.
export function agentPanel({ state, picked, show }) {
  const directories = [...new Set([...state.rules.map((rule) => rule.directory),
    ...state.projects.map((project) => project.directory)].filter(Boolean))];
  const roles = Object.keys(state.roles).filter((role) => role !== 'default').sort();
  const directory = h('input', {
    id: 'agent-directory', list: 'directories', value: picked.directory, placeholder: '/path/to/project',
    autocomplete: 'off', spellcheck: 'false', required: true,
  });
  const role = h('select', { id: 'agent-role' }, h('option', { value: '' }, 'default'),
    roles.map((name) => h('option', { value: name }, name)));
  role.value = picked.role;
  return h('section', { class: 'agent', 'aria-labelledby': 'agent-title' },
    h('h2', { id: 'agent-title' }, 'What an agent gets'),
    h('form', { class: 'picker', onsubmit: (event) => { event.preventDefault(); show(directory.value.trim(), role.value); } },
      h('div', { class: 'field grow' }, h('label', { for: 'agent-directory' }, 'Directory'), directory,
        h('datalist', { id: 'directories' }, directories.map((path) => h('option', { value: path })))),
      h('div', { class: 'field' }, h('label', { for: 'agent-role' }, 'Role'), role),
      h('button', { type: 'submit' }, 'Show')),
    picked.error && h('p', { class: 'error', role: 'alert' }, picked.error),
    picked.loading && h('p', { role: 'status' }, 'Loading.'),
    picked.seen && sections(picked.seen));
}
