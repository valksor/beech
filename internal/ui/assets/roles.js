import { badge, facts, fold, h, list } from './dom.js';
import { form, given } from './forms.js';

function roleForm({ act }, name, role) {
  return form([
    { name: 'name', label: 'Name', required: true, fixed: Boolean(role) },
    { name: 'all', label: 'All that the rules turn on', kind: 'check' },
    { name: 'packages', label: 'Packages', kind: 'list', hint: 'One on each line, as package@marketplace.' },
    { name: 'items', label: 'Items', kind: 'list', hint: 'One on each line.' },
    { name: 'write', label: 'It can use tools that change things', kind: 'check' },
  ], 'Look at the role', ({ name: chosen, ...values }) => act({
    action: 'role-set', body: { name: chosen, role: given(values) }, title: `Save the role ${chosen}`, button: 'Save role',
  }), role ? { name, ...role } : {}, 'beech role set');
}

function row([name, role], context) {
  return h('article', { class: 'entry' },
    h('h3', {}, name, ' ', role.write && badge('write')),
    facts([['Gets', role.all ? 'all that the rules turn on' : (!role.packages && !role.items && 'nothing')],
      ['Packages', role.packages], ['Items', role.items]]),
    fold('Change this role', () => roleForm(context, name, role)),
    h('button', {
      type: 'button', class: 'danger',
      onclick: () => context.act({
        action: 'role-remove', body: { name }, title: `Remove the role ${name}`, button: 'Remove role', danger: true,
        note: 'A caller with this role then gets nothing until you make it again.',
      }),
    }, 'Remove'));
}

export function roles(context) {
  const all = Object.entries(context.state.roles).sort(([a], [b]) => a.localeCompare(b));
  return [
    h('h2', {}, 'Roles'),
    !context.state.roles.default && h('p', { class: 'note' },
      'There is no role "default", so a caller with no role gets all that the directory rules allow.'),
    list(all.map((entry) => row(entry, context)), 'There is no role.'),
    fold('Add a role', () => roleForm(context)),
  ];
}
