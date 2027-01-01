// ROOM_VERBS names the tools whose subject is another room, and the verb the
// row reads. A room tool names the room itself, so the generic summary (which
// would print the raw id from the arguments) does not apply to it.
const ROOM_VERBS = {
  conversation_send: 'Sent',
  conversation_stop: 'Stopped',
  conversation_read: 'Read',
  conversation_wait: 'Waited for',
  conversation_search: 'Searched',
  conversation_spawn: 'Spawned',
  conversation_export: 'Exported',
  sidekick: 'Handed to',
  sidekick_wait: 'Waited for',
  sidekick_stop: 'Stopped',
  sidekick_answer: 'Answered',
};

// shortHandle is a room id said short: its last six characters, marked as a
// handle, which is all a row can honestly show before the result names it. Where
// another id the client has met ends alike, it is the shortest suffix none of
// them shares, so a handle grows only when a new id collides with it. `among`
// holds those ids; the id itself is never among its rivals.
export function shortHandle(id, among = new Set()) {
  const s = String(id || '').trim();
  if (!s) return '';
  const taken = (n) => { const tail = s.slice(-n); for (const x of among) if (x !== s && x.endsWith(tail)) return true; return false; };
  let n = Math.min(6, s.length);
  while (n < s.length && taken(n)) n++;
  return '@' + s.slice(-n);
}

// roomName is how one room reads: its label, its title, or the short handle of
// its id when it has neither. A label is already a handle, so it takes no
// quotes; a title is not one, so it is quoted and never given an at-sign — an
// at-sign on a title would invent a handle nobody has.
//
// It reads both shapes a tool answers with: a target that carries the thread
// object (send, stop, read, wait, export, and spawn once it has one), and a
// flat search hit (threadId, label, title). One reader for one shape on screen.
// roomName reads one room's name. A room the client has loaded reads from its own
// record first, so a row names it the same way while its call runs and after the
// answer lands; the answer's thread is the fallback for a room the client has not
// loaded, and the handle the last one. A room the client has not loaded reads as
// its handle until its answer names it. If such rows ever come to more than one
// in ten of a transcript's room rows, read the room from the server, cached,
// rather than widen this fallback (BL-10).
function roomName(s, knownRoom) {
  const k = knownRoom(s.id);
  const from = k.label || k.title ? k : s;
  const label = String(from.label || '').trim();
  const title = String(from.title || '').trim();
  return { id: s.whole ? s.id : '', label, title, short: label || title ? '' : k.handle };
}

// partialId reads the id out of arguments that are still arriving: a tool's
// input streams as text, so its first frames are not JSON yet and the row
// would have nothing to show for them.
function partialId(input) {
  const m = /"conversationId"\s*:\s*"([^"\\]*)/.exec(String(input || ''));
  return m ? m[1].trim() : '';
}

// toolRoom answers the room (or rooms) a tool row names, or null for a tool
// that names none. The result is the source: a thread object the server read
// when the call was made — an id in the transcript is not a name, and a cache
// here would go stale the first time a label changed.
//
// While the call still runs there is no result yet, so the row falls back to
// what the input named (a short handle, or the label the caller already used),
// because an empty summary would read as a tool that was never called.
export function toolRoom(name, input, output, knownRoom = noRooms, implicitId = '') {
  const verb = ROOM_VERBS[name];
  if (!verb) return null;
  let args = null;
  try { args = JSON.parse(input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(output || ''); } catch { /* no result yet */ }
  // A search names the query it ran. An export answers a file and a count rather
  // than a room, so the row shows what it wrote.
  const detail = name === 'conversation_search' ? (typeof args?.query === 'string' ? args.query : '')
    : name === 'conversation_export' ? String(out?.path || '') : '';
  return { verb, detail, names: roomSubjects(name, input, output, implicitId).map((s) => roomName(s, knownRoom)).filter(named) };
}

// noRooms is the room book of a caller that knows no rooms: no names, and a
// handle over the id alone.
const noRooms = (id) => ({ label: '', title: '', handle: shortHandle(id) });

// subject reads one room from an answer's shape: a thread object, or a flat search
// hit. whole says the id comes from something complete, an answer or an input that
// parsed. A call still streaming its input names nothing the client may register.
const subject = (src, whole) => {
  const t = src?.thread || src?.sidekick || src || {};
  return { id: String(t.id || t.threadId || '').trim(), label: String(t.label || '').trim(), title: String(t.title || '').trim(), whole };
};

// roomSubjects reads the rooms a room tool call names: every hit of a search, else
// the thread its answer carries, else the id it was called with. The row reads
// these, and so does the client's registry of the ids it has met, so both read a
// call the same way.
//
// The input is read as an opaque handle, never as a name. A model can write a
// label where an id belongs, and a call that fails never gets a result to
// correct it — so the transcript must not repeat the model's word as if the
// room were really called that. The handle is the last six characters of what
// it wrote, until the result says what the room is.
export function roomSubjects(name, input, output, implicitId = '') {
  if (!ROOM_VERBS[name]) return [];
  let args = null;
  try { args = JSON.parse(input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(output || ''); } catch { /* no result yet */ }
  // One hit per room, each already flat, so a list of rooms reads as a list of names.
  if (name === 'conversation_search') return (Array.isArray(out?.hits) ? out.hits : []).map((h) => subject(h, true));
  // A spawn answers an id until its thread object lands.
  if (out) return [subject(out, true)];
  const asked = typeof args?.conversationId === 'string' ? args.conversationId.trim() : partialId(input);
  const implicit = name.startsWith('sidekick') ? String(implicitId || '').trim() : '';
  const id = asked.replace(/^@/, '') || implicit;
  return [{ id, label: '', title: '', whole: !!args || (!asked && !!implicit) }];
}

// named drops a room the answer said nothing about, so an empty handle never
// renders as a blank gap.
const named = (n) => !!(n.label || n.title || n.short);
