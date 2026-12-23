// The desktop-native certificate card and sign-in card: the status's
// `certificate` and `authPrompt` fields drive what the owner sees, and the
// two routes answer them. Both are panel-scoped overlays with role="dialog"
// — never the app-wide Dialog — and nothing is inferred from the URL or a
// 401.
import { calls, mockApi, sleep } from './env.mjs';
import { afterEach, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { doc, installDOM, Ev } from './dom.mjs';

installDOM();

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { BrowserPanel } = await import('../components/browser.js');

const TABS = [{ id: 't1', url: 'https://a.test/', title: 'Alpha', active: true }];
const CERT = { host: 'bad.test', code: 'net::ERR_CERT_AUTHORITY_INVALID' };
const PROMPT = { id: 'p1', origin: 'https://a.test', realm: 'Staff area' };
const STATUS = { open: true, native: true, page: { url: 'https://a.test/' } };

function browser(extra = {}) {
  return {
    id: 'c1', open: true, panel: true, page: { url: 'https://a.test/', width: 1280, height: 800 },
    claimed: { current: false }, liveConnected: { current: false }, reload: () => {}, setPanel: () => {},
    ...extra,
  };
}

async function until(what, ok) {
  for (let i = 0; i < 400; i++) {
    if (ok()) return;
    await sleep(5);
  }
  assert.fail(`timed out waiting for ${what}`);
}

const textOf = (host, text) => host.textContent.includes(text);
const button = (host, text) => [...host.querySelectorAll('button')].find((el) => el.textContent.trim() === text);
const labelled = (host, label) => [...host.querySelectorAll('button')].find((el) => el.getAttribute('aria-label') === label);
// The cards and the chip popovers are role="dialog" panels; they are found
// by their accessible name, never by position.
const dialogs = (host) => [...host.querySelectorAll('[role="dialog"]')];
const dialogLabelled = (host, label) => dialogs(host).find((el) => el.getAttribute('aria-label') === label);
const certCard = (host) => dialogLabelled(host, 'Your connection is not private');
const authCard = (host) => dialogLabelled(host, 'Sign in to a.test');
const setInput = (el, value) => { el.value = value; el.dispatchEvent(new Ev('input', { bubbles: true })); };
const cardInputs = (card) => [...card.querySelectorAll('input')];
// The shim has no form submission: Enter in the card's form is the submit
// event the form's handler answers.
const submitAuth = (card) => card.querySelector('form').dispatchEvent(new Ev('submit', { bubbles: true }));
const esc = () => { const e = new Ev('keydown', { bubbles: true }); e.key = 'Escape'; return e; };

// mount renders the native panel; rerender swaps the status fields the way
// a poll would, keeping the component's state.
async function mount(extra = {}) {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  const show = (b) => render(html`<${BrowserPanel} room=${{ id: 'c1' }} browser=${b} />`, host);
  show(browser({ native: true, tabs: TABS, ...extra }));
  await sleep(30);
  return { host, show, done: () => { render(null, host); host.remove(); } };
}

const posts = (path) => calls.filter((c) => c.method === 'POST' && c.url.includes(path));

// mockApi matches the first prefix, so the specific routes precede the
// '/api/conversations/' catch-all.
const routes = (extra = {}) => ({
  'GET /api/conversations/c1/browser/logins': { data: [] },
  'GET /api/browser/profiles': { data: [] },
  'GET /api/conversations/': { data: [] },
  'POST /api/conversations/c1/browser/certificate': STATUS,
  'POST /api/conversations/c1/browser/reload': STATUS,
  'POST /api/conversations/c1/browser/auth': STATUS,
  ...extra,
});

beforeEach(() => {
  calls.length = 0;
  mockApi(routes());
});

afterEach(() => { doc.body.innerHTML = ''; });

test('the certificate card shows the exact title and body, code without net::', async () => {
  const { host, done } = await mount({ certificate: CERT });
  await until('the card', () => certCard(host));
  const card = certCard(host);
  assert.equal(card.getAttribute('aria-modal'), 'true', 'the card is not modal for the probe');
  assert.equal(host.querySelector('dialog'), null, 'the app Dialog still renders');
  assert.ok(textOf(card, 'Your connection is not private'), 'the title');
  assert.ok(textOf(card, 'bad.test uses a certificate this browser does not trust (ERR_CERT_AUTHORITY_INVALID). Trust it only if you know this server.'), 'the body');
  assert.ok(button(card, 'Trust and reload'), 'the trust button');
  assert.ok(button(card, 'Dismiss'), 'the dismiss button');
  done();
});

test('no certificate field means no card and no banner', async () => {
  const { host, done } = await mount();
  await sleep(30);
  assert.equal(certCard(host), undefined);
  assert.ok(!textOf(host, 'Certificate not trusted'));
  assert.ok(!textOf(host, 'Your connection is not private'));
  done();
});

test('trust and reload posts the certificate then the reload, in order', async () => {
  const { host, done } = await mount({ certificate: CERT });
  await until('the card', () => certCard(host));
  button(certCard(host), 'Trust and reload').click();
  await until('both posts', () => posts('/browser/certificate').length === 1 && posts('/browser/reload').length === 1);
  const [cert, reload] = [posts('/browser/certificate')[0], posts('/browser/reload')[0]];
  assert.deepEqual(cert.body, { host: 'bad.test', trust: true });
  assert.equal(calls.indexOf(cert) < calls.indexOf(reload), true, 'certificate before reload');
  done();
});

test('a failed trust shows the server message and never reloads', async () => {
  mockApi(routes({
    'POST /api/conversations/c1/browser/certificate': [409, { code: 'conflict', detail: 'the desktop browser has no untrusted certificate for that host on this tab' }],
  }));
  const { host, done } = await mount({ certificate: CERT });
  await until('the card', () => certCard(host));
  button(certCard(host), 'Trust and reload').click();
  await until('the error', () => textOf(certCard(host), 'the desktop browser has no untrusted certificate for that host on this tab'));
  assert.ok(textOf(certCard(host), 'The certificate was not trusted'), 'the error block title');
  assert.equal(posts('/browser/reload').length, 0, 'no reload after a refused trust');
  done();
});

test('dismiss hides the card for the same host and code; the chip still offers trust', async () => {
  const { host, done } = await mount({ certificate: CERT });
  await until('the card', () => certCard(host));
  button(certCard(host), 'Dismiss').click();
  await until('the card gone', () => !certCard(host));
  assert.equal(posts('/browser/certificate').length, 0);
  assert.equal(posts('/browser/reload').length, 0);
  // The red site chip stays and its popover still carries Trust and reload.
  const chip = labelled(host, 'Not secure, view site information');
  assert.ok(chip, 'the Not secure chip went away with the card');
  chip.dispatchEvent(new Ev('click'));
  await until('the site popover', () => dialogLabelled(host, 'Site information'));
  const trust = button(dialogLabelled(host, 'Site information'), 'Trust and reload');
  assert.ok(trust, 'the popover lost its trust action');
  trust.click();
  await until('both posts', () => posts('/browser/certificate').length === 1 && posts('/browser/reload').length === 1);
  done();
});

test('the sign-in card shows title, realm body, fields, and the checkbox — not the app Dialog', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  assert.equal(card.getAttribute('aria-modal'), 'true', 'the card is not modal for the probe');
  assert.equal(host.querySelector('dialog'), null, 'the app Dialog still renders');
  assert.ok(textOf(card, 'Sign in to a.test'), 'hostname of the origin, not the port or scheme');
  assert.ok(textOf(card, 'Staff area asks for a username and password.'));
  const inputs = cardInputs(card);
  assert.equal(inputs.length, 2);
  assert.equal(inputs[0].getAttribute('type'), 'text');
  assert.equal(inputs[1].getAttribute('type'), 'password');
  assert.ok(textOf(card, 'Username') && textOf(card, 'Password'));
  assert.ok(textOf(card, 'Save this login'));
  assert.ok(button(card, 'Sign in') && button(card, 'Cancel'));
  done();
});

