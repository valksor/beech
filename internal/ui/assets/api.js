const meta = (name) => document.querySelector(`meta[name="beech-${name}"]`).content;
if (meta('token')) sessionStorage.setItem('beech-token', meta('token'));

export const openPage = meta('page');
export const openTarget = meta('target');
// The link works once, so a reload must not ask for it again.
history.replaceState(null, '', `/${location.hash}`);

// Messages of the commands name their flags. The page says what a person does here.
const pageWords = [
  ['give --sandbox too', 'turn on "Sandbox" too'],
  ['--required-program takes <hook>=<program>', 'a required program is written as <hook>=<program>'],
  ['run "beech project set" with --hooks pinned', 'save the project with the hooks "pinned"'],
  ['--required-program:', 'Required programs:'],
  ['--required-explicit:', 'Explicit answers:'],
  ['is not given with --required', 'is not among the required hooks'],
  ['--required:', 'Required hooks:'],
  ['"beech source show" lists them', 'the Packages view lists them'],
  ['--name is only for', 'a name is only for'],
  ['Run: beech source update', 'Review the update of'],
  ['run "beech source update"', 'press "Update" on the source'],
  ['To see its standard error, run in a terminal: beech server check', 'Its standard error shows above, for'],
  ['To resume, run: beech source follow', 'To resume, press "Resume following" on'],
  ['run: beech option set', 'set it in the Packages view:'],
  ['see "beech project approve ', 'approve the changed hooks of "'],
  ['off: "beech project set ', 'off: the project "'],
  [' --hooks on" runs it in other clients', '" runs it only with the hooks "on"'],
];

export const pageText = (message) => pageWords.reduce((text, [from, to]) => text.replaceAll(from, to), String(message));

let ended = () => {};
export const whenEnded = (show) => { ended = show; };

export async function call(path, body) {
  const options = { headers: { 'Beech-Token': sessionStorage.getItem('beech-token') ?? '' } };
  if (body !== undefined) {
    options.method = 'POST';
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(body);
  }
  let response;
  let answer;
  try {
    response = await fetch(path, options);
    answer = await response.json();
  } catch {
    ended('The page of Beech does not answer.');
    throw new Error('The page of Beech does not answer.');
  }
  // Without the token and the cookie of this run, no request works again.
  if (response.status === 403 || response.status === 503) ended(pageText(answer.error));
  if (!response.ok) throw new Error(pageText(answer.error));
  return answer;
}
