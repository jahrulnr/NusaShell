// HTTP client for the loopback API. Every failure becomes an ApiError with
// the server's problem+json `code`/`detail`, or a client-side code for
// network failure and timeout, so callers never parse provider text.

// The server sets no HTTP write timeout; upstream calls are bounded by
// service.header_timeout (30s default) plus streaming idle time. Plain
// reads/writes answer from local storage, so 30s is a generous ceiling.
// Calls that reach a provider (provider save/import, compaction) get the
// long budget instead of failing before the backend does.
export const TIMEOUT_MS = 30_000;
export const LONG_TIMEOUT_MS = 10 * 60_000;
// GIT_TIMEOUT_MS is how long the owner's git reads and mutations are waited
// for: above the server's own 30 s deadline, so git's 504 is the answer that
// reaches the owner when git runs long, not this client's timeout.
const GIT_TIMEOUT_MS = 60_000;

export class ApiError extends Error {
  constructor(status, code, message, problem = false, data = null) {
    super(message);
    this.status = status;
    this.code = code;
    // problem is true when the body was our own problem document (it carried
    // a code): the status is then the server's answer, not a gateway's.
    this.problem = problem;
    // data is the parsed problem body, so a caller can read the extras a
    // problem carries beyond code/detail — plugin_check_failed's masked
    // program output is one.
    this.data = data;
  }
}

// The session's CSRF token, echoed on every state-changing request when
// the server requires a login. The session cookie itself is HttpOnly.
let csrfToken = '';
export function setCsrf(token) { csrfToken = token || ''; }
// onUnauthenticated runs when the server says the session is gone.
let unauthenticated = () => {};
export function onUnauthenticated(fn) { unauthenticated = fn; }

export async function request(method, path, { body, timeout = TIMEOUT_MS, signal, keepalive = false, contentType, headers: extraHeaders } = {}) {
  // A signal already aborted — a cancel that landed while a question
  // was open — rejects the way an in-flight abort does, without a fetch.
  if (signal?.aborted) throw signal.reason ?? new DOMException('The operation was aborted.', 'AbortError');
  // A Blob/ArrayBuffer/view body goes out byte-for-byte — file uploads and
  // document imports are raw bodies, not JSON. contentType names the wire
  // type; extraHeaders carries request-scoped headers like If-Match.
  // timeout null means no client deadline: the caller cancels through
  // signal instead (a big transfer must not die at ten minutes).
  const raw = body instanceof Blob || body instanceof ArrayBuffer || ArrayBuffer.isView(body);
  const ctl = new AbortController();
  const timer = timeout ? setTimeout(() => ctl.abort(new DOMException('timeout', 'TimeoutError')), timeout) : null;
  const onAbort = () => ctl.abort(signal.reason);
  signal?.addEventListener('abort', onAbort, { once: true });
  let res;
  try {
    res = await fetch(path, {
      method,
      signal: ctl.signal,
      keepalive,
      headers: {
        ...(body === undefined || body instanceof FormData || raw ? {} : { 'Content-Type': 'application/json' }),
        ...(contentType ? { 'Content-Type': contentType } : {}),
        ...(extraHeaders || {}),
        ...(method !== 'GET' && csrfToken ? { 'X-CSRF-Token': csrfToken } : {}),
      },
      body: body === undefined || body instanceof FormData || raw ? body : JSON.stringify(body),
    });
  } catch (err) {
    clearTimeout(timer);
    signal?.removeEventListener('abort', onAbort);
    if (signal?.aborted) throw err;
    if (ctl.signal.aborted) throw new ApiError(0, 'timeout', 'The server took too long to answer.');
    throw new ApiError(0, 'network', 'Cannot reach the NusaShell server. Is `nusashell serve` running?');
  }
  if (res.status === 204) {
    clearTimeout(timer);
    signal?.removeEventListener('abort', onAbort);
    return null;
  }
  let text;
  try {
    text = await res.text();
  } catch (err) {
    if (signal?.aborted) throw err;
    if (ctl.signal.aborted) throw new ApiError(0, 'timeout', 'The server took too long to answer.');
    throw err;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', onAbort);
  }
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { /* non-JSON */ }
  if (res.status === 401 && data?.code === 'unauthenticated' && !path.startsWith('/api/auth/')) unauthenticated();
  if (!res.ok) {
    throw new ApiError(res.status, data?.code || 'http_' + res.status, data?.detail || data?.title || `Request failed (HTTP ${res.status})`, Boolean(data?.code), data);
  }
  return data;
}

// A request the server answers only when a model is done waits in silence, and
// a browser may drop such a connection when the computer's network changes
// (Firefox does, for 127.0.0.1 too). rejoin asks again after a drop, so it is
// only for a request the server joins to the work already running. A failure
// sooner than DROPPED_AFTER_MS means the server was not there: no retry.
const DROPPED_AFTER_MS = 3_000;
const REJOIN_PAUSE_MS = 1_000;
const REJOIN_TRIES = 5;
export async function rejoin(ask, { droppedAfter = DROPPED_AFTER_MS, pause = REJOIN_PAUSE_MS, tries = REJOIN_TRIES } = {}) {
  for (let n = 1; ; n++) {
    const asked = Date.now();
    try {
      return await ask();
    } catch (e) {
      if (e?.code !== 'network' || Date.now() - asked < droppedAfter || n >= tries) throw e;
    }
    await new Promise((resolve) => setTimeout(resolve, pause));
  }
}

const q = (params) => {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') s.set(k, v);
  const str = s.toString();
  return str ? '?' + str : '';
};
const id = encodeURIComponent;

