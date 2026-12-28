import { pageText } from './api.js';
import { badge, day, facts, h, link, list } from './dom.js';
import { form } from './forms.js';

const meaning = {
  follow: 'Beech then applies new commits in the background, so each person who can push to the source can change code that runs as you.',
  unfollow: 'Beech then changes this marketplace only when you approve an update.',
  remove: 'Beech then offers nothing of this marketplace any more.',
  rollback: 'Beech goes back to the snapshot that was active before.',
};

function row(source, { act, target }) {
  const name = source.marketplace.name;
  const following = source.follow && !source.paused;
  const change = (action, title, button, rest) => h('button', {
    type: 'button', class: rest?.danger ? 'danger' : undefined,
    onclick: () => act({ action, body: rest?.body ?? { source: name }, title, button, ...rest }),
  }, button);
  return h('article', { class: name === target ? 'entry target' : 'entry' },
    h('h3', {}, name, ' ', following && badge('followed'), source.paused && badge('paused', 'warn'),
      (source.waiting || source.unapproved) && badge('update waits', 'warn')),
    facts([['Source', link(source.source)], ['Ref', source.ref],
      ['Commits', source.commits.map((commit) => commit.commit.slice(0, 12)).join(', ')],
      ['Packages', String(source.marketplace.packages.length)], ['Chosen', source.chosen],
      ['Scan warnings', source.scan_warnings?.map(pageText)],
      ['Last check', day(source.last_check)], ['Last error', source.last_error && pageText(source.last_error)]]),
    h('div', { class: 'actions' },
      change('source-update', `Update ${name}`, 'Update'),
      source.previous && change('source-rollback', `Roll back ${name}`, 'Roll back', { note: meaning.rollback }),
      source.follow && source.paused && change('source-follow', `Follow ${name}`, 'Resume following',
        { note: meaning.follow, body: { source: name, follow: true } }),
      source.follow
        ? change('source-follow', `Stop following ${name}`, 'Stop following',
          { note: meaning.unfollow, body: { source: name, follow: false } })
        : change('source-follow', `Follow ${name}`, 'Follow', { note: meaning.follow, body: { source: name, follow: true } }),
      change('source-remove', `Remove ${name}`, 'Remove', { note: meaning.remove, danger: true })));
}

export function sources(context) {
  const { state, act } = context;
  return [
    h('h2', {}, 'Sources'),
    list(state.sources.map((source) => row(source, context)), 'There is no source yet. Add one below.'),
    h('h3', {}, 'Add a source'),
    form([
      { name: 'address', label: 'Address of the Git repository or folder', required: true },
      { name: 'ref', label: 'Branch or tag (optional)' },
      { name: 'name', label: 'Name (only for a source without a marketplace file)' },
      {
        name: 'packages', label: 'Packages of other repositories to read (optional)', kind: 'list',
        hint: 'One name on each line.',
      },
    ], 'Look at the source', (values) => act({
      action: 'source-add', body: values, title: 'Add a source', button: 'Add source',
    })),
  ];
}
