// One change: what it does, then one button with its name.
import { call, pageText } from './api.js';
import { asIs, block, h, link } from './dom.js';

const diffKind = (text) => {
  if (/^(diff |index |--- |\+\+\+ |@@)/.test(text)) return 'meta';
  if (text.startsWith('+')) return 'add';
  return text.startsWith('-') ? 'del' : undefined;
};

const lines = (all) => h('pre', { class: 'lines', tabindex: '0' }, block(all.slice(all.findIndex(Boolean)).map(pageText)));

function preview(found) {
  const { access = [], diff = [], lines: summary = [] } = found.preview;
  return [
    access.length > 0 && h('section', { class: 'access', 'aria-labelledby': 'access-title' },
      h('h3', { id: 'access-title' }, 'What this newly lets run or reach'),
      h('ul', {}, access.map((text) => h('li', {}, block([text]))))),
    summary.length > 0 && h('section', {}, h('h3', {}, 'What changes'), lines(summary)),
    diff.length > 0 && h('details', { open: true }, h('summary', {}, `Full difference, ${diff.length} lines`),
      h('pre', { class: 'diff', tabindex: '0' }, diff.map((text) => h('span', { class: diffKind(text) }, asIs(text))))),
  ];
}

function report(done) {
  return h('section', { role: 'status' },
    h('h3', {}, 'Done'),
    done.lines?.length > 0 && lines(done.lines),
    done.warnings?.map((text) => h('p', { class: 'warning' }, block([pageText(text)]))),
    done.after?.length > 0 && lines(done.after),
    done.address && h('p', {}, 'Log in with your browser. If it did not open, use this address: ', link(done.address)));
}

// review shows the preview of an action in place of the view, and applies it on the button.
// change has the action, the body, the title, the button and, for some, one sentence about what it means.
export async function review(main, change, finished) {
  const title = h('h2', { tabindex: '-1' }, change.title);
  const back = (label, changed = false) => h('button', { type: 'button', class: 'quiet', onclick: () => finished(changed) }, label);
  const problem = (error) => {
    main.replaceChildren(title, h('p', { class: 'error', role: 'alert' }, block(error.message.split('\n'))), back('Back'));
    title.focus();
  };

  main.replaceChildren(title, h('p', { role: 'status' }, 'Beech looks at what would change.'), back('Cancel'));
  title.focus();
  let found;
  try {
    found = await call(`/api/preview/${change.action}`, change.body);
  } catch (error) {
    if (title.isConnected) problem(error);
    return;
  }
  // The person left this change.
  if (!title.isConnected) return;

  if (found.preview.nothing) {
    main.replaceChildren(title, ...preview(found).filter(Boolean), back('Back'));
    title.focus();
    return;
  }
  const { input, offer, question } = found.preview;
  const value = input && h('input', {
    id: 'review-value', type: input === 'secret' ? 'password' : 'text', autocomplete: 'off', spellcheck: 'false',
  });
  const yes = offer && h('input', { id: 'review-offer', type: 'checkbox' });
  const apply = h('button', { type: 'submit', class: change.danger ? 'danger' : 'primary' }, change.button);
  const send = async (event) => {
    event.preventDefault();
    apply.disabled = true;
    apply.textContent = 'Working…';
    try {
      const answer = await call('/api/apply', { id: found.id, value: value?.value ?? '', yes: yes?.checked ?? false });
      main.replaceChildren(title, report(answer.report), back('Back to the view', true));
      title.focus();
    } catch (error) {
      problem(error);
    }
  };
  main.replaceChildren(...[
    title,
    change.note && h('p', { class: 'note' }, change.note),
    preview(found),
    h('form', { class: 'decide', onsubmit: send },
      input && h('div', { class: 'field' }, h('label', { for: 'review-value' },
        input === 'secret' ? 'Secret value (hidden)' : 'Value'), value),
      offer && h('div', { class: 'field check' }, yes, h('label', { for: 'review-offer' }, block(pageText(offer).split('\n')))),
      question && h('p', { class: 'hint' }, `Press "${change.button}" to say yes.`),
      h('div', { class: 'actions' }, apply, back('Cancel'))),
  ].flat().filter(Boolean));
  // The new content took the focus away, and the keyboard goes on from the start of the change.
  (value ?? title).focus();
}