// fileURL serves a local file a thread links to (a path, ~ path, or
// file: URL; relative paths resolve in the thread's workspace).
// ticketRef strips the display '#' off a ref for use in a URL path.
export const ticketRef = (ref) => String(ref ?? '').replace(/^#/, '');

export const fileURL = (cid, path, download = false) =>
  `/api/conversations/${id(cid)}/files` + q({ path, download: download ? 1 : undefined });

// placeFileURL is where the Files pane previews a path in the place: the
// conversation's files API once the room is saved, the place-scoped files
// API while the thread is still a draft. A chip that borrows the pane's
// preview sets it at creation so its tile needs no special case.
export const placeFileURL = (r, path, place) => r.id
  ? fileURL(r.id, path)
  : '/api/files?' + new URLSearchParams({ ...place, path });

// uploadPreviewURL is where a stored upload's verified bytes are served
// for preview — by id only, so a restored draft chip and a fresh upload
// share one address and no blob URL has to persist.
export const uploadPreviewURL = (id) => `/api/uploads/${encodeURIComponent(id)}`;

// linkedFileURL is the files-API URL a link or picture inside a previewed
// document resolves through: the document's own route and place params,
// the link as path, and the document's path as from — the server joins a
// relative link under the document's folder. download and resolve do not
// carry over. A docURL that is not a files-API URL — a blob, a ticket
// attachment, empty — names no document folder, so the answer is ''.
export const linkedFileURL = (docURL, path) => {
  const [base, query = ''] = String(docURL ?? '').split('?');
  if (base !== '/api/files' && !/^\/api\/conversations\/[^/]+\/files$/.test(base)) return '';
  const params = new URLSearchParams(query);
  const from = params.get('path');
  if (from === null) return '';
  params.delete('download');
  params.delete('resolve');
  params.set('path', path);
  params.set('from', from);
  return base + '?' + params.toString();
};

// sourceOf is where a piece of media is served from: the local preview of
// a file still being attached, else the files API for a stored file. A
// remote address is never fetched on the owner's behalf — it shows as a
// name only.
export const sourceOf = (room, a) => a.preview || (a.uri?.startsWith('file:') && room?.id ? fileURL(room.id, a.uri) : '');

export const api = {
  authStatus: () => request('GET', '/api/auth/status'),
  login: (password) => request('POST', '/api/auth/login', { body: { password } }),
  logout: () => request('POST', '/api/auth/logout'),
  changePassword: (current, next) => request('POST', '/api/owner/password', { body: { current, new: next } }),

  // conversations reads the room list: one page by default, one project's
  // threads with projectId. channelLinked asks for every room a chat answers —
  // the server answers that set whole, so it takes no offset and no limit.
  // automationRooms is the ordinary paged list narrowed to project-less
  // automation rooms. q is the title search: the server matches and ranks,
  // the client sends it raw (the helper drops an empty one).
  conversations: (offset = 0, limit = 30, { projectId, channelLinked, automationRooms, q: query, signal } = {}) => request('GET', '/api/conversations'
    + q(channelLinked ? { channelLinked: true } : { offset, limit, projectId, automationRooms, q: query }), { signal }),
  conversation: (cid) => request('GET', `/api/conversations/${id(cid)}`),
  messages: (cid, start, limit = 60) => request('GET', `/api/conversations/${id(cid)}/messages` + q({ start, limit })),
  // rateMessage stores the owner's verdict on an assistant reply — reason
  // is the optional why, sent only when there are words for it. The answer
  // is the rating as stored; unrateMessage clears it.
  rateMessage: (cid, mid, verdict, reason) => request('PUT', `/api/conversations/${id(cid)}/messages/${id(mid)}/feedback`, { body: reason ? { verdict, reason } : { verdict } }),
  unrateMessage: (cid, mid) => request('DELETE', `/api/conversations/${id(cid)}/messages/${id(mid)}/feedback`),
  // annotate sets any of { title, projectId ('' leaves the project), pinned }.
  // A room's metadata write is a job behind that room's turn: the answer takes as long as the turn.
  annotate: (cid, patch) => request('PATCH', `/api/conversations/${id(cid)}`, { body: patch, timeout: LONG_TIMEOUT_MS }),
  // A delete waits for the room's running turn to stop, and an agent may take
  // a while to answer the stop, so it gets longer than a plain call.
  remove: (cid) => request('DELETE', `/api/conversations/${id(cid)}`, { timeout: 2 * 60_000 }),
  // A purge can run a while — every thread, its uploads, page marks,
  // and saved views. The confirm word is the contract's own check.
  deleteAllConversations: () => request('DELETE', '/api/conversations', { body: { confirm: 'DELETE' }, timeout: LONG_TIMEOUT_MS }),
  // commands is the room's slash-command catalog: the native commands plus the
  // room's agent commands, native first, each with this room's availability.
  // Without a conversationId it answers the native set, every row off.
  commands: (params) => request('GET', '/api/commands' + q(params || {}), { timeout: 20_000 }),
  // Reads the agent's own history of a thread whose turn was cut, and adds what
  // the thread lacks. The agent may have to start for it.
  catchUp: (cid, again = false) => request('POST', `/api/conversations/${id(cid)}/catch-up`, { body: { again }, timeout: LONG_TIMEOUT_MS }),
  // runCommand runs one native command — an action, not a turn. Compaction can
  // fold a lot of history, so it gets the long budget.
  runCommand: (cid, body) => request('POST', `/api/conversations/${id(cid)}/commands`, { body, timeout: LONG_TIMEOUT_MS }),
  // The cross-thread activity log — which thread called which
  // conversation tool. Metadata only; ?caller=/target=/limit= filter it.
  controlActivity: (params) => request('GET', '/api/conversation-control/activity' + q(params)),
  context: (params) => request('GET', '/api/context' + q(params)),

  providers: () => request('GET', '/api/providers?limit=100'),
  provider: (pid) => request('GET', `/api/providers/${id(pid)}`),
  // The Utility role's connection presets — app knowledge, not owner state.
  modelPresets: () => request('GET', '/api/model-presets'),
  saveProvider: (pid, doc) => request('PUT', `/api/providers/${id(pid)}`, { body: doc, timeout: LONG_TIMEOUT_MS }),
  importModels: (pid) => request('POST', `/api/providers/${id(pid)}/import-models`, { timeout: LONG_TIMEOUT_MS }),
  deleteProvider: (pid) => request('DELETE', `/api/providers/${id(pid)}`),
  // signOutProvider clears the stored credential — api key or account
  // sign-in — and answers the provider projection after the change.
  signOutProvider: (pid) => request('DELETE', `/api/providers/${id(pid)}/credential`),
  // startSignIn begins a device-code session (202: signInId, userCode,
  // verificationUrl, intervalSeconds, expiresAt); pollSignIn reads it.
  // Neither route takes a body, and sessions live in memory server-side.
  startSignIn: (pid) => request('POST', `/api/providers/${id(pid)}/sign-in`),
  pollSignIn: (pid, sessionId) => request('GET', `/api/providers/${id(pid)}/sign-in/${id(sessionId)}`),
  // startKeySignIn begins a browser key consent (200: authorizeUrl,
  // expiresAt); completeKeySignIn trades the callback's code for one
  // result word — an outcome, never an HTTP error.
  startKeySignIn: (pid) => request('POST', `/api/providers/${id(pid)}/key-sign-in`),
  completeKeySignIn: (pid, sessionId, code) => request('POST', `/api/providers/${id(pid)}/key-sign-in/${id(sessionId)}/complete`, { body: { code } }),
  upstreams: (pid, model) => request('GET', `/api/providers/${id(pid)}/upstreams` + q({ model })),
  mediaCapabilities: (pid, model, endpoint, refresh) => request('GET', `/api/providers/${id(pid)}/media-capabilities` + q({ model, endpoint, refresh: refresh ? 'true' : '' })),
  saveMediaOptions: (pid, model, options) => request('PUT', `/api/providers/${id(pid)}/media-options` + q({ model }), { body: options }),

  projects: () => request('GET', '/api/projects'),
  // Project-board tickets. `ref` is the display ref ("#12"), its number, or
  // the ticket id; the server path never carries the '#'.
  tickets: (pid, f) => request('GET', `/api/projects/${id(pid)}/tickets` + q(f || {})),
  // createTicket sends JSON, or FormData whose `ticket` field is that JSON
  // and whose repeatable `files` are the description's attachments.
  createTicket: (pid, doc) => request('POST', `/api/projects/${id(pid)}/tickets`, { body: doc }),
  // opts carries one page's cursors; callers follow commentsPage/activityPage
  // hasMore/nextCursor themselves until each list is complete.
  ticket: (pid, ref, opts = {}) => request('GET', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}` + q({
    seen: opts.seen ? 1 : undefined,
    commentsAfter: opts.commentsAfter, commentsBefore: opts.commentsBefore, activityBefore: opts.activityBefore, limit: opts.limit,
  })),
  updateTicket: (pid, ref, patch) => request('PATCH', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}`, { body: patch }),
  watchTicket: (pid, ref, threadId) => request('POST', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/watch`, { body: { threadId } }),
  unwatchTicket: (pid, ref, threadId) => request('DELETE', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/watch` + q({ thread: threadId })),
  // commentTicket sends multipart form data: a body field plus repeatable
  // files. FormData must not carry a manual Content-Type — the browser's
  // boundary is the contract.
  commentTicket: (pid, ref, form) => request('POST', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/comments`, { body: form }),
  // editTicketComment rewrites an owner comment's text — {"body": "..."},
  // empty string allowed while files remain; deleteTicketComment removes
  // the comment and its files (204).
  editTicketComment: (pid, ref, cid, body) => request('PATCH', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/comments/${id(cid)}`, { body: { body } }),
  deleteTicketComment: (pid, ref, cid) => request('DELETE', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/comments/${id(cid)}`),
  // getTicketComment reads one stored comment — the fetch a
  // resource.changed commentChange {id, deleted} makes for a loaded row;
  // the event itself carries no body by contract.
  getTicketComment: (pid, ref, cid) => request('GET', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/comments/${id(cid)}`),
  archiveTicket: (pid, ref) => request('POST', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/archive`, { body: {} }),
  restoreTicket: (pid, ref) => request('POST', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/restore`, { body: {} }),
  deleteTicket: (pid, ref) => request('DELETE', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}`),
  attachTicketFiles: (pid, ref, form) => request('POST', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/files`, { body: form }),
  detachTicketFile: (pid, ref, fid) => request('DELETE', `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/files/${id(fid)}`),
  ticketFileURL: (pid, ref, fid) => `/api/projects/${id(pid)}/tickets/${id(ticketRef(ref))}/files/${id(fid)}`,
  // actorStatus revalidates whether the named conversation rooms still
  // exist — the server's answer for actors on ticket rows already loaded.
  // ids is one batch of at most 100; the answer's `removed` map holds only
  // the ids whose lookup succeeded.
  actorStatus: (pid, ids) => request('POST', `/api/projects/${id(pid)}/tickets/actor-status`, { body: { ids } }),
  createProject: (doc) => request('POST', '/api/projects', { body: doc }),
  updateProject: (pid, doc) => request('PUT', `/api/projects/${id(pid)}`, { body: doc }),
  pinProject: (pid, pinned) => request('PATCH', `/api/projects/${id(pid)}`, { body: { pinned } }),
  deleteProject: (pid) => request('DELETE', `/api/projects/${id(pid)}`),
  restoreProject: (pid, doc) => request('POST', `/api/projects/${id(pid)}/restore`, { body: doc }),

  channels: () => request('GET', '/api/channels'),
  channelSettings: (name) => request('GET', `/api/channels/${id(name)}/settings`),
  saveChannelSettings: (name, doc) => request('PUT', `/api/channels/${id(name)}/settings`, { body: doc }),
  channelAction: (name, action) => request('POST', `/api/channels/${id(name)}/${action}`, { timeout: 60_000 }),
  // pairPhone asks the channel for a phone-number pairing code; the answer
  // is the channel status, code included once WhatsApp has issued it.
  pairPhone: (name, phone) => request('POST', `/api/channels/${id(name)}/pair-phone`, { body: { phone }, timeout: 60_000 }),
  cancelPhonePair: (name) => request('DELETE', `/api/channels/${id(name)}/pair-phone`),
  channelGroups: (name) => request('GET', `/api/channels/${id(name)}/groups`),
  channelQR: (name) => `/api/channels/${id(name)}/qr`,
  // contactsDirectory is one page of the unified directory: kind, q,
  // filter, cursor, and limit select it (ADR-0015 §1). contactsDirectoryEntry
  // is one entry's own page with its duplicates resolved.
  contactsDirectory: (params = {}, signal) => {
    const qs = new URLSearchParams();
    for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') qs.set(k, v);
    const q = qs.toString();
    return request('GET', '/api/contacts/directory' + (q ? '?' + q : ''), { signal });
  },
  contactsDirectoryEntry: (key, signal) => request('GET', '/api/contacts/directory/entry?' + new URLSearchParams({ key }), { signal }),
  contacts: (params = {}) => request('GET', '/api/contacts' + q(params)),
  contact: (cid) => request('GET', `/api/contacts/${id(cid)}`),
  createContact: (body) => request('POST', '/api/contacts', { body }),
  saveContact: (cid, body) => request('PATCH', `/api/contacts/${id(cid)}`, { body }),
  deleteContact: (cid) => request('DELETE', `/api/contacts/${id(cid)}`),
  mergeContact: (into, from) => request('POST', `/api/contacts/${id(into)}/merge`, { body: { from } }),
  contactSuggestions: () => request('GET', '/api/contact-suggestions'),
  contactGroups: () => request('GET', '/api/contact-groups'),
  saveContactGroup: (body) => request('PUT', '/api/contact-groups', { body }),
  deleteContactGroup: (channel, chatId) => request('DELETE', `/api/contact-groups?${new URLSearchParams({ channel, chatId })}`),
  contactRule: (channel) => request('GET', `/api/contact-rules/${id(channel)}`),
  // saveContactRule patches a channel's rules: the stranger rule, the
  // mid-turn intake, or both (ADR-0015 §7).
  saveContactRule: (channel, patch) => request('PUT', `/api/contact-rules/${id(channel)}`, { body: patch }),
  accessPolicies: () => request('GET', '/api/access-policies'),
  saveAccessPolicy: (pid, rules) => request('PUT', `/api/access-policies/${id(pid)}`, { body: rules }),
  guardDecisions: (params) => request('GET', '/api/guard-decisions' + q(params || {})),
  contactRequests: () => request('GET', '/api/contact-requests'),
  dismissContactRequest: (channel, externalId) => request('DELETE', `/api/contact-requests?${new URLSearchParams({ channel, externalId })}`),
  chats: (query = {}) => request('GET', '/api/chats' + q(query)),
  memories: (f, signal) => request('GET', '/api/memories' + q(f || {}), { signal }),
  createMemory: (doc) => request('POST', '/api/memories', { body: doc }),
  updateMemory: (mid, doc) => request('PUT', `/api/memories/${id(mid)}`, { body: doc }),
  memoryAction: (mid, action, reason) => request('POST', `/api/memories/${id(mid)}/actions`, { body: { action, reason } }),
  deleteMemory: (mid) => request('DELETE', `/api/memories/${id(mid)}`),
  // resetMemories clears one project's memories and suggestions, or every
  // scope's: { scope: 'all' } or { scope: 'project', project: <id> }.
  resetMemories: (f) => request('DELETE', '/api/memories' + q(f || {})),
  memoryResetSummary: () => request('GET', '/api/memories/reset-summary'),
  memorySuggestions: (f, signal) => request('GET', '/api/memory-suggestions' + q(f || {}), { signal }),
  decideMemorySuggestion: (sid, action, edit) => request('POST', `/api/memory-suggestions/${id(sid)}/actions`, { body: { action, edit } }),
  // The nightly memory pass's state and its manual run — 202 starts it in
  // the background, 409 while one already runs.
  memoryMaintenance: () => request('GET', '/api/memory/maintenance'),
  runMemoryMaintenance: () => request('POST', '/api/memory/maintenance/run'),
  // Short memory — the topics the nightly pass keeps, at most 50 already
  // in display order. Forget is final: the pass adds a topic back when
  // the owner keeps talking about it.
  memoryShort: () => request('GET', '/api/memory/short'),
  forgetShortTopic: (tid) => request('DELETE', `/api/memory/short/topics/${id(tid)}`),
  // Learned lines — what the nightly pass learned about the owner, split by
  // kind; enabled is memory and learning both on. Forget deletes; promote
  // moves the line into user.md (about) or soul.md (style) and answers the
  // updated profile view, or the server's 409/413 text.
  memoryLearned: () => request('GET', '/api/memory/learned'),
  forgetLearned: (lid) => request('DELETE', `/api/memory/learned/${id(lid)}`),
  promoteLearned: (lid) => request('POST', `/api/memory/learned/${id(lid)}/promote`),
  // skills reads one page of the Skills catalog for a workspace root (none:
  // the owner's roots only): q is the server-side search, group the
  // display-group filter, offset/limit the window. The answer carries the
  // page's rows plus total, catalog, per-group counts, and the learned
  // root's { dir, count }.
  skills: ({ workspace = '', q: query = '', group = '', offset, limit, signal } = {}) =>
    request('GET', '/api/skills' + q({ workspace, q: query, group, offset, limit }), { signal }),
  // skill is the Skills page's preview read: the row's identity fields, the
  // expanded body, the declared frontmatter pairs, and the resolved
  // directory's tree. skillFile reads one tree-listed text or markdown file;
  // the path is encoded per segment so a nested path keeps its slashes.
  skill: (name, workspace = '') => request('GET', `/api/skills/${id(name)}` + q({ workspace })),
  skillFile: (name, path, workspace = '') =>
    request('GET', `/api/skills/${id(name)}/files/${String(path || '').split('/').map(encodeURIComponent).join('/')}` + q({ workspace })),
  // deleteSkill removes one learned skill. The body carries the digest the
  // page showed — the file's bytes at read time.
  deleteSkill: (name, { workspace = '', digest }) =>
    request('DELETE', `/api/skills/${id(name)}` + q({ workspace }), { body: { digest } }),
  // resetSkills wipes the whole learned library — every folder in the
  // learned root — as one server-side decision. The answer is what it
  // removed: { removedSkills }.
  resetSkills: () => request('DELETE', '/api/skills'),
  // The owner's lifecycle hooks (ADR-0023): GET reads the hook file with
  // each hook's last run; PUT writes the whole text back under the revision
  // it was read at. /api/hooks is the automations' webhook, not this.
  lifecycleHooks: () => request('GET', '/api/lifecycle-hooks'),
  saveLifecycleHooks: (text, revision) => request('PUT', '/api/lifecycle-hooks', { body: { text, revision } }),
  plugins: () => request('GET', '/api/plugins'),
  plugin: (pid) => request('GET', `/api/plugins/${id(pid)}`),
  installPlugin: (body) => request('POST', '/api/plugins', { body, timeout: 5 * 60_000 }),
  enablePlugin: (pid) => request('POST', `/api/plugins/${id(pid)}/enable`),
  disablePlugin: (pid) => request('POST', `/api/plugins/${id(pid)}/disable`),
  // A plugin's hooks stay off until the owner allows them for the content
  // they read: the digest is the view's, and the answer holds for that
  // content alone (ADR-0023 §9).
  allowPluginHooks: (pid, digest) => request('POST', `/api/plugins/${id(pid)}/hooks/allow`, { body: { digest } }),
  blockPluginHooks: (pid) => request('POST', `/api/plugins/${id(pid)}/hooks/block`),
  updatePlugin: (pid) => request('POST', `/api/plugins/${id(pid)}/update`, { timeout: 5 * 60_000 }),
  configurePlugin: (pid, body) => request('PATCH', `/api/plugins/${id(pid)}/config`, { body }),
  // Account-scoped plugins keep their settings on named accounts; the
  // password only ever travels on the write body's own field.
  pluginAccounts: (pid, params = {}) => request('GET', `/api/plugins/${id(pid)}/accounts` + q(params)),
  addPluginAccount: (pid, body) => request('POST', `/api/plugins/${id(pid)}/accounts`, { body }),
  editPluginAccount: (pid, account, body) => request('PATCH', `/api/plugins/${id(pid)}/accounts/${id(account)}`, { body }),
  removePluginAccount: (pid, account) => request('DELETE', `/api/plugins/${id(pid)}/accounts/${id(account)}`),
  startProgram: (pid) => request('POST', `/api/plugins/${id(pid)}/program`, { timeout: 60_000 }),
  uninstallPlugin: (pid, keepData) => request('DELETE', `/api/plugins/${id(pid)}` + q({ keepData: keepData ? 'true' : 'false' })),
  marketplaces: () => request('GET', '/api/plugin-marketplaces'),
  marketplace: (name) => request('GET', `/api/plugin-marketplaces/${id(name)}`),
  pluginEntries: ({ signal, ...params } = {}) => request('GET', '/api/plugin-entries' + q(params), { signal }),
  // A registry's package as it is now: the exact version and its security scan.
  pluginRelease: (marketplace, ref, version = '') => request('GET', '/api/plugin-releases' + q({ marketplace, ref, version }), { timeout: 60_000 }),
  pluginTool: (tool) => request('GET', `/api/plugin-tools/${id(tool)}`),
  installPluginTool: (tool) => request('POST', `/api/plugin-tools/${id(tool)}/install`, { timeout: 16 * 60_000 }),
  addMarketplace: (source) => request('POST', '/api/plugin-marketplaces', { body: { source }, timeout: 5 * 60_000 }),
  refreshMarketplace: (name) => request('POST', `/api/plugin-marketplaces/${id(name)}/refresh`, { timeout: 5 * 60_000 }),
  removeMarketplace: (name) => request('DELETE', `/api/plugin-marketplaces/${id(name)}`),
  mcpRuntime: () => request('GET', '/api/mcp-runtime'),
  webSearch: () => request('GET', '/api/websearch'),
  updateWebSearch: (values) => request('PATCH', '/api/websearch', { body: values }),
  setWebSearchKey: (source, value) => request('PUT', `/api/websearch/keys/${id(source)}`, { body: { value } }),
  clearWebSearchKey: (source) => request('DELETE', `/api/websearch/keys/${id(source)}`),
  // A search waits on its slowest source, up to the timeout (2 minutes at most).
  testWebSearch: (body) => request('POST', '/api/websearch/test', { body, timeout: 3 * 60_000 }),
  automations: () => request('GET', '/api/automations'),
  createAutomation: (doc) => request('POST', '/api/automations', { body: doc }),
  updateAutomation: (aid, doc) => request('PUT', `/api/automations/${id(aid)}`, { body: doc }),
  enableAutomation: (aid, enabled) => request('PATCH', `/api/automations/${id(aid)}`, { body: { enabled } }),
  deleteAutomation: (aid) => request('DELETE', `/api/automations/${id(aid)}`),
  automationRuns: (aid) => request('GET', `/api/automations/${id(aid)}/runs`),
  runAutomation: (aid) => request('POST', `/api/automations/${id(aid)}/runs`),
  testAutomation: (aid) => request('POST', `/api/automations/${id(aid)}/test`),
  automationWebhookSecret: (aid) => request('GET', `/api/automations/${id(aid)}/webhook-secret`),
  rotateAutomationWebhookSecret: (aid) => request('POST', `/api/automations/${id(aid)}/webhook-secret`),
  notifications: () => request('GET', '/api/notifications'),
  testNotification: () => request('POST', '/api/notifications/test'),
  links: (cid) => request('GET', `/api/conversations/${id(cid)}/links`),
  // inputs is the room's durable acceptance queue (ADR-0006): the open
  // records waiting or held, plus the owner's recall of one before its
  // claim and the resume of a held one. queueInput takes the turn.send
  // payload plus a client-minted inputId, so a retry is idempotent.
  conversationInputs: (cid) => request('GET', `/api/conversations/${id(cid)}/inputs`),
  queueInput: (cid, body) => request('POST', `/api/conversations/${id(cid)}/inputs`, { body }),
  recallInput: (cid, inputId) => request('POST', `/api/conversations/${id(cid)}/inputs/${id(inputId)}/recall`, { body: {} }),
  resumeInput: (cid, inputId) => request('POST', `/api/conversations/${id(cid)}/inputs/${id(inputId)}/resume`, { body: {} }),
  // execSessions is the room's live agent background work — the roster the
  // tray renders; stopExecSession ends one session's process tree by the
  // id the list answered. stopSide is the owner's cancel of the lead's
  // attached side turn — sidekick or critic — addressed by the exact room
  // id the row named.
  execSessions: (cid) => request('GET', `/api/conversations/${id(cid)}/exec-sessions`),
  stopExecSession: (cid, sid) => request('DELETE', `/api/conversations/${id(cid)}/exec-sessions/${id(sid)}`),
  // stopCommand ends the one command a live turn is running; the turn goes on.
  stopCommand: (cid, callId) => request('POST', `/api/conversations/${id(cid)}/commands/stop`, { body: { callId } }),
  stopSide: (cid, sid) => request('POST', `/api/conversations/${id(cid)}/sides/${id(sid)}/stop`, { body: {} }),
  agentOptions: (cid) => request('GET', `/api/conversations/${id(cid)}/agent-options`),
  // agentOptionsFor reads the agent's own session options before a thread
  // exists — the modes and config it reports for a fresh session. A modelId
  // asks for the list that model offers; an empty one keeps the agent-level URL.
  agentOptionsFor: (aid, modelId) => request('GET', `/api/agents/${id(aid)}/options` + q({ modelId }), { timeout: 2 * 60_000 }),
  setAgentOption: (cid, oid, value) => request('PUT', `/api/conversations/${id(cid)}/agent-options`, { body: { id: oid, value } }),
  approvalRules: (cid) => request('GET', `/api/conversations/${id(cid)}/approval-rules`),
  deleteApprovalRule: (cid, rid) => request('DELETE', `/api/conversations/${id(cid)}/approval-rules/${id(rid)}`),
  upload: (file, signal) => {
    const form = new FormData();
    form.append('file', file, file.name || 'upload');
    return request('POST', '/api/uploads', { body: form, timeout: LONG_TIMEOUT_MS, signal });
  },
  uploadFromFile: (path, place, signal) => request('POST', '/api/uploads' + q(place), { body: { path }, timeout: LONG_TIMEOUT_MS, signal }),
  // transcribe turns a voice recording into text on the speech-to-text role.
  // scope names whose content the audio is — the open thread, or the project
  // a fresh thread will join — so a local-models-only project admits only a
  // local transcriber (ADR-0021).
  transcribe: (audio, signal, scope = {}) => {
    const form = new FormData();
    form.append('audio', audio, 'voice.' + ((audio.type.split(';')[0].split('/')[1]) || 'webm'));
    if (scope.conversationId) form.append('conversationId', scope.conversationId);
    else if (scope.projectId) form.append('projectId', scope.projectId);
    return request('POST', '/api/transcriptions', { body: form, timeout: LONG_TIMEOUT_MS, signal });
  },
  // Offline speech: the install surface behind Settings → Models → Audio.
  // Progress rides the offline.install socket frame; these are the reads
  // and verbs around it.
  offlineStatus: () => request('GET', '/api/media/offline'),
  offlineSTTInstall: (model) => request('POST', '/api/media/offline/stt/install', { body: { model } }),
  offlineSTTCancel: () => request('POST', '/api/media/offline/stt/cancel'),
  offlineSTTRemove: () => request('DELETE', '/api/media/offline/stt'),
  offlineTTSInstall: (voice, consent) => request('POST', '/api/media/offline/tts/install', { body: { voice, consent } }),
  offlineTTSCancel: () => request('POST', '/api/media/offline/tts/cancel'),
  offlineTTSRemove: () => request('DELETE', '/api/media/offline/tts'),
  // Local models: llama.cpp on this computer. Progress rides the llama.update
  // socket frame. A search reaches Hugging Face, which can be slow.
  llama: () => request('GET', '/api/llama'),
  llamaLatest: (refresh) => request('GET', '/api/llama/latest' + q({ refresh: refresh ? 'true' : '' }), { timeout: 60_000 }),
  llamaToolchain: () => request('GET', '/api/llama/toolchain'),
  llamaNeighbours: () => request('GET', '/api/llama/neighbours'),
  llamaLog: () => request('GET', '/api/llama/log'),
  llamaSearch: (params, signal) => request('GET', '/api/llama/catalog' + q(params), { signal, timeout: 60_000 }),
  llamaRepo: (repo, kind, signal) => request('GET', '/api/llama/catalog/repo' + q({ id: repo, kind }), { signal, timeout: 60_000 }),
  // Installing looks the repository up first; the download itself is a job.
  llamaInstallModel: (body) => request('POST', '/api/llama/models', { body, timeout: 60_000 }),
  llamaResumeModel: (mid, use) => request('POST', `/api/llama/models/${id(mid)}/resume` + q({ use: use ? 'true' : '' })),
  // A removal waits for the server to let go of the files.
  llamaRemoveModel: (mid, force) => request('DELETE', `/api/llama/models/${id(mid)}` + q({ force: force ? 'true' : '' }), { timeout: 2 * 60_000 }),
  llamaUnloadModel: (mid) => request('POST', `/api/llama/models/${id(mid)}/unload`, { timeout: 60_000 }),
  // A new context restarts the server with every model on the list.
  llamaModelContext: (mid, context) => request('PATCH', `/api/llama/models/${id(mid)}`, { body: { context }, timeout: 2 * 60_000 }),
  llamaInstallRuntime: (body) => request('POST', '/api/llama/runtime/install', { body }),
  llamaBuildRuntime: (body) => request('POST', '/api/llama/runtime/build', { body }),
  llamaRestart: () => request('POST', '/api/llama/runtime/restart', { timeout: 2 * 60_000 }),
  llamaUseVersion: (vid) => request('POST', `/api/llama/runtime/versions/${id(vid)}/use`, { timeout: 2 * 60_000 }),
  llamaRemoveVersion: (vid) => request('DELETE', `/api/llama/runtime/versions/${id(vid)}`, { timeout: 2 * 60_000 }),
  llamaStopJob: (jid) => request('DELETE', `/api/llama/jobs/${id(jid)}`),
  // Docker machines. An installation and a build are jobs; their progress
  // rides the docker.update socket frame.
  docker: () => request('GET', '/api/docker', { timeout: 60_000 }),
  chooseDocker: (endpoint) => request('PUT', '/api/docker/endpoint', { body: { endpoint }, timeout: 60_000 }),
  dockerHosts: () => request('GET', '/api/docker/hosts'),
  createDockerHost: (body) => request('POST', '/api/docker/hosts', { body }),
  updateDockerHost: (hid, body) => request('PUT', `/api/docker/hosts/${id(hid)}`, { body }),
  deleteDockerHost: (hid, forget) => request('DELETE', `/api/docker/hosts/${id(hid)}` + q({ forget: forget ? 'true' : '' })),
  dockerHostStatus: (hid) => request('GET', `/api/docker/hosts/${id(hid)}/status`, { timeout: 60_000 }),
  setupDocker: (action, acceptTerms) => request('POST', '/api/docker/setup', { body: { action, acceptTerms }, timeout: 60_000 }),
  stopDockerJob: (jid) => request('DELETE', `/api/docker/jobs/${id(jid)}`),
  // Measuring what Docker keeps on disk can take minutes.
  dockerUsage: () => request('GET', '/api/docker/usage', { timeout: LONG_TIMEOUT_MS }),
  dockerRegistries: () => request('GET', '/api/docker/registries', { timeout: 60_000 }),
  signInDockerRegistry: (body) => request('POST', '/api/docker/registries', { body, timeout: 2 * 60_000 }),
  signOutDockerRegistry: (host) => request('DELETE', '/api/docker/registries' + q({ host }), { timeout: 60_000 }),
  dockerTemplates: () => request('GET', '/api/docker/templates'),
  createDockerTemplate: (body) => request('POST', '/api/docker/templates', { body }),
  updateDockerTemplate: (tid, body) => request('PUT', `/api/docker/templates/${id(tid)}`, { body }),
  deleteDockerTemplate: (tid) => request('DELETE', `/api/docker/templates/${id(tid)}`),
  buildDockerTemplate: (tid) => request('POST', `/api/docker/templates/${id(tid)}/build`),
  importDockerTemplate: (name, text) => request('POST', '/api/docker/templates/import', { body: { name, text } }),
  dockerTemplateFile: (tid) => `/api/docker/templates/${id(tid)}/export`,
  dockerContainers: () => request('GET', '/api/docker/containers', { timeout: 60_000 }),
  createDockerContainer: (templateId) => request('POST', '/api/docker/containers', { body: { templateId }, timeout: 60_000 }),
  renameDockerContainer: (cid, name) => request('PATCH', `/api/docker/containers/${id(cid)}`, { body: { name }, timeout: 60_000 }),
  // forget takes a container off the list though its Docker does not answer.
  deleteDockerContainer: (cid, forget) => request('DELETE', `/api/docker/containers/${id(cid)}` + q({ forget: forget ? 'true' : '' }), { timeout: 2 * 60_000 }),
  stopDockerContainer: (cid) => request('POST', `/api/docker/containers/${id(cid)}/stop`, { timeout: 2 * 60_000 }),
  setupDockerContainer: (cid) => request('POST', `/api/docker/containers/${id(cid)}/setup`, { timeout: 2 * 60_000 }),
  dockerContainerFiles: (cid) => `/api/docker/containers/${id(cid)}/files`,
  dockerPorts: (cid) => request('GET', `/api/docker/containers/${id(cid)}/ports`, { timeout: 60_000 }),
  openDockerPort: (cid, port) => request('PUT', `/api/docker/containers/${id(cid)}/ports/${port}`, { timeout: 2 * 60_000 }),
  closeDockerPort: (cid, port) => request('DELETE', `/api/docker/containers/${id(cid)}/ports/${port}`),
  computerStatus: () => request('GET', '/api/computer', { timeout: 30_000 }),
  computerInstall: () => request('POST', '/api/computer/install'),
  computerRemove: () => request('DELETE', '/api/computer'),
  computerPermissions: () => request('POST', '/api/computer/permissions', { timeout: 30_000 }),
  references: (params, signal) => request('GET', `/api/references?${new URLSearchParams(params)}`, { signal, timeout: 20_000 }),
  // view is a thread's kept draft and side pane; no id is the composer of
  // a thread not started yet. keepalive lets a save outlive the page.
  view: (cid) => request('GET', cid ? `/api/conversations/${id(cid)}/view` : '/api/view'),
  saveView: (cid, document, keepalive = false) =>
    request('PUT', cid ? `/api/conversations/${id(cid)}/view` : '/api/view', { body: { document }, keepalive }),
  roots: (params) => request('GET', `/api/roots?${new URLSearchParams(params)}`),
  // terminals is the place's detachable shell sessions for the pane's tab
  // strip — data rows plus the caps that gate "+"; killTerminal ends one
  // for every viewer.
  terminals: (place) => request('GET', '/api/terminal/sessions' + q(place)),
  killTerminal: (place, sid) => request('DELETE', `/api/terminal/sessions/${id(sid)}` + q(place)),
  browser: (cid) => request('GET', `/api/conversations/${id(cid)}/browser`),
  // Starting the browser launches Chrome, which takes a moment.
  startBrowser: (cid, url) => request('POST', `/api/conversations/${id(cid)}/browser`, { body: { url }, timeout: 60_000 }),
  closeBrowser: (cid) => request('DELETE', `/api/conversations/${id(cid)}/browser`),
  // Profiles are { name, settings, running, tabs }; the default one comes first.
  browserProfiles: () => request('GET', '/api/browser/profiles'),
  saveBrowserProfile: (name, settings) => request('PUT', `/api/browser/profiles/${id(name)}`, { body: settings }),
  restartBrowserProfile: (name) => request('POST', `/api/browser/profiles/${id(name)}/restart`),
  deleteBrowserProfile: (name) => request('DELETE', `/api/browser/profiles/${id(name)}`),
  browserImportSources: () => request('GET', '/api/browser/import-sources'),
  // An import copies or reads a whole profile; give it time.
  importBrowserProfile: (body) => request('POST', '/api/browser/imports', { body, timeout: 5 * 60_000 }),
  switchBrowserProfile: (cid, profile) => request('PUT', `/api/conversations/${id(cid)}/browser/profile`, { body: { profile }, timeout: 60_000 }),
  // Tabs of the thread's browser: the active one is the browser's target.
  browserTabIconURL: (cid, tab, icon) => `/api/conversations/${id(cid)}/browser/tabs/${id(tab)}/icon/${id(icon)}`,
  browserTabs: (cid) => request('GET', `/api/conversations/${id(cid)}/browser/tabs`),
  newBrowserTab: (cid, url, reuse, path) => request('POST', `/api/conversations/${id(cid)}/browser/tabs`, { body: { ...(url ? { url } : {}), ...(path ? { path } : {}), ...(reuse ? { reuse: true } : {}) }, timeout: 60_000 }),
  selectBrowserTab: (cid, tab) => request('PUT', `/api/conversations/${id(cid)}/browser/tabs/${id(tab)}/active`),
  closeBrowserTab: (cid, tab) => request('DELETE', `/api/conversations/${id(cid)}/browser/tabs/${id(tab)}`),
  // The P1 control routes: each answers the status read. browserHistory
  // (no Step) is the address bar's visit suggestions — a different route.
  browserHistoryStep: (cid, delta) => request('POST', `/api/conversations/${id(cid)}/browser/history`, { body: { delta } }),
  browserReload: (cid) => request('POST', `/api/conversations/${id(cid)}/browser/reload`),
  browserStop: (cid) => request('POST', `/api/conversations/${id(cid)}/browser/stop`),
  setBrowserZoom: (cid, percent) => request('PUT', `/api/conversations/${id(cid)}/browser/zoom`, { body: { percent } }),
  browserFind: (cid, query, step) => request('POST', `/api/conversations/${id(cid)}/browser/find`, { body: { query, step } }),
  setBrowserDevice: (cid, preset) => request('PUT', `/api/conversations/${id(cid)}/browser/device`, { body: { preset } }),
  // annotateMode arms the native in-page pick listener; it answers the
  // status read with the annotation field included. Arming carries the
  // theme the comment card and hover chip draw in; disarming sends none.
  setBrowserAnnotateMode: (cid, armed, theme) => request('PUT', `/api/conversations/${id(cid)}/browser/annotate/mode`, { body: armed ? { armed, theme } : { armed } }),
  browserInstallOffer: () => request('GET', '/api/browser/install'),
  // The server gives an install 15 minutes.
  browserInstall: (method) => request('POST', '/api/browser/install', { body: { method }, timeout: 16 * 60_000 }),
  pageLogins: (cid) => request('GET', `/api/conversations/${id(cid)}/browser/logins`),
  // The login-offer decision and the picked-login fill — REST twins of
  // the live view's login/autofill frames; each answers the status read.
  browserLoginOffer: (cid, body) => request('POST', `/api/conversations/${id(cid)}/browser/login-offer`, { body }),
  browserAutofill: (cid, lid) => request('POST', `/api/conversations/${id(cid)}/browser/logins/${id(lid)}/autofill`),
  // The certificate trust and sign-in answers — REST twins of the shell's
  // pending prompts; each answers the status read.
  browserCertificate: (cid, host) => request('POST', `/api/conversations/${id(cid)}/browser/certificate`, { body: { host, trust: true } }),
  browserAuth: (cid, body) => request('POST', `/api/conversations/${id(cid)}/browser/auth`, { body }),
  // annotatePage is the live-view element pick. It is deliberately not
  // named `annotate`: the conversation metadata write above already owns
  // that key, and a second `annotate` in this object silently replaced it —
  // rename, pin, project, label and routing then all posted to
  // /browser/annotate and failed with "the thread's browser is not open".
  annotatePage: (cid, body) => request('POST', `/api/conversations/${id(cid)}/browser/annotate`, { body, timeout: 30000 }),
  previewAnnotate: (cid, x, y) => request('POST', `/api/conversations/${id(cid)}/browser/annotate/preview`, { body: { x, y } }),
  clearAnnotate: (cid) => request('POST', `/api/conversations/${id(cid)}/browser/annotate/clear`, { body: {} }),
  browserLogins: (profile) => request('GET', '/api/browser/logins' + q({ profile })),
  // The open page's console, and running the owner's JavaScript in it.
  browserConsole: (cid) => request('GET', `/api/conversations/${id(cid)}/browser/console`),
  browserEval: (cid, expression) => request('POST', `/api/conversations/${id(cid)}/browser/eval`, { body: { expression }, timeout: 30000 }),
  // Pages a profile visited; no profile is the default one.
  browserHistory: (profile, query) => request('GET', '/api/browser/history' + q({ profile, q: query })),
  deleteBrowserLogin: (lid) => request('DELETE', `/api/browser/logins/${id(lid)}`),
  unlink: (cid, key) => request('DELETE', `/api/conversations/${id(cid)}/links` + q({ chat: key })),

  agents: () => request('GET', '/api/agents'),
  agent: (aid) => request('GET', `/api/agents/${id(aid)}`),
  saveAgent: (aid, doc) => request('PUT', `/api/agents/${id(aid)}`, { body: doc }),
  deleteAgent: (aid) => request('DELETE', `/api/agents/${id(aid)}`),
  detectAgents: () => request('GET', '/api/agents/detect'),
  agentCatalog: () => request('GET', '/api/agents/catalog'),
  // Catalog installs run the vendor's own installer on the server's host;
  // POST answers 202 with the install record, DELETE stops or clears it.
  installAgent: (cid) => request('POST', `/api/agents/catalog/${id(cid)}/install`),
  cancelAgentInstall: (cid) => request('DELETE', `/api/agents/catalog/${id(cid)}/install`),
  // A cold agent launch (initialize + session/new) can take minutes — the
  // same budget agentModels gets, so a slow start is not read as a failure.
  probeAgent: (doc) => request('POST', '/api/agents/probe', { body: doc, timeout: LONG_TIMEOUT_MS }),
  importAgents: () => request('POST', '/api/agents/import'),
  // Listing models starts the agent on first use, which can be slow.
  agentStatus: (aid) => request('GET', `/api/agents/${id(aid)}/status`),
  // Signing in may start the agent and wait on a browser or device flow;
  // a signal lets the owner cancel the wait without losing the request.
  authenticateAgent: (aid, methodId, { signal } = {}) => request('POST', `/api/agents/${id(aid)}/authenticate`, { body: { methodId }, timeout: 10 * 60_000, signal }),
  logoutAgent: (aid) => request('POST', `/api/agents/${id(aid)}/logout`, { timeout: 60_000 }),
  restartAgent: (aid) => request('POST', `/api/agents/${id(aid)}/restart`),
  agentModels: (aid) => request('GET', `/api/agents/${id(aid)}/models`, { timeout: 2 * 60_000 }),
  // Both start the agent in a process of their own; a session with a long
  // history takes a while to read.
  agentSessions: (aid, { signal } = {}) => request('GET', `/api/agents/${id(aid)}/sessions`, { timeout: 3 * 60_000, signal }),
  importAgentSession: (aid, sessionId) => request('POST', `/api/agents/${id(aid)}/sessions/import`, { body: { sessionId }, timeout: 6 * 60_000 }),
  // The first update read starts the server's check; later reads poll it.
  agentUpdate: (aid) => request('GET', `/api/agents/${id(aid)}/update`),
  // Asking for the update is accepted (202) and runs on the server's clock.
  updateAgent: (aid) => request('POST', `/api/agents/${id(aid)}/update`),
  // sayHello asks the freshly connected model or agent for its first
  // words (POST /api/hello). The server gives up at 90 s; the client waits
  // 100 s so its own timeout never pre-empts the server's message, and an
  // abort signal cancels the billed call when the wizard step is left.
  sayHello: (body, { signal } = {}) => request('POST', '/api/hello', { body, timeout: 100_000, signal }),
  answerElicitation: (cid, eid, body) => request('POST', `/api/conversations/${id(cid)}/elicitations/${id(eid)}`, { body }),
  approvals: (cid) => request('GET', `/api/conversations/${id(cid)}/approvals`),
  answerApproval: (cid, rid, optionId) => request('POST', `/api/conversations/${id(cid)}/approvals/${id(rid)}`, { body: { optionId } }),

  boss: () => request('GET', '/api/boss'),
  profile: () => request('GET', '/api/profile'),
  personas: () => request('GET', '/api/personas'),
  createPersona: (body) => request('POST', '/api/personas', { body }),
  savePersona: (pid, body) => request('PUT', `/api/personas/${id(pid)}`, { body }),
  deletePersona: (pid) => request('DELETE', `/api/personas/${id(pid)}`),
  resetPersona: (pid) => request('POST', `/api/personas/${id(pid)}/reset`),
  fusions: () => request('GET', '/api/fusions'),
  createFusion: (body) => request('POST', '/api/fusions', { body }),
  saveFusion: (fid, body) => request('PUT', `/api/fusions/${id(fid)}`, { body }),
  deleteFusion: (fid) => request('DELETE', `/api/fusions/${id(fid)}`),
  combos: () => request('GET', '/api/combos'),
  createCombo: (body) => request('POST', '/api/combos', { body }),
  saveCombo: (cid, body) => request('PUT', `/api/combos/${id(cid)}`, { body }),
  deleteCombo: (cid) => request('DELETE', `/api/combos/${id(cid)}`),
  sshTargets: () => request('GET', '/api/ssh-targets'),
  createSSHTarget: (body) => request('POST', '/api/ssh-targets', { body }),
  // saveSSHTarget replaces the whole record: the caller sends the stored
  // document with its edits and its updatedAt, and a stale one answers 409.
  saveSSHTarget: (tid, body) => request('PUT', `/api/ssh-targets/${id(tid)}`, { body }),
  deleteSSHTarget: (tid) => request('DELETE', `/api/ssh-targets/${id(tid)}`),
  // A check dials the machine: the server bounds it, and the answer names
  // the state the row shows. Trust posts the fingerprint the owner saw.
  checkSSHTarget: (tid) => request('POST', `/api/ssh-targets/${id(tid)}/check`, { timeout: LONG_TIMEOUT_MS }),
  trustSSHTarget: (tid, fingerprint) => request('POST', `/api/ssh-targets/${id(tid)}/trust`, { body: { fingerprint }, timeout: LONG_TIMEOUT_MS }),
  saveProfile: (body) => request('PUT', '/api/profile', { body }),
  bossHeartbeat: () => request('POST', '/api/boss/heartbeat'),
  bossEvent: (body) => request('POST', '/api/boss/events', { body }),
  dismissBossDelivery: (delivery) => request('POST', `/api/boss/deliveries/${id(delivery)}/dismiss`),
  watchers: () => request('GET', '/api/boss/watchers'),
  watcherCatalog: () => request('GET', '/api/boss/watchers/catalog'),
  createWatcher: (body) => request('POST', '/api/boss/watchers', { body }),
  updateWatcher: (wid, body) => request('PATCH', `/api/boss/watchers/${id(wid)}`, { body }),
  deleteWatcher: (wid) => request('DELETE', `/api/boss/watchers/${id(wid)}`),
  // A check may take a minute; the request waits for its verdict.
  runWatcher: (wid) => request('POST', `/api/boss/watchers/${id(wid)}/run`, { timeout: 90_000 }),
  settings: () => request('GET', '/api/settings'),
  setSetting: (key, value) => request('PATCH', '/api/settings', { body: { values: { [key]: value } } }),
  // setSettings writes several keys as one change: all land or none do.
  setSettings: (values) => request('PATCH', '/api/settings', { body: { values } }),
  tools: (conversationId) => request('GET', '/api/tools' + q({ conversationId })),
  mcpServers: () => request('GET', '/api/mcp-servers'),
  createMcpServer: (body) => request('POST', '/api/mcp-servers', { body }),
  updateMcpServer: (sid, body) => request('PUT', `/api/mcp-servers/${id(sid)}`, { body }),
  enableMcpServer: (sid, enabled) => request('PATCH', `/api/mcp-servers/${id(sid)}`, { body: { enabled } }),
  deleteMcpServer: (sid) => request('DELETE', `/api/mcp-servers/${id(sid)}`),
  browse: (path, { workspaceFiles = false } = {}) => request('GET', '/api/fs/browse' + q({ path, workspaceFiles: workspaceFiles ? 'true' : undefined })),
  readCodeWorkspace: (path) => request('GET', '/api/fs/code-workspace' + q({ path })),
  writeCodeWorkspace: (body) => request('PUT', '/api/fs/code-workspace', { body }),
  // The Files pane's calls take a container's id to work in it instead of on
  // this computer.
  // list answers one page of a directory for the Files pane: q and hidden
  // are server filters, offset/limit the page (the server caps limit at
  // 1000). A caller checking that a path still lists passes limit 1.
  list: (path, { q: query = '', hidden, offset = 0, limit = 500, signal, container } = {}) =>
    request('GET', '/api/fs/list' + q({ container, path, q: query, hidden: hidden ? 1 : undefined, offset, limit }), { signal }),
  // The file actions. createEntry/renameEntry answer one entry; transfer
  // and delete answer { done, failed } and run long on big trees, so they
  // get the long budget. uploadEntry streams raw bytes through XHR — the
  // fetch wrapper has no upload progress and aborts by timeout, which an
  // upload must not have.
  createEntry: (dir, name, kind, container) => request('POST', '/api/fs/entries' + q({ container }), { body: { dir, name, kind } }),
  renameEntry: (path, name, container) => request('POST', '/api/fs/rename' + q({ container }), { body: { path, name } }),
  // Transfer and delete have no client timeout — a large tree can take
  // longer than any fixed budget; the caller's AbortController behind a
  // Cancel button is the only stop.
  transferEntries: (action, paths, dir, onConflict, { signal, container } = {}) => request('POST', '/api/fs/transfer' + q({ container }),
    { body: { action, paths, dir, onConflict }, signal, timeout: null }),
  deleteEntries: (paths, permanent = false, { signal, container } = {}) => request('POST', '/api/fs/delete' + q({ container }),
    { body: { paths, permanent }, signal, timeout: null }),
  // readText/writeText are the editor's pair: write carries the digest
  // readText answered, and the server refuses with file_changed when the
  // file moved on disk.
  readText: (path, container) => request('GET', '/api/fs/text' + q({ container, path })),
  writeText: (path, text, digest, container) => request('PUT', '/api/fs/text' + q({ container }), { body: { path, text, digest } }),
  uploadEntry: (dir, name, onConflict, file, { onProgress, signal, container } = {}) => new Promise((resolve, reject) => {
    // A signal already aborted — a cancel that landed while a question
    // was open — must not send the file anyway.
    if (signal?.aborted) { reject(new DOMException('The upload was cancelled.', 'AbortError')); return; }
    const xhr = new XMLHttpRequest();
    xhr.open('PUT', '/api/fs/upload' + q({ container, dir, name, onConflict }));
    if (csrfToken) xhr.setRequestHeader('X-CSRF-Token', csrfToken);
    const onAbort = () => xhr.abort();
    signal?.addEventListener('abort', onAbort, { once: true });
    xhr.upload.onprogress = (e) => { if (e.lengthComputable && onProgress) onProgress(e.loaded / e.total); };
    xhr.onload = () => {
      signal?.removeEventListener('abort', onAbort);
      let data = null;
      try { data = xhr.responseText ? JSON.parse(xhr.responseText) : null; } catch { /* not JSON */ }
      if (xhr.status >= 200 && xhr.status < 300) { resolve(data); return; }
      const code = data?.code || (xhr.status === 0 ? 'network' : 'internal');
      const message = data?.detail || data?.message || `Upload failed (${xhr.status})`;
      reject(new ApiError(xhr.status, code, message, !!data?.code));
    };
    xhr.onerror = () => {
      signal?.removeEventListener('abort', onAbort);
      reject(new ApiError(0, 'network', 'Upload failed: the connection dropped.'));
    };
    xhr.onabort = () => {
      signal?.removeEventListener('abort', onAbort);
      reject(new DOMException('The upload was cancelled.', 'AbortError'));
    };
    xhr.send(file);
  }),
  // The working folder's meaning-search consent: the server's stored
  // value only, a missing row reads as off.
  meaningConsent: (path) => request('GET', '/api/fs/meaning-consent' + q({ path })),
  putMeaningConsent: (path, enabled) => request('PUT', '/api/fs/meaning-consent', { body: { path, enabled } }),
  // Source control of a place's folders. Every path is relative to the
  // repository the selected root resolves to, and a mutation answers the
  // fresh status. Pull and push reach a remote; the server gives them two
  // minutes.
  gitRepos: (place) => request('GET', '/api/git' + q(place), { timeout: GIT_TIMEOUT_MS }),
  gitInstallOffer: () => request('GET', '/api/git/install'),
  gitInstall: () => request('POST', '/api/git/install', { timeout: 16 * 60_000 }),
  gitStatus: (place, root) => request('GET', '/api/git/status' + q({ ...place, root }), { timeout: GIT_TIMEOUT_MS }),
  // staged reads a staged record's own sides — HEAD against the index — instead
  // of the working tree's.
  gitDiff: (place, root, path, staged) => request('GET', '/api/git/diff' + q({ ...place, root, path, staged: staged ? 1 : undefined }), { timeout: GIT_TIMEOUT_MS }),
  gitDiffMediaURL: (place, root, path, staged, side) => '/api/git/diff/media' + q({ ...place, root, path, staged: staged ? 1 : undefined, side }),
  gitStage: (place, body) => request('POST', '/api/git/stage' + q(place), { body, timeout: GIT_TIMEOUT_MS }),
  gitUnstage: (place, body) => request('POST', '/api/git/unstage' + q(place), { body, timeout: GIT_TIMEOUT_MS }),
  // untracked:true deletes an untracked file or folder; false restores a
  // tracked path's working-tree change.
  gitDiscard: (place, body) => request('POST', '/api/git/discard' + q(place), { body, timeout: GIT_TIMEOUT_MS }),
  gitCommit: (place, body) => request('POST', '/api/git/commit' + q(place), { body, timeout: GIT_TIMEOUT_MS }),
  gitPull: (place, body) => request('POST', '/api/git/pull' + q(place), { body, timeout: LONG_TIMEOUT_MS }),
  gitPush: (place, body) => request('POST', '/api/git/push' + q(place), { body, timeout: LONG_TIMEOUT_MS }),
  // message asks the utility model for a commit message for the staged
  // changes; it never commits. A dropped connection asks again and joins the call.
  gitMessage: (place, body) => rejoin(() => request('POST', '/api/git/message' + q(place), { body, timeout: LONG_TIMEOUT_MS })),
  // enhance asks the utility model to rewrite one instruction field's
  // draft; the answer is text only — the form's own Save stores it.
  enhance: (body) => request('POST', '/api/enhance', { body, timeout: LONG_TIMEOUT_MS }),

  usage: () => request('GET', '/api/usage'),
  // Telemetry reads (stages 1–2): usage aggregations, the per-call
  // listing, the retained server log, the diagnostic log, and the
  // system snapshot. Params are composed in lib/telemetry.js.
  telemetryUsage: (params) => request('GET', '/api/telemetry/usage' + q(params)),
  telemetryUsageModels: (range, query, offset, limit) => request('GET', '/api/telemetry/usage/models' + q({ range, q: query, offset, limit })),
  telemetryCalls: (params) => request('GET', '/api/telemetry/calls' + q(params)),
  telemetryServerLog: (params) => request('GET', '/api/telemetry/server-log' + q(params)),
  telemetryDiagnostics: (params) => request('GET', '/api/telemetry/diagnostics' + q(params)),
  telemetrySystem: () => request('GET', '/api/telemetry/system'),
  // Leaderboard reads the cached benchmark snapshot; refresh only starts
  // the server-side fetch and answers at once — a repeat joins it, so a
  // short timeout is safe.
  getLeaderboard: (params = {}, signal) => request('GET', '/api/leaderboard' + q(params), { signal }),
  refreshLeaderboard: () => request('POST', '/api/leaderboard/refresh', { timeout: 15_000 }),
  refreshUsage: (kind, subjectId) => request('POST', `/api/usage/${id(kind)}/${id(subjectId)}/refresh`, { timeout: 60_000 }),
  update: () => request('GET', '/api/update'),
  checkUpdate: () => request('POST', '/api/update/check', { timeout: 60_000 }),
  installUpdate: () => request('POST', '/api/update/install'),
  installProgress: () => request('GET', '/api/update/install'),
  desktopUpdate: () => request('GET', '/api/update/desktop'),
  checkDesktopUpdate: () => request('POST', '/api/update/desktop/check', { timeout: 60_000 }),
  installDesktopUpdate: () => request('POST', '/api/update/desktop/install'),
  desktopInstallProgress: () => request('GET', '/api/update/desktop/install'),
};

export function errorText(err) {
  if (err instanceof ApiError) return err.message;
  return err?.message || String(err);
}
