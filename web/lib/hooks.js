// The Settings → Hooks text model: the four lifecycle hook events in turn
// order, and the edits the form makes on the owner's hooks.json. Form edits
// parse the file, touch only the one entry they change, and serialize the
// rest back — unknown events, unknown fields, and their order stay as the
// owner wrote them.

// HOOK_EVENTS is the closed set of events, in the order a turn reaches them
// and Settings lists them.
export const HOOK_EVENTS = [
  { id: 'UserPromptSubmit', desc: 'Before a message is accepted', matcher: false },
  { id: 'PreToolUse', desc: 'Before a tool runs', matcher: true },
  { id: 'PostToolUse', desc: 'After a tool ran', matcher: true },
  { id: 'Stop', desc: 'When the model is about to finish', matcher: false },
];

export const HOOK_USES_MATCHER = Object.fromEntries(HOOK_EVENTS.map((e) => [e.id, e.matcher]));

export const HOOK_TIMEOUT_DEFAULT = 60;
export const HOOK_TIMEOUT_MAX = 600;

// DEFAULT_HOOKS_TEXT is the empty file the first form edit starts from.
export const EMPTY_HOOKS_TEXT = '{\n  "hooks": {}\n}\n';

// parseHooksDoc reads the owner's text as a JSON object. A document that is
// not JSON, or not an object, answers an error instead: the form is closed
// while the file cannot run, and Edit file is the only way back.
export function parseHooksDoc(text) {
  const raw = String(text ?? '');
  if (!raw.trim()) return { doc: { hooks: {} }, error: '' };
  let doc;
  try {
    doc = JSON.parse(raw);
  } catch (e) {
    return { doc: null, error: e?.message || 'not valid JSON' };
  }
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) {
    return { doc: null, error: 'the hooks file must be a JSON object' };
  }
  return { doc, error: '' };
}

// hookRuns reports whether the server uses this command handler: a handler
// that declares args (a non-empty array) or if (a non-empty string) is kept
// in the file and listed as not used (ADR-0023 §1), so the entry list skips
// it exactly as the server does and the rows stay paired by index.
function hookRuns(handler) {
  const args = handler.args;
  if (args !== undefined && args !== null && (!Array.isArray(args) || args.length > 0)) return false;
  const cond = handler.if;
  if (cond !== undefined && cond !== null && cond !== '') return false;
  return true;
}

// hookEntries walks the document's known events in turn order and answers
// one entry per command handler, in the same order the server lists them:
// { event, matcher, command, timeout, group, index, ref }.
export function hookEntries(doc) {
  const out = [];
  const hooks = doc?.hooks && typeof doc.hooks === 'object' && !Array.isArray(doc.hooks) ? doc.hooks : {};
  for (const ev of HOOK_EVENTS) {
    const groups = Array.isArray(hooks[ev.id]) ? hooks[ev.id] : [];
    groups.forEach((group, gi) => {
      if (!group || typeof group !== 'object') return;
      const handlers = Array.isArray(group.hooks) ? group.hooks : [];
      handlers.forEach((handler, hi) => {
        if (!handler || typeof handler !== 'object' || handler.type !== 'command') return;
        if (!hookRuns(handler)) return;
        out.push({
          event: ev.id,
          matcher: typeof group.matcher === 'string' ? group.matcher : '',
          command: typeof handler.command === 'string' ? handler.command : '',
          timeout: Number.isInteger(handler.timeout) && handler.timeout > 0 ? handler.timeout : HOOK_TIMEOUT_DEFAULT,
          group: gi,
          handler: hi,
          ref: { event: ev.id, gi, hi },
        });
      });
    });
  }
  return out;
}

// normalizeHooks returns the document with a writable `hooks` object, so an
// edit on a file that had none (or had a non-object) still lands in JSON.
function normalizeHooks(doc) {
  if (!doc.hooks || typeof doc.hooks !== 'object' || Array.isArray(doc.hooks)) doc.hooks = {};
  return doc;
}

function clampTimeout(value) {
  const n = Number.parseInt(value, 10);
  if (!Number.isFinite(n) || n <= 0) return HOOK_TIMEOUT_DEFAULT;
  return Math.min(n, HOOK_TIMEOUT_MAX);
}

// serializeHooks writes the document back: two-space JSON, the owner's other
// keys and their order kept.
export function serializeHooks(doc) {
  return JSON.stringify(doc, null, 2) + '\n';
}