test('the card falls back to the generic body and warns on an http origin', async () => {
  const { host, done } = await mount({ authPrompt: { ...PROMPT, realm: '', origin: 'http://a.test' } });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  assert.ok(textOf(card, 'This site asks for a username and password.'));
  assert.ok(textOf(card, 'Your connection to this site is not private.'), 'the http warning missing');
  done();
});

test('the eye toggle flips the password input type', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  const pass = cardInputs(card)[1];
  assert.equal(pass.getAttribute('type'), 'password');
  labelled(card, 'Show password').click();
  await until('the revealed password', () => cardInputs(card)[1].getAttribute('type') === 'text');
  labelled(card, 'Hide password').click();
  await until('the hidden password', () => cardInputs(card)[1].getAttribute('type') === 'password');
  done();
});

test('a new prompt focuses the Username input once; polls do not steal focus back', async () => {
  mockApi(routes({
    'GET /api/conversations/c1/browser/logins': { data: [
      { id: 'l1', profile: 'default', origin: 'https://a.test', username: 'jane' },
    ] },
  }));
  const { host, show, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  assert.ok(textOf(card, 'Use saved login · jane'), 'the saved login is not offered');
  const user = cardInputs(card)[0];
  await until('the username focus', () => doc.activeElement === user);
  // Focus moves elsewhere, then a poll carrying the same prompt id
  // re-renders the panel — focus must stay where the owner put it.
  doc.body.focus();
  show(browser({ native: true, tabs: TABS, authPrompt: PROMPT }));
  await sleep(50);
  assert.equal(doc.activeElement, doc.body, 'a same-prompt poll pulled focus back to the card');
  done();
});

test('sign in posts id, username, password, and save; cancel posts id and cancel', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  const [user, pass] = cardInputs(card);
  setInput(user, 'jane');
  setInput(pass, 's3cret');
  await sleep(10);
  button(card, 'Save this login').click();
  await sleep(10);
  submitAuth(card);
  await until('the auth post', () => posts('/browser/auth').length === 1);
  assert.deepEqual(posts('/browser/auth')[0].body, { id: 'p1', username: 'jane', password: 's3cret', save: true });

  // Cancel is a second prompt's answer: reopen by dropping and restoring.
  const m2 = await mount({ authPrompt: { ...PROMPT, id: 'p2' } });
  await until('the second card', () => authCard(m2.host));
  button(authCard(m2.host), 'Cancel').click();
  await until('the cancel post', () => posts('/browser/auth').length === 2);
  assert.deepEqual(posts('/browser/auth')[1].body, { id: 'p2', cancel: true });
  done(); m2.done();
});

