'use strict';

const meta = (name) => document.querySelector(`meta[name="beech-${name}"]`).content;
if (meta('token')) sessionStorage.setItem('beech-token', meta('token'));
// The link works once, so a reload must not ask for it again.
history.replaceState(null, '', '/');

const out = document.getElementById('state');

async function call(path, body) {
  const options = { headers: { 'Beech-Token': sessionStorage.getItem('beech-token') ?? '' } };
  if (body !== undefined) {
    options.method = 'POST';
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(body);
  }
  const response = await fetch(path, options);
  const answer = await response.json();
  if (!response.ok) throw new Error(answer.error);
  return answer;
}

const failed = (error) => { out.textContent = `Beech did not answer: ${error.message}`; };

document.getElementById('close').addEventListener('click', () => {
  call('/api/close', {}).then(() => { out.textContent = 'Beech closed this page.'; }, failed);
});

call('/api/state').then((state) => { out.textContent = JSON.stringify(state, null, 2); }, failed);
