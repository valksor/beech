import { agentPanel } from './agent.js';
import { call, openPage, openTarget, whenEnded } from './api.js';
import { h } from './dom.js';
import { packages } from './packages.js';
import { review } from './review.js';
import { roles } from './roles.js';
import { rules } from './rules.js';
import { sources } from './sources.js';
import { waiting } from './waiting.js';

const views = { sources, packages, rules, roles };
const main = document.getElementById('main');
// A review hides the view and does not replace it, so that Cancel gives back each filled field.
const view = h('div', {});
const sheet = h('div', {});
const picked = { directory: '', role: '', seen: null, error: '', loading: false };
let data = null;
let over = false;
let reviewing = false;
let poll;

const current = () => {
  const named = location.hash.slice(1);
  return views[named] ? named : 'sources';
};

function context() {
  return { state: data.state, logins: data.logins ?? {}, picked, target: openTarget, act, show };
}

function draw() {
  for (const tab of document.querySelectorAll('nav a')) {
    if (tab.getAttribute('href') === `#${current()}`) tab.setAttribute('aria-current', 'page');
    else tab.removeAttribute('aria-current');
  }
  if (over || reviewing || !data) return;
  const all = context();
  if (!view.isConnected) main.replaceChildren(view, sheet);
  view.replaceChildren(waiting(all), agentPanel(all),
    h('section', { class: 'view' }, views[current()](all).flat(Infinity).filter(Boolean)));
}

async function directory() {
  if (!picked.directory) return;
  const query = new URLSearchParams({ dir: picked.directory });
  if (picked.role) query.set('role', picked.role);
  try {
    picked.seen = await call(`/api/directory?${query}`);
    picked.error = '';
  } catch (error) {
    picked.seen = null;
    picked.error = error.message;
  }
  picked.loading = false;
}

async function show(path, role) {
  Object.assign(picked, { directory: path, role, seen: null, error: '', loading: true });
  draw();
  await directory();
  draw();
  document.getElementById('agent-title')?.parentElement.querySelector('button[type="submit"]')?.focus();
}

// A login ends while the person is at the login service, so the page asks until it did.
function follow() {
  clearTimeout(poll);
  if (over || !Object.values(data.logins ?? {}).some((login) => login.state === 'waiting')) return;
  poll = setTimeout(async () => {
    try {
      data = await call('/api/state');
    } catch {
      return;
    }
    if (Object.values(data.logins ?? {}).some((login) => login.state === 'waiting')) follow();
    else draw();
  }, 2000);
}

async function load() {
  reviewing = false;
  view.hidden = false;
  sheet.replaceChildren();
  try {
    data = await call('/api/state');
    await directory();
  } catch (error) {
    if (!over) {
      main.replaceChildren(h('p', { class: 'error', role: 'alert' }, error.message),
        h('button', { type: 'button', onclick: load }, 'Try again'));
    }
    return;
  }
  draw();
  follow();
}

async function act(change) {
  const opener = document.activeElement;
  const scrolled = scrollY;
  reviewing = true;
  clearTimeout(poll);
  view.hidden = true;
  scrollTo(0, 0);
  await review(sheet, change, async (changed) => {
    if (changed) {
      await load();
      main.focus();
      return;
    }
    reviewing = false;
    sheet.replaceChildren();
    view.hidden = false;
    scrollTo(0, scrolled);
    opener?.focus();
    follow();
  });
}

function end(message) {
  over = true;
  clearTimeout(poll);
  document.querySelector('nav').hidden = true;
  document.getElementById('close').hidden = true;
  main.replaceChildren(h('h2', { tabindex: '-1' }, message),
    h('p', {}, 'Run "beech ui" to open the page again. Then you can close this tab.'));
  main.querySelector('h2').focus();
}

whenEnded(end);
// The skip link must not change the view, which the address names.
document.querySelector('.skip').addEventListener('click', (event) => {
  event.preventDefault();
  main.focus();
});
for (const tab of document.querySelectorAll('nav a')) {
  // The tab of the view that is open leaves a change too.
  tab.addEventListener('click', () => {
    if (tab.getAttribute('href') === location.hash) load();
  });
}
document.getElementById('close').addEventListener('click', async () => {
  try {
    await call('/api/close', {});
    end('Beech closed this page.');
  } catch {
    // The call has shown that the page ended.
  }
});
addEventListener('hashchange', load);
if (views[openPage] && !location.hash) history.replaceState(null, '', `/#${openPage}`);
load();
