// MCP servers, secrets, logins and declared programs.
import { call, pageText } from './api.js';
import { badge, block, day, fold, h, list } from './dom.js';
import { form } from './forms.js';

const isOwn = (state, server) => !state.sources.some((source) => source.marketplace.packages.some(
  (pkg) => `${pkg.name}@${source.marketplace.name}` === server.package));

export function serverRow(server, { act }) {
  const tools = h('div', { role: 'status' });
  const test = async (event) => {
    const button = event.currentTarget;
    button.disabled = true;
    tools.replaceChildren('Beech starts the server.');
    try {
      const found = await call('/api/check', { server: server.name });
      tools.replaceChildren(h('pre', { class: 'lines', tabindex: '0' }, block(found.lines ?? [])),
        found.error ? h('p', { class: 'error' }, block(pageText(found.error).split('\n'))) : '',
        // The row has the button already when an earlier start showed the marks.
        found.waiting_marks?.length > 0 && !(server.waiting_marks?.length > 0) ? approve() : '');
    } catch (error) {
      tools.replaceChildren(h('p', { class: 'error' }, error.message));
    }
    button.disabled = false;
  };
  const change = (action, title, button, extra) => h('button', {
    type: 'button', class: extra?.danger ? 'danger' : undefined,
    onclick: () => act({ action, body: { server: server.name }, title, button, ...extra }),
  }, button);
  const approve = () => change('server-approve', `Approve read-only marks of ${server.name}`, 'Approve marks');
  return h('div', {},
    h('div', { class: 'line' },
      h('span', { class: 'grow' }, h('strong', {}, server.name), ' ', badge(server.transport ?? 'unknown'), ' ',
        server.login && badge('logged in', 'good'),
        server.problem && h('div', { class: 'warning' }, server.problem),
        server.missing?.length > 0 && h('div', { class: 'warning' }, `Missing: ${server.missing.join(', ')}`),
        server.waiting_marks?.length > 0 && h('div', { class: 'warning' },
          `Read-only marks that wait: ${server.waiting_marks.join(', ')}`)),
      h('button', { type: 'button', onclick: test }, 'Test'),
      server.waiting_marks?.length > 0 && approve(),
      server.login && change('logout', `Log out of ${server.name}`, 'Log out',
        { note: 'Beech forgets the login of this server.' })),
    server.transport === 'http' && fold('Log in', () => form([
      { name: 'client_id', label: 'Client ID (only if the service needs one)' },
      { name: 'client_secret', label: 'Client secret (only with a client ID)', type: 'password' },
      { name: 'scopes', label: 'Scopes (optional)', kind: 'list', hint: 'One on each line.' },
    ], 'Look at the login', (values) => act({
      action: 'login', body: { server: server.name, ...values }, title: `Log in to ${server.name}`, button: 'Log in',
    }))),
    tools);
}

export function valueRows(values, { act }) {
  return list(values.map((value) => {
    const pkg = value.package && value.marketplaces?.length ? `${value.package}@${value.marketplaces[0]}` : value.package;
    return h('div', { class: 'line' },
      h('span', { class: 'grow' }, h('strong', {}, value.variable), ' ',
        h('span', { class: 'muted' }, value.server ? `for the server ${value.server}` : 'for its programs'), ' ',
        value.expired && badge('expired', 'bad'), !value.used && badge('not used', 'warn'),
        h('div', { class: 'muted' }, `set ${day(value.set)}${value.expires ? `, expires ${value.expires}` : ''}`)),
      !value.option && h('button', {
        type: 'button', class: 'danger',
        onclick: () => act({
          action: 'secret-remove', body: { package: pkg, server: value.server ?? '', variable: value.variable },
          title: `Remove ${value.variable}`, button: 'Remove secret', danger: true,
          note: 'Beech forgets this value, and what needs it cannot use it.',
        }),
      }, 'Remove'));
  }), 'No stored secret.');
}

export function secretForm({ act }, pkg, servers) {
  const choices = [...servers.map((name) => [name, `The server ${name}`])];
  if (pkg) choices.push(['', 'The programs that "beech run" starts']);
  return form([
    { name: 'server', label: 'Who gets the value', kind: 'select', options: choices },
    { name: 'variable', label: 'Name of the variable', required: true },
    { name: 'expires', label: 'Expires (optional)', type: 'date' },
  ], 'Look where it goes', (values) => act({
    action: 'secret-set', body: { package: pkg, ...values }, title: `Set ${values.variable}`, button: 'Set secret',
  }));
}

export function programForm({ act }, pkg) {
  return form([
    { name: 'name', label: 'Name', required: true },
    { name: 'command', label: 'Command', kind: 'list', required: true, hint: 'One word on each line. Use a program of the package, or sh, python3 or node and then a script of the package.' },
    { name: 'arguments', label: 'The agent can add arguments', kind: 'check' },
    { name: 'description', label: 'Description (optional)' },
  ], 'Look at the program', (values) => act({
    action: 'program-add', body: { package: pkg, ...values }, title: `Declare the program ${values.name}`,
    button: 'Declare program',
  }));
}

// ownSection has the MCP servers that a person added.
export function ownSection(context) {
  const { state, act } = context;
  const own = state.servers.servers.filter((server) => isOwn(state, server));
  const problem = h('p', { class: 'error', role: 'alert' });
  return [
    h('h2', {}, 'Your own MCP servers'),
    list(own.map((server) => h('div', {}, serverRow(server, context),
      fold('Set a secret', () => secretForm(context, '', [server.name])),
      h('button', {
        type: 'button', class: 'danger',
        onclick: () => act({
          action: 'server-remove', body: { name: server.name }, title: `Remove the server ${server.name}`,
          button: 'Remove server', danger: true, note: 'No agent gets the tools of this server any more.',
        }),
      }, 'Remove server'))), 'You added no server.'),
    valueRows(state.secrets.values.filter((value) => !value.package), context),
    fold('Add a server', () => [form([
      { name: 'name', label: 'Name', required: true },
      {
        name: 'declaration', label: 'Declaration as JSON', kind: 'area', required: true, rows: 5,
        hint: 'For example {"type":"http","url":"https://example.invalid/mcp"}. Write a secret as ${NAME}.',
      },
    ], 'Look at the server', (values) => {
      let declaration;
      try {
        declaration = JSON.parse(values.declaration);
      } catch {
        problem.textContent = 'The declaration is not JSON.';
        return;
      }
      act({ action: 'server-add', body: { name: values.name, declaration }, title: `Add the server ${values.name}`, button: 'Add server' });
    }), problem]),
  ];
}
