// Rules, projects and grants.
import { badge, facts, fold, h, list } from './dom.js';
import { form, given, unkeepable } from './forms.js';
import { packageKeys } from './packages.js';

const names = (label, name, hint) => ({ name, label, kind: 'list', hint: hint ?? 'One on each line.' });

const mirrored = (home) => Object.entries(home ?? {}).map(([key, value]) => (value.link ? `${key}=${value.link.join(',')}` : key));

const homes = (lines) => Object.fromEntries(lines.map((line) => {
  const at = line.indexOf('=');
  return at < 0 ? [line, {}] : [line.slice(0, at), { link: line.slice(at + 1).split(',') }];
}));

function ruleForm({ act }, rule) {
  // The field of the mirrored homes separates the names by commas, as the flag does.
  if (Object.values(rule?.home ?? {}).some((home) => home.link?.some((name) => name.includes(',')))) {
    return unkeepable('A linked name has a comma', 'config.json in the folder of Beech');
  }
  const required = rule?.required ?? [];
  return form([
    { name: 'name', label: 'Name', required: true, fixed: Boolean(rule) },
    { name: 'directory', label: 'Directory (empty for everywhere)' },
    { name: 'global', label: 'Everywhere', kind: 'check' },
    names('Packages to turn on', 'packages', 'One on each line, as package@marketplace.'),
    names('Items to turn on', 'items'),
    names('Turned off', 'off'),
    { name: 'env', label: 'Values that are no secret', kind: 'pairs', hint: 'NAME=value on each line.' },
    names('Packages in the sandbox', 'sandbox', 'One on each line, or * for all that the rule turns on.'),
    names('Mirrored homes', 'home', 'package@marketplace, or package@marketplace=name,name to link items of ~/.claude.'),
    names('Required hooks', 'required', 'package@marketplace/hook/name on each line. Beech blocks when one cannot run.'),
    names('Programs that required hooks need', 'required_programs', 'hook=program on each line.'),
    names('Required hooks that must answer', 'required_explicit'),
  ], 'Look at the rule', (values) => {
    const { required: hooks, required_programs: programs, required_explicit: explicit, home, ...rest } = values;
    act({
      action: 'rule-set', title: `Save the rule ${values.name}`, button: 'Save rule',
      body: { rule: given({ ...rest, home: homes(home) }), required: hooks, required_programs: programs, required_explicit: explicit },
    });
  }, rule && {
    ...rule, home: mirrored(rule.home), required: required.map((entry) => entry.hook),
    required_programs: required.flatMap((entry) => (entry.programs ?? []).map((program) => `${entry.hook}=${program}`)),
    required_explicit: required.filter((entry) => entry.answer === 'explicit').map((entry) => entry.hook),
  }, 'beech rule set');
}

function ruleRow(rule, context) {
  return h('article', { class: 'entry' },
    h('h3', {}, rule.name),
    facts([['Where', rule.global ? 'everywhere' : rule.directory], ['Packages', rule.packages], ['Items', rule.items],
      ['Turned off', rule.off], ['Values', Object.entries(rule.env ?? {}).map(([name, value]) => `${name}=${value}`)],
      ['Required', (rule.required ?? []).map((entry) => entry.hook)], ['Sandbox', rule.sandbox],
      ['Mirrored home', mirrored(rule.home)]]),
    rule.hook_lines?.length > 0 && fold(`Hooks that it turns on (${rule.hook_lines.length})`,
      () => list(rule.hook_lines.map((text) => h('div', {}, text)), '')),
    fold('Change this rule', () => ruleForm(context, rule)),
    h('button', {
      type: 'button', class: 'danger',
      onclick: () => context.act({
        action: 'rule-remove', body: { name: rule.name }, title: `Remove the rule ${rule.name}`, button: 'Remove rule',
        danger: true, note: 'What only this rule turns on is then off. Its "off", sandbox and required hooks go too, '
          + 'unless another rule has them.',
      }),
    }, 'Remove'));
}

const grantFields = [
  { name: 'git', label: 'Read the Git data of the project', kind: 'check' },
  names('Paths it can read', 'read'),
  names('Paths it can read and change', 'write'),
  names('Programs whose folders it can read', 'programs'),
  {
    name: 'network', label: 'Network', kind: 'select',
    options: [['', 'none'], ['some', 'only the origins below'], ['all', 'all']],
  },
  names('Network origins', 'origins', 'https://host on each line.'),
  { name: 'decide', label: 'Answer "allow" and change input and results of tools', kind: 'check' },
  { name: 'here_documents', label: 'Write here-documents in /tmp on macOS', kind: 'check' },
];

// grantOf takes the grant fields out of the values of a form.
function grantOf({ git, read, write, programs, network, origins, decide, here_documents: documents }) {
  const grant = given({ git, read, write, programs, decide, here_documents: documents });
  if (network === 'all') grant.network = 'all';
  if (network === 'some') grant.network = origins;
  return grant;
}

