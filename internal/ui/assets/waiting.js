// What waits for an answer of a person, at the top of each view.
import { pageText } from './api.js';
import { badge, h } from './dom.js';

const item = (tone, label, text, button, run) => h('li', {}, badge(label, tone), h('span', { class: 'grow' }, text),
  button && h('button', { type: 'button', onclick: run }, button));

function sources(state, act) {
  return state.sources.flatMap((source) => {
    const name = source.marketplace.name;
    return [
      source.waiting && item('warn', 'Update', `${name}: commit ${source.waiting.commit.slice(0, 12)} waits, because ${
        source.waiting.reasons.join('; ')}`, 'Review update', () => act({
        action: 'source-update', body: { source: name }, title: `Update ${name}`, button: 'Update source',
      })),
      source.unapproved && item('warn', 'Update', `${name}: after a new approval, this Beech ${source.unapproved.join(', ')}`,
        'Review update', () => act({
          action: 'source-update', body: { source: name }, title: `Update ${name}`, button: 'Update source',
        })),
      source.last_error && item('bad', 'Check failed', `${name}: ${pageText(source.last_error)}`),
    ];
  });
}

function projects(state, act) {
  return state.projects.flatMap((project) => [
    project.waiting?.length > 0 && item('warn', 'Project hooks', `${project.directory}: ${project.waiting.join('; ')}`,
      'Review changed hooks', () => act({
        action: 'project-approve', body: { directory: project.directory },
        title: `Approve the hooks of ${project.directory}`, button: 'Approve hooks',
      })),
  ]);
}

function servers(state, act) {
  return state.servers.servers.map((server) => server.waiting_marks?.length > 0 && item('warn', 'Read-only marks',
    `${server.name}: ${server.waiting_marks.join(', ')}`, 'Review marks', () => act({
      action: 'server-approve', body: { server: server.name },
      title: `Approve read-only marks of ${server.name}`, button: 'Approve marks',
    })));
}

function values(state, act) {
  const missing = (state.secrets.missing ?? []).map((value) => item('warn', 'Secret missing',
    `${value.server} of ${value.package || 'your servers'} needs ${value.variable}`, value.command && 'Set secret', () => act({
      action: 'secret-set', title: `Set ${value.variable}`, button: 'Set secret',
      body: { package: value.package, server: value.server, variable: value.variable },
    })));
  const options = state.options.options.filter((option) => option.state === 'missing').map((option) => item('warn',
    'Option missing', `${option.package} needs ${option.title || option.key}`, 'Set option', () => act({
      action: 'option-set', body: { package: option.package, key: option.key },
      title: `Set ${option.key} of ${option.package}`, button: 'Set option',
    })));
  return [...missing, ...options];
}

function logins(running, servers) {
  // A server that was removed has nothing left to wait for.
  const open = Object.entries(running).filter(([name, login]) => login.state !== 'done'
    && servers.some((server) => server.name === name));
  return open.map(([name, login]) => (
    login.state === 'waiting'
      ? item(undefined, 'Login', `${name}: waiting for you to log in with your browser`)
      : item('bad', 'Login failed', `${name}: ${pageText(login.error)}`)));
}

export function waiting({ state, logins: running, act }) {
  const found = [...sources(state, act), ...projects(state, act), ...servers(state, act), ...values(state, act),
    ...logins(running, state.servers.servers)].filter(Boolean);
  const problems = [...new Set([...state.problems, ...state.servers.problems, ...state.secrets.problems,
    ...state.options.problems, ...state.programs.problems])];
  return h('section', { class: 'waiting', 'aria-labelledby': 'waiting-title' },
    h('h2', { id: 'waiting-title' }, found.length > 0 ? `Waiting for you (${found.length})` : 'Nothing waits for you'),
    found.length > 0 && h('ul', { class: 'rows' }, found),
    problems.length > 0 && h('ul', { class: 'problems' }, problems.map((text) => h('li', {}, pageText(text)))));
}
