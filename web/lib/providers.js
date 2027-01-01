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
  // A cloud identity's label names its source — the contract's exact
  // copy, never a generic "signed in".
  if (cred.kind === 'cloud_identity') {
    return cred.source === 'service_account'
      ? { text: 'Cloud identity: service account from vault', cls: 'text-ok' }
      : { text: 'Cloud identity: Google Application Default Credentials', cls: 'text-ok' };
  }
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

// providersForTab is the Providers page's one filter: the server's
// `connection` field decides the tab — api_key on the API providers tab,
// oauth on the OAuth tab. Nothing else is consulted: no endpoint, no
// hostname, no credential guess.
export function providersForTab(providers, connection) {
  return (providers || []).filter((p) => p?.connection === connection);
}

// presetsForTab is the same rule for the preset list: a preset's
// connection decides which tab offers it as a New choice.
export function presetsForTab(presets, connection) {
  return (presets || []).filter((p) => p?.connection === connection);
}

// connectLabel is the OAuth tab's row/preset action text, from the server's
// fields alone: the connection says the provider signs in with an account,
// the credential state says whether that sign-in is done, due again, or
// still to do. null renders no action — an api_key row or a signed-in
// account needs none here (the editor keeps Sign out).
export function connectLabel(provider) {
  if (provider?.connection !== 'oauth') return null;
  const state = provider?.credential?.state;
  if (state === 'needs_sign_in') return 'Sign in again';
  if (state !== 'signed_in') return 'Connect';
  return null;
}

// providerDisplay is the picker's name for a provider: its own name plus
// the service label the server classified the endpoint as, when that adds
// anything — two providers can share a name ("OpenAI" the API and the
// ChatGPT plan) and only the label tells them apart. A provider already
// named by its label, or carrying none, shows its name once.
export function providerDisplay(provider) {
  const name = (provider && (provider.name || provider.id)) || '';
  const label = (provider && provider.serviceLabel) || '';
  if (!label || label === name) return name;
  return name ? `${name} · ${label}` : label;
}

// presetProviderDocument is the PUT document a preset's Connect writes
// before the sign-in starts: the preset's own endpoint and style, no models
// yet (the catalog merge fills them), and no apiKey — there is no key to
// keep. `id` names the provider for the path and the follow-up sign-in;
// the wire body drops it because the path is authoritative.
export function presetProviderDocument(preset) {
  return {
    id: preset.id,
    name: preset.title,
    style: preset.style,
    endpoint: preset.endpoint,
    aggregator: '',
    models: [],
  };
}

// presetsWithoutProviders drops a preset whose id is already a provider:
// the provider row is the one Connect for it, so listing the preset too
// would offer the same connect twice.
export function presetsWithoutProviders(presets, providers) {
  const ids = new Set((providers || []).map((p) => p?.id));
  return (presets || []).filter((p) => !ids.has(p?.id));
}

// The Providers page's owner-visible copy, kept here so tests assert the
// constants rather than re-typing the strings.
export const PROVIDERS_PAGE_INTRO = 'Where threads get their models: a model API you set by hand, an account you sign in to, or an agent CLI on this machine.';
export const OAUTH_PROVIDERS_INTRO = 'Providers you sign in to with an account. NusaShell registers each sign-in, so there is no key to copy.';
export const OAUTH_PROVIDERS_EMPTY = 'Add ChatGPT plan to use your ChatGPT subscription.';

// STYLE_SHORT names a style where the long label does not fit (a badge).
export const STYLE_SHORT = Object.fromEntries(API_STYLES.map((s) => [s.value, s.text.replace(/ \(.*\)$/, '')]));

// UNUSED_MODEL_TYPES are the catalog types no role consumes yet — a model
// tagged with one is saved but stays out of every picker. The value itself
// remains valid; the note on the option says why it will not appear.
export const UNUSED_MODEL_TYPES = new Set(['audio', 'realtime']);

// PROMPT_CACHE_TTLS is the manual declaration on a provider model.
// Empty is not declared — automatic follows what the provider publishes,
// or 5 minutes. Anything outside the vocabulary is shown as automatic.
export const PROMPT_CACHE_TTLS = [
  { value: '', text: 'Automatic' },
  { value: '5m', text: '5 minutes' },
  { value: '30m', text: '30 minutes' },
  { value: '1h', text: '1 hour' },
  { value: '12h', text: '12 hours' },
  { value: '24h', text: '24 hours' },
];

// Reply settings OpenAI models take per model. Empty sends the default.
export const REASONING_SUMMARIES = [
  { value: '', text: 'Default' },
  { value: 'auto', text: 'Auto' },
  { value: 'concise', text: 'Concise' },
  { value: 'detailed', text: 'Detailed' },
];
export const VERBOSITIES = [
  { value: '', text: 'Default' },
  { value: 'low', text: 'Low' },
  { value: 'medium', text: 'Medium' },
  { value: 'high', text: 'High' },
];

export function promptCacheTtlValue(raw) {
  return PROMPT_CACHE_TTLS.some((o) => o.value === raw) ? raw : '';
}

// MODEL_TYPES is the type select's full offer: the domain's types, with the
// role-less ones marked so tagging a model is not a silent dead end.
export const MODEL_TYPES = [
  { value: '', text: 'Not declared (shown in picker)' },
  { value: 'text', text: 'Text / chat' },
  { value: 'text-speech', text: 'Text + Speech (TTS)' },
  { value: 'image', text: 'Image' },
  { value: 'audio', text: 'Audio · not used by a role yet' },
  { value: 'decision', text: 'Decision (fixed choices)' },
  { value: 'realtime', text: 'Realtime (live session) · not used by a role yet' },
  { value: 'embedding', text: 'Embedding' },
  { value: 'rerank', text: 'Rerank' },
  { value: 'speech', text: 'Speech (TTS)' },
  { value: 'transcription', text: 'Transcription (STT)' },
  { value: 'video', text: 'Video' },
  { value: 'music', text: 'Music' },
];