const grantStart = (grant) => grant && {
  ...grant,
  network: grant.network === 'all' ? 'all' : (grant.network?.length ? 'some' : ''),
  origins: Array.isArray(grant.network) ? grant.network : [],
};

const grantText = (grant) => grant && [
  grant.git && 'Git data', grant.read?.length && `read ${grant.read.join(', ')}`,
  grant.write?.length && `write ${grant.write.join(', ')}`,
  grant.programs?.length && `programs ${grant.programs.join(', ')}`,
  grant.network && `network ${grant.network === 'all' ? 'all' : grant.network.join(', ')}`,
  grant.decide && 'decide', grant.here_documents && 'here-documents',
].filter(Boolean).join('; ');

function projectForm({ act }, project) {
  return form([
    { name: 'directory', label: 'Directory of the project', required: true, fixed: Boolean(project) },
    {
      name: 'hooks', label: 'Which hooks run in other clients', kind: 'select',
      options: [['pinned', 'pinned: only what you approve'], ['on', 'on: each hook of the branch']],
    },
    { name: 'sandbox', label: 'Sandbox these hooks', kind: 'check' },
    { name: 'mirrored', label: 'Mirrored home', kind: 'check' },
    names('Items of ~/.claude to link in the mirrored home', 'link'),
    ...grantFields,
  ], 'Look at the project', (values) => {
    const { directory, hooks, sandbox, mirrored: mirror, link: linked } = values;
    act({
      action: 'project-set', title: `Save the project ${directory}`, button: 'Save project',
      body: { directory, hooks, sandbox, home: mirror ? { link: linked } : null, grant: grantOf(values) },
    });
  }, project && {
    ...grantStart(project.grant), directory: project.directory, hooks: project.hooks, sandbox: project.sandbox,
    mirrored: Boolean(project.home), link: project.home?.link,
  }, 'beech project set');
}

function projectRow(project, context) {
  return h('article', { class: 'entry' },
    h('h3', {}, project.directory, ' ', badge(project.hooks), project.waiting?.length > 0 && badge('hooks wait', 'warn')),
    facts([['Approved hooks', project.hooks === 'pinned' && String(project.pinned?.hooks?.length ?? 0)],
      ['Sandbox', project.sandbox && 'yes'], ['Mirrored home', project.home && (project.home.link?.join(', ') ?? 'yes')],
      ['Grant', grantText(project.grant)], ['Waiting', project.waiting], ['Problems', project.problems]]),
    fold('Change this project', () => projectForm(context, project)),
    h('button', {
      type: 'button', class: 'danger',
      onclick: () => context.act({
        action: 'project-remove', body: { directory: project.directory }, title: `Remove ${project.directory}`,
        button: 'Remove project', danger: true, note: 'Beech then runs no hook of this project.',
      }),
    }, 'Remove'));
}

function grantForm({ act, state }, key, grant) {
  return form([
    // A grant can be for a package that is not installed, so a change does not offer a list.
    key ? { name: 'package', label: 'Package', required: true, fixed: true }
      : { name: 'package', label: 'Package', kind: 'select', options: packageKeys(state).map((name) => [name, name]) },
    ...grantFields,
  ], 'Look at the grant', (values) => act({
    action: 'grant-set', body: { package: values.package, grant: grantOf(values) }, title: `Grant to ${values.package}`,
    button: 'Save grant',
  }), key ? { ...grantStart(grant), package: key } : {}, 'beech grant set');
}

function grantRow([key, grant], context) {
  return h('article', { class: 'entry' },
    h('h3', {}, key, ' ', grant.other_source && badge('for another source, so it does not count', 'warn')),
    facts([['Gets', grantText(grant) || 'nothing']]),
    fold('Change this grant', () => grantForm(context, key, grant)),
    h('button', {
      type: 'button', class: 'danger',
      onclick: () => context.act({
        action: 'grant-remove', body: { package: key }, title: `Remove the grant of ${key}`, button: 'Remove grant',
        danger: true, note: 'The programs of this package then get only what is always open.',
      }),
    }, 'Remove'));
}

export function rules(context) {
  const { state } = context;
  return [
    h('h2', {}, 'Rules'),
    list(state.rules.map((rule) => ruleRow(rule, context)), 'There is no rule, so no agent gets anything.'),
    fold('Add a rule', () => ruleForm(context)),
    h('h2', {}, 'Projects'),
    list(state.projects.map((project) => projectRow(project, context)), 'Beech runs the hooks of no project.'),
    fold('Add a project', () => projectForm(context)),
    h('h2', {}, 'Grants'),
    list(Object.entries(state.grants).map((entry) => grantRow(entry, context)), 'No package has a grant.'),
    fold('Add a grant', () => grantForm(context)),
  ];
}
