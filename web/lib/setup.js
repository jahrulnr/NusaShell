// Copy and pure helpers for the first-run ACP step (components/setup.js):
// which install step a catalog entry offers on this machine, and the words
// around the probe-before-save flow. Strings live here so the component
// stays markup.

export const CATALOG_HEADING = 'Install an agent';
export const CATALOG_SUB = 'Free or open-source agents that speak ACP. Pick one, run its install line in your terminal, then sign in — NusaShell proves it works before adding it.';
export const SEE_ALL = 'See all options';
export const HIDE_ALL = 'Hide options';
export const COPY = 'Copy';
export const COPIED = 'Copied';
export const PROBE_FAILED = 'The agent did not start. The install line stays below.';
export const PROBE_TIMEOUT = 'The agent started but did not answer in time. Check again — a cold start can be slow.';
export const LOGIN_HINT = (cmd) => `Installed, but not signed in. Run ${cmd} in your terminal, then check again.`;
export const LOGIN_GENERIC = 'Sign in with this agent in your terminal, then check again.';
export const CHECK_AGAIN = 'Check again';
export const STILL_LOOKING = 'Still looking for the agent…';
export const POLL_DONE = 'Stopped looking. If you installed it, try Look again.';
export const PROBE_BUSY = 'Checking the agent…';
export const NOT_FOUND = 'not found on this machine';
export const INSTALL_MISSING = 'No install step published for this platform — see the docs.';

// The bounded look-again loop: one detect every 3 s, at most 20 tries — a
// minute of polling while the owner installs. The object is read live so a
// test can shrink the window.
export const POLL = { everyMs: 3_000, max: 20 };

// installFor answers the vendor's install step for the host platform —
// {kind, text} where kind is "command" (a shell line to copy) or
// "download" (a page to open). A platform the vendor left empty answers
// {kind: '', text: ''}: the card then says so and links the docs, because
// showing another platform's line for this host would be a guess.
export function installFor(entry, platform) {
  const step = entry?.install?.[platform];
  if (!step?.text) return { kind: '', text: '' };
  return { kind: step.kind || '', text: step.text };
}

// detectedFor finds the detect row whose command basename is one of the
// entry's binaries — the candidate a card's Use probes and saves.
export function detectedFor(entry, candidates) {
  const base = (cmd) => String(cmd || '').split(/[\\/]/).pop().replace(/\.(exe|cmd|bat)$/i, '');
  return (candidates || []).find((c) => (entry?.binaries || []).includes(base(c?.command)));
}

// setupWizardVisible decides whether the first-run wizard owns the home
// pane: a held step, an empty install, or a parked key sign-in result the
// callback left for it.
export function setupWizardVisible({ held, needsSetup, resultPending }) {
  return Boolean(held || needsSetup || resultPending);
}
