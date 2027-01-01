// Copy and pure rules for the first-run wizard (components/setup.js): the
// words of each step, which provider a pasted key belongs to, and how a
// price reads. Strings live here so the component stays markup.

// Step headings. The hello step has none once the model answered: its reply
// is the heading.
export const CONNECT_TITLE = 'Who do you want to work with?';
export const CONNECT_SUB = 'Connect one model or agent to begin. You can add more later.';
export const PICK_TITLE = 'Pick a model';
export const pickSub = (name, count, priced) => `${name} has ${count} ${count === 1 ? 'model' : 'models'}.${priced ? ' Prices are per million tokens.' : ''}`;
export const helloTitle = (name) => `Saying hello to ${name}`;
export const HELLO_SUB = 'Waiting for its first words…';
export const HELLO_SLOW = 'Still waiting. A cold start can take a minute.';
export const HELLO_SLOW_MS = 12_000;
export const failTitle = (name) => `${name} did not answer`;
export const FAIL_SUB = 'Nothing is lost. Fix it here and try again.';
export const FAIL_DETAIL = 'What went wrong';
export const answeredIn = (name, ms) => `${name} · answered in ${(ms / 1000).toFixed(1)} s`;

// Connect: the three ways in.
export const FOUND_LABEL = 'Found on this computer';
export const FOUND_NOTE = 'Uses the login it already has';
export const FOUND_NONE = 'No agent found here.';
export const INSTALL_FIRST = 'Install a free agent';
export const INSTALL_MORE = 'Install another agent';
export const ACCOUNT_LABEL = 'Sign in with an account';
export const ACCOUNT_NOTE = {
  chatgpt: 'Use the subscription you already pay for',
  openrouter: 'Hundreds of models, some of them free',
};
export const KEY_LABEL = 'Paste an API key';
export const KEY_PLACEHOLDER = 'Key, or env:VAR_NAME';
export const KEY_HINT = 'NusaShell recognizes most keys. They are stored encrypted by the server.';
export const KEY_UNKNOWN = 'NusaShell does not recognize this key. Choose its provider.';
export const keyLooksLike = (name) => `This looks like ${/^[AEIOU]/.test(name) ? 'an' : 'a'} ${name} key.`;
export const OLLAMA_HINT = 'No key needed. Start Ollama on this computer first.';
export const KEY_BUSY = 'Loading its models…';

// Local: models on this computer, through llama.cpp.
export const LOCAL_LABEL = 'Run on this computer';
export const LOCAL_NAME = 'Local models';
export const LOCAL_NOTE = 'Free, no account, and what they read stays here';
export const LOCAL_START = 'Set up';
export const LOCAL_CONTINUE = 'Continue';
export const LOCAL_TITLE = 'Run models on this computer';
export const LOCAL_SUB = 'Choose what to install. llama.cpp, the program that runs them, comes along.';
export const LOCAL_CHAT_LABEL = 'To chat with';
export const LOCAL_CHAT_NONE = 'No local chat model';
export const LOCAL_CHAT_NONE_NOTE = 'Connect an agent, an account, or a key for chat in the next step';
export const LOCAL_HELPERS_LABEL = 'Helpers';
export const LOCAL_HELPERS_SUB = 'Small models for the jobs around a chat. They work beside any chat model.';
export const LOCAL_PROGRESS_TITLE = 'Installing';
export const LOCAL_PROGRESS_SUB = 'You can leave this page. The downloads go on, and continue where they stopped.';
export const LOCAL_READY_TITLE = 'Ready on this computer';
export const LOCAL_READY_SUB = 'Everything you chose is installed.';
export const LOCAL_HELPERS_READY = 'Your local helpers are ready. Choose who you chat with.';

// The device-code panel (ChatGPT plan).
export const codeTitle = (name) => `Sign in to ${name}`;
export const CODE_SUB = 'Open the page, enter this code, and come back here.';
export const CODE_WAITING = 'Waiting for you to finish there…';
export const CODE_EXPIRED = 'The code expired before it was used.';
export const CODE_NEW = 'Get a new code';
export const CODE_OPEN = 'Open the page';

// Pick.
export const PICK_SEARCH = 'Search models';
export const PICK_NOTE = 'Sends one short message to check it answers.';
export const SAY_HELLO = 'Say hello';
export const PICK_NO_MATCH = 'No model matches.';
export const PICK_EMPTY = 'This provider lists no models.';
export const PICK_FAILED = 'Could not load the models';

// Hello: the ways out of a failure, then the finish.
export const TRY_AGAIN = 'Try again';
export const CHANGE_KEY = 'Change the key';
export const SIGN_IN_AGAIN = 'Sign in again';
export const PICK_OTHER = 'Pick another model';
export const CONNECT_OTHER = 'Choose something else';
export const START = 'Start chatting';
export const UTILITY_LABEL = 'Also use it to name threads and draft commit messages';
export const UTILITY_NOTE = 'It suggests memories in the background too. These are extra calls to this model.';
export const NEXT_LABEL = 'Or set up something first';
export const NEXT = [
  { id: 'project', icon: 'folder', title: 'Open a project', note: 'Work in a folder of yours' },
  { id: 'chat', icon: 'message', title: 'Connect a chat', note: 'WhatsApp or Telegram' },
  { id: 'profile', icon: 'user', title: 'Introduce yourself', note: 'Your profile and its tone' },
];