test('escape inside the card answers cancel', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  cardInputs(authCard(host))[0].dispatchEvent(esc());
  await until('the auth post', () => posts('/browser/auth').length === 1);
  assert.deepEqual(posts('/browser/auth')[0].body, { id: 'p1', cancel: true });
  done();
});

test('sign in stays disabled while a field is empty', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  const [user, pass] = cardInputs(card);
  assert.notEqual(button(card, 'Sign in').getAttribute('disabled'), null, 'both empty');
  setInput(user, 'jane');
  await sleep(10);
  assert.notEqual(button(card, 'Sign in').getAttribute('disabled'), null, 'password empty');
  setInput(pass, 'x');
  await sleep(10);
  assert.equal(button(card, 'Sign in').getAttribute('disabled'), null);
  done();
});

test('a 500 keeps the card, the username, and shows the message; the password clears', async () => {
  mockApi(routes({
    'POST /api/conversations/c1/browser/auth': [500, { code: 'internal', detail: 'The login could not be saved: disk full' }],
  }));
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const card = authCard(host);
  const [user, pass] = cardInputs(card);
  setInput(user, 'jane');
  setInput(pass, 's3cret');
  await sleep(10);
  submitAuth(card);
  await until('the error', () => textOf(authCard(host), 'The login could not be saved: disk full'));
  assert.ok(authCard(host), 'the card stays open');
  assert.equal(cardInputs(authCard(host))[0].value, 'jane', 'the username is kept');
  assert.equal(cardInputs(authCard(host))[1].value, '', 'the password is cleared');
  done();
});

