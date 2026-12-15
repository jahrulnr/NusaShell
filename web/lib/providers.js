// What a provider speaks, named once for every form that offers it: the
// first-run wizard, the provider dialog, and a model pinned to another
// protocol. The server's own style ids are the values.
export const API_STYLES = [
  { value: 'completion', text: 'Chat Completions (OpenAI-compatible)' },
  { value: 'responses', text: 'Responses (OpenAI)' },
  { value: 'messages', text: 'Messages (Anthropic)' },
  { value: 'generatecontent', text: 'generateContent (Gemini)' },
];

// AGGREGATORS are the self-hosted aggregator programs a provider may run.
// Their host is the owner's, so the provider says which one it is; each has
// its own image, video, and web search behavior.
export const AGGREGATORS = [
  { value: '', text: 'None' },
  { value: 'omniroute', text: 'OmniRoute' },
  { value: '9router', text: '9router' },
];

// credentialBadge is the provider credential's one-line state, rendered
// from the server's credential object — kind, state, source, and the
// oauth account — never derived from the key field, a reason, or timing.
// Returns { text, cls }: the copy is the contract's, the class reuses the
// state label's existing tones.
export function credentialBadge(c) {
  const cred = c || {};
  switch (cred.state) {
    case 'api_key_set':
      return { text: cred.source === 'env' ? 'API key from environment' : 'API key saved', cls: 'text-ok' };
    case 'broken':
      return { text: "The stored key can't be read", cls: 'text-bad' };
    case 'signed_in': {
      const who = cred.account?.email || cred.account?.name;
      return { text: who ? `Signed in as ${who}` : 'Signed in', cls: 'text-ok' };
    }
    case 'needs_sign_in':
      return { text: 'Sign in again to use this provider', cls: 'text-bad' };
    default:
      // unset — and any state this build does not know yet.
      return { text: 'No credential', cls: 'text-faint' };
  }
}

// signInLabel is the sign-in button's label, or null when the server says
// the provider has no sign-in authorizer — support comes from
// signInSupported alone, never guessed from the kind or endpoint.
// "Sign in again" is for an oauth credential that needs renewing; every
// other supported provider offers a plain "Sign in".
export function signInLabel(provider) {
  if (provider?.signInSupported !== true) return null;
  return provider.credential?.state === 'needs_sign_in' ? 'Sign in again' : 'Sign in';
}

// STYLE_SHORT names a style where the long label does not fit (a badge).
export const STYLE_SHORT = Object.fromEntries(API_STYLES.map((s) => [s.value, s.text.replace(/ \(.*\)$/, '')]));

// UNUSED_MODEL_TYPES are the catalog types no role consumes yet — a model
// tagged with one is saved but stays out of every picker. The value itself
// remains valid; the note on the option says why it will not appear.
export const UNUSED_MODEL_TYPES = new Set(['audio', 'realtime']);

// PROMPT_CACHE_TTLS is the manual declaration on a provider model.
// Empty is not declared. Anything outside 5m and 1h is shown as not declared.
export const PROMPT_CACHE_TTLS = [
  { value: '', text: 'Not declared' },
  { value: '5m', text: '5m' },
  { value: '1h', text: '1h' },
];

export function promptCacheTtlValue(raw) {
  return raw === '5m' || raw === '1h' ? raw : '';
}

// MODEL_TYPES is the type select's full offer: the domain's types, with the
// role-less ones marked so tagging a model is not a silent dead end.
export const MODEL_TYPES = [
  { value: '', text: 'Not declared (shown in picker)' },
  { value: 'text', text: 'Text / chat' },
  { value: 'image', text: 'Image' },
  { value: 'audio', text: 'Audio · not used by a role yet' },
  { value: 'decision', text: 'Decision (fixed choices)' },
  { value: 'realtime', text: 'Realtime (live session) · not used by a role yet' },
  { value: 'embedding', text: 'Embedding' },
  { value: 'rerank', text: 'Rerank' },
  { value: 'speech', text: 'Speech (TTS)' },
  { value: 'transcription', text: 'Transcription (STT)' },
  { value: 'video', text: 'Video' },
];