// KEY_PROVIDERS fill what is the same for everyone on a host; the key is
// the owner's. Ollama runs locally and asks for none, and Other names its
// own endpoint.
export const KEY_PROVIDERS = [
  { id: 'openrouter', name: 'OpenRouter', style: 'completion', endpoint: 'https://openrouter.ai/api/v1' },
  { id: 'openai', name: 'OpenAI', style: 'responses', endpoint: 'https://api.openai.com/v1' },
  { id: 'anthropic', name: 'Anthropic', style: 'messages', endpoint: 'https://api.anthropic.com/v1' },
  { id: 'gemini', name: 'Gemini', style: 'generatecontent', endpoint: 'https://generativelanguage.googleapis.com/v1beta' },
  { id: 'ollama', name: 'Ollama', style: 'completion', endpoint: 'http://127.0.0.1:11434/v1', keyless: true },
  { id: 'custom', name: 'Other', style: 'completion', endpoint: '', custom: true },
];

// providerForKey names the KEY_PROVIDERS id a pasted key belongs to, "" when
// nothing in it says so. Order matters: the vendors that extend OpenAI's
// "sk-" come first. A bare "sk-" stays unknown, because many hosts use it.
// An env reference is read by its variable's name.
export function providerForKey(raw) {
  const key = String(raw || '').trim();
  if (key.startsWith('env:')) {
    const name = key.slice(4).toUpperCase();
    if (name.includes('OPENROUTER')) return 'openrouter';
    if (name.includes('ANTHROPIC') || name.includes('CLAUDE')) return 'anthropic';
    if (name.includes('GEMINI') || name.includes('GOOGLE')) return 'gemini';
    if (name.includes('OPENAI')) return 'openai';
    return '';
  }
  if (key.startsWith('sk-or-')) return 'openrouter';
  if (key.startsWith('sk-ant-')) return 'anthropic';
  if (key.startsWith('sk-proj-') || key.startsWith('sk-svcacct-')) return 'openai';
  if (key.startsWith('AIza')) return 'gemini';
  return '';
}

// usd prints a rate without noise: whole dollars bare, cents to two places,
// and smaller rates with the digits that make them non-zero.
const usd = (n) => {
  if (Number.isInteger(n)) return `$${n}`;
  if (n >= 0.01) return `$${n.toFixed(2)}`;
  return `$${Number(n.toPrecision(2))}`;
};

// priceText is a model's price in one short line, from the server's fields
// alone: free is the server's verdict, and an undeclared rate card answers
// "" — unknown is never shown as free.
export function priceText(model) {
  if (model?.free) return 'Free';
  const p = model?.pricing;
  if (!p) return '';
  if (p.inputPerMillionUsd || p.outputPerMillionUsd) return `${usd(p.inputPerMillionUsd || 0)} in · ${usd(p.outputPerMillionUsd || 0)} out`;
  if (p.requestUsd) return `${usd(p.requestUsd)} per request`;
  return '';
}

// priceLabel is the picker's three-state price verdict: the rate text when
// the card prices the model, "Paid" when a card exists but no rate reads,
// and "No price listed" when the provider declares none — the states an
// owner could not tell apart before. The server's free verdict already
// covers models on this machine, so they read "Free" here like any other.
export function priceLabel(model) {
  const t = priceText(model);
  if (t !== '') return t;
  if (model?.pricing) return 'Paid';
  return 'No price listed';
}

// The agent catalog step.
export const CATALOG_HEADING = 'Install an agent';
export const CATALOG_SUB = 'NusaShell installs it for you. Then sign in if it asks.';
export const COPY = 'Copy';
export const COPIED = 'Copied';
export const PROBE_FAILED = 'The agent did not start.';
export const PROBE_TIMEOUT = 'The agent started but did not answer in time. Check again — a cold start can be slow.';
export const LOGIN_HINT = (cmd) => `Installed, but not signed in. Run ${cmd} in your terminal, then check again.`;
export const LOGIN_GENERIC = 'Sign in with this agent in your terminal, then check again.';
export const CHECK_AGAIN = 'Check again';
export const PROBE_BUSY = 'Checking the agent…';

// Agent sign-in: the probe's auth offer and the wait while a
// non-terminal method runs (a device code, a browser flow).
export const agentSignInTitle = (label) => `${label} is installed. Sign in to use it.`;
export const SIGN_IN = 'Sign in';
export const LOCAL_BROWSER_HINT = 'Opens a browser on the computer that runs NusaShell.';
export const OR_TERMINAL_SIGN_IN = 'Or sign in from a terminal:';
export const SIGN_IN_WAITING = 'Waiting for you to finish signing in…';
export const SIGN_IN_OPEN_PAGE = 'Open the sign-in page';
export const LOCAL_BROWSER_WAITING = 'A browser may have opened on the computer that runs NusaShell. Finish signing in there.';
export const CANCEL = 'Cancel';
export const SIGN_IN_STILL_OUT = 'Still signed out. Try again.';
export const SIGN_IN_FAILED_NOTE = 'Sign-in did not finish.';

export const listedModels = (p) => (p?.models || []).filter((m) => m?.listed !== false);

// needsSetup is true once both lists have loaded empty.
// The record of the local models alone counts only once it holds a chat
// model: a computer with just a search helper still has nobody to talk to.
const canChat = (p) => !p.managed || listedModels(p).some((m) => !m.modelType || m.modelType === 'text');
export const needsSetup = (s) => s.providers.status === 'ready' && !s.providers.items.some(canChat)
  && s.agents.status === 'ready' && !s.agents.items.length;

// setupWizardVisible decides whether the first-run wizard owns the home
// pane: a held step, an empty install, or a parked key sign-in result the
// callback left for it.
export function setupWizardVisible({ held, needsSetup, resultPending }) {
  return Boolean(held || needsSetup || resultPending);
}