test('a 409 for a gone prompt closes the card silently', async () => {
  mockApi(routes({
    'POST /api/conversations/c1/browser/auth': [409, { code: 'conflict', detail: 'the sign-in prompt is no longer open' }],
  }));
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  const [user, pass] = cardInputs(authCard(host));
  setInput(user, 'jane');
  setInput(pass, 'x');
  await sleep(10);
  submitAuth(authCard(host));
  await until('the card gone', () => !authCard(host));
  assert.ok(!textOf(host, 'the sign-in prompt is no longer open'), 'no error surfaces');
  done();
});

test('use saved login shows only for the prompt origin and posts the login id', async () => {
  mockApi(routes({
    'GET /api/conversations/c1/browser/logins': { data: [
      { id: 'l1', profile: 'default', origin: 'https://a.test', username: 'jane' },
      { id: 'l2', profile: 'default', origin: 'https://other.test', username: 'bob' },
    ] },
  }));
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the saved-login button', () => authCard(host) && textOf(authCard(host), 'Use saved login · jane'));
  const card = authCard(host);
  assert.ok(!textOf(card, 'bob'), 'the other origin’s login is not offered');
  const saveBtn = [...card.querySelectorAll('button')].find((el) => el.textContent.includes('Use saved login'));
  saveBtn.click();
  await until('the auth post', () => posts('/browser/auth').length === 1);
  assert.deepEqual(posts('/browser/auth')[0].body, { id: 'p1', loginId: 'l1' });
  done();
});

test('no saved login for the origin means no use-saved-login button', async () => {
  const { host, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  await sleep(30);
  assert.ok(!textOf(authCard(host), 'Use saved login'));
  done();
});

test('a prompt that closes takes its card and leaves no notice', async () => {
  // The status drops the prompt without an answer from this panel — an
  // agent, another window, or the timer: the card is gone, no notice.
  const { host, show, done } = await mount({ authPrompt: PROMPT });
  await until('the card', () => authCard(host));
  show(browser({ native: true, tabs: TABS }));
  await until('the card gone', () => !authCard(host));
  assert.ok(!/timed out/i.test(host.textContent), 'a dropped prompt is not a timeout');
  done();

  // The panel's own Cancel, then the prompt drops: the same.
  const m2 = await mount({ authPrompt: { ...PROMPT, id: 'p9' } });
  await until('the second card', () => authCard(m2.host));
  button(authCard(m2.host), 'Cancel').click();
  await until('the auth post', () => posts('/browser/auth').length >= 1);
  m2.show(browser({ native: true, tabs: TABS }));
  await sleep(50);
  assert.ok(!authCard(m2.host), 'the answered prompt’s card closed');
  assert.ok(!/timed out/i.test(m2.host.textContent), 'an answered prompt is not a timeout');
  m2.done();

  // A new prompt id keeps the card with fresh, empty fields.
  const m3 = await mount({ authPrompt: PROMPT });
  await until('the third card', () => authCard(m3.host));
  const [user, pass] = cardInputs(authCard(m3.host));
  setInput(user, 'jane');
  setInput(pass, 's3cret');
  await sleep(10);
  m3.show(browser({ native: true, tabs: TABS, authPrompt: { ...PROMPT, id: 'p2' } }));
  await until('the replaced card', () => authCard(m3.host) && cardInputs(authCard(m3.host))[0].value === '');
  assert.equal(cardInputs(authCard(m3.host))[1].value, '', 'the password field is empty too');
  m3.done();
});