// addHook appends one command handler to its event. An empty matcher is left
// off the group; a matcher on an event that ignores it is never written. A
// group that already carries the same command refuses the second one.
export function addHook(text, input) {
  const { doc, error } = parseHooksDoc(text);
  if (error) return { text, error };
  normalizeHooks(doc);
  const event = HOOK_EVENTS.find((e) => e.id === input.event) || HOOK_EVENTS[0];
  const command = String(input.command ?? '').trim();
  if (!command) return { text, error: 'A hook needs a command.' };
  const matcher = event.matcher ? String(input.matcher ?? '').trim() : '';
  const groups = Array.isArray(doc.hooks[event.id]) ? doc.hooks[event.id] : (doc.hooks[event.id] = []);
  for (const g of groups) {
    if (!g || typeof g !== 'object') continue;
    if ((typeof g.matcher === 'string' ? g.matcher : '') !== matcher) continue;
    const handlers = Array.isArray(g.hooks) ? g.hooks : [];
    if (handlers.some((h) => h?.type === 'command' && h.command === command)) {
      return { text, error: 'That hook is already in the file.' };
    }
  }
  const handler = { type: 'command', command, timeout: clampTimeout(input.timeout) };
  const match = groups.find((g) => g && typeof g === 'object' && (typeof g.matcher === 'string' ? g.matcher : '') === matcher);
  if (match) {
    if (!Array.isArray(match.hooks)) match.hooks = [];
    match.hooks.push(handler);
  } else {
    groups.push(matcher ? { matcher, hooks: [handler] } : { hooks: [handler] });
  }
  return { text: serializeHooks(doc), error: '' };
}

// updateHook rewrites the command, matcher, and timeout of the entry at ref
// (the {event, gi, hi} hookEntries gave it). Moving between matchers puts
// the handler in the group of the new matcher, appending one when none has
// it yet; a hook matching every tool keeps an empty matcher, left off.
export function updateHook(text, ref, input) {
  const { doc, error } = parseHooksDoc(text);
  if (error) return { text, error };
  normalizeHooks(doc);
  const groups = Array.isArray(doc.hooks[ref.event]) ? doc.hooks[ref.event] : null;
  const group = groups?.[ref.gi];
  const handler = group?.hooks?.[ref.hi];
  if (!handler) return { text, error: 'That hook is no longer in the file.' };
  const command = String(input.command ?? '').trim();
  if (!command) return { text, error: 'A hook needs a command.' };
  const matcher = HOOK_USES_MATCHER[ref.event] ? String(input.matcher ?? '').trim() : '';
  const timeout = clampTimeout(input.timeout);
  const priorMatcher = typeof group.matcher === 'string' ? group.matcher : '';
  if (matcher !== priorMatcher) {
    group.hooks.splice(ref.hi, 1);
    if (group.hooks.length === 0) groups.splice(ref.gi, 1);
    const target = groups.find((g) => g && typeof g === 'object' && (typeof g.matcher === 'string' ? g.matcher : '') === matcher);
    handler.type = 'command';
    handler.command = command;
    handler.timeout = timeout;
    if (target) {
      if (!Array.isArray(target.hooks)) target.hooks = [];
      target.hooks.push(handler);
    } else {
      groups.push(matcher ? { matcher, hooks: [handler] } : { hooks: [handler] });
    }
    return { text: serializeHooks(doc), error: '' };
  }
  handler.type = 'command';
  handler.command = command;
  handler.timeout = timeout;
  return { text: serializeHooks(doc), error: '' };
}

// deleteHook removes the handler at ref, and the matcher group with it when
// nothing is left in that group.
export function deleteHook(text, ref) {
  const { doc, error } = parseHooksDoc(text);
  if (error) return { text, error };
  normalizeHooks(doc);
  const groups = Array.isArray(doc.hooks[ref.event]) ? doc.hooks[ref.event] : null;
  const group = groups?.[ref.gi];
  if (!group || !Array.isArray(group.hooks) || !group.hooks[ref.hi]) {
    return { text, error: 'That hook is no longer in the file.' };
  }
  group.hooks.splice(ref.hi, 1);
  if (group.hooks.length === 0) groups.splice(ref.gi, 1);
  return { text: serializeHooks(doc), error: '' };
}

// setHooksDisabled writes the top-level disableAllHooks switch: true is
// written, false removes the key so the file keeps only what it needs.
export function setHooksDisabled(text, disabled) {
  const { doc, error } = parseHooksDoc(text);
  if (error) return { text, error };
  if (disabled) doc.disableAllHooks = true;
  else delete doc.disableAllHooks;
  return { text: serializeHooks(doc), error: '' };
}

// lastRunText is the small status one hook's last run shows: "OK · 120 ms ·
// 2m ago", "Blocked · …", "Failed: <detail>" — or the plain line for a hook
// that has not run since the server started.
export function lastRunText(last, now = Date.now()) {
  if (!last || !last.at) return 'Not run since NusaShell started';
  const ms = Number(last.durationMs || 0);
  const at = new Date(last.at).getTime();
  const secs = Math.max(0, Math.floor((now - at) / 1000));
  const rel = secs < 60 ? 'just now' : secs < 3600 ? `${Math.floor(secs / 60)}m ago` : secs < 86400 ? `${Math.floor(secs / 3600)}h ago` : `${Math.floor(secs / 86400)}d ago`;
  const head = last.outcome === 'blocked' ? 'Blocked' : last.outcome === 'failed' ? 'Failed' : 'OK';
  const detail = last.outcome === 'failed' && last.detail ? `: ${last.detail}` : '';
  return `${head}${detail} · ${ms} ms · ${rel}`;
}

// lastRunTone names the colour of a last-run line: failed is bad, blocked is
// warn, a clean run is quiet.
export function lastRunTone(last) {
  if (!last) return 'text-faint';
  if (last.outcome === 'failed') return 'text-bad';
  if (last.outcome === 'blocked') return 'text-warn';
  return 'text-muted';
}
