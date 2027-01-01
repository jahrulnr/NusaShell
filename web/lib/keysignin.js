// Browser key sign-in (PKCE): the owner clicks "Sign in with OpenRouter",
// the vendor consent page returns the browser to
// /key-sign-in/<providerId>/<signInId>?code=…, and the SPA boot exchanges
// the code for the stored API key. Every outcome word — signed_in,
// cancelled, expired, failed — is the server's; the client only carries
// the path, the code, and the notice.
import { ApiError } from './api.js';

// keySignInLabel is the consent button's label, or null when the server
// says the provider has no key authorizer — keySignInSupported alone
// decides, never the endpoint or the credential kind.
export function keySignInLabel(provider) {
  return provider?.keySignInSupported === true ? 'Sign in with OpenRouter' : null;
}

export const KEY_SIGN_IN_HINT = 'Opens openrouter.ai. OpenRouter returns you here and the key is saved for this provider. If OpenRouter does not accept this address, paste a key below.';

// KEY_SIGN_IN_NOTICE is the exact owner-facing line per result word.
export const KEY_SIGN_IN_NOTICE = {
  signed_in: 'Signed in with OpenRouter. The key is saved.',
  cancelled: 'Sign-in with OpenRouter was cancelled. Paste a key to connect instead.',
  expired: 'This sign-in expired or was already used. Start it again.',
  failed: 'OpenRouter did not return a key. Start it again or paste a key.',
};

// keySignInNoticeFor maps a result word to its notice; an unknown or
// missing word reads as the vendor's failure.
export function keySignInNoticeFor(result) {
  return KEY_SIGN_IN_NOTICE[result] || KEY_SIGN_IN_NOTICE.failed;
}

// A sign-in the provider wizard started marks sessionStorage so the
// callback can route its result back to the wizard instead of the
// provider's settings page. The marker is single-use: finishKeySignIn
// clears it and parks the outcome under SETUP_RESULT_KEY for the wizard
// to take on the way back.
export const SETUP_SIGN_IN_KEY = 'nusashell.setupSignIn';
export const SETUP_RESULT_KEY = 'nusashell.setupSignInResult';

export function markSetupSignIn(storage, providerId) {
  storage.setItem(SETUP_SIGN_IN_KEY, String(providerId));
}

export function setupSignInPending(storage) {
  return storage.getItem(SETUP_SIGN_IN_KEY) || '';
}

export function takeSetupSignInResult(storage) {
  const raw = storage.getItem(SETUP_RESULT_KEY);
  if (raw === null || raw === undefined) return null;
  storage.removeItem(SETUP_RESULT_KEY);
  try {
    const v = JSON.parse(raw);
    return v && typeof v === 'object' ? v : null;
  } catch {
    return null;
  }
}

export function storeSetupSignInResult(storage, providerId, result) {
  storage.setItem(SETUP_RESULT_KEY, JSON.stringify({ providerId, result }));
}

// keySignInCallbackPath reads /key-sign-in/<providerId>/<signInId> —
// exactly two non-empty segments, each URI-decoded. Anything else is not
// a callback and returns null.
export function keySignInCallbackPath(pathname) {
  const seg = String(pathname || '').split('/');
  if (seg.length !== 4 || seg[0] !== '' || seg[1] !== 'key-sign-in' || !seg[2] || !seg[3]) return null;
  try {
    return { providerId: decodeURIComponent(seg[2]), signInId: decodeURIComponent(seg[3]) };
  } catch {
    return null;
  }
}

// finishKeySignIn runs once per callback page load: it trades the query's
// code for the session's result, always rewrites the address to the
// provider's settings — a 401 included, so the code never stays in the
// address bar — and toasts the outcome. Returns false on a path that is
// not a callback.
export async function finishKeySignIn({ pathname, search, api, replaceState, toast, storage = globalThis.sessionStorage }) {
  const cb = keySignInCallbackPath(pathname);
  if (!cb) return false;
  const code = new URLSearchParams(search || '').get('code') ?? '';
  let result;
  try {
    result = (await api.completeKeySignIn(cb.providerId, cb.signInId, code))?.result;
  } catch (err) {
    // A 401 means the session is gone — the login gate is up and the owner
    // starts again; it reads as an expired consent, not a failure.
    result = err instanceof ApiError && err.status === 401 ? 'expired' : 'failed';
  }
  // A wizard-started sign-in returns to the wizard: park the result where
  // the setup flow takes it and rewrite to the app root. Anything else
  // keeps landing on the provider's settings page.
  if (storage && setupSignInPending(storage) === cb.providerId) {
    storage.removeItem(SETUP_SIGN_IN_KEY);
    storeSetupSignInResult(storage, cb.providerId, result);
    replaceState('/#/');
    toast(keySignInNoticeFor(result));
    return true;
  }
  replaceState('/#/settings/providers/' + cb.providerId);
  toast(keySignInNoticeFor(result));
  return true;
}
