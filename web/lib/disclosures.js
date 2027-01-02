// Shared consequence copy for the surfaces docs/risk-surfaces.md inventories.
// One export per sentence: every component that shows it imports from here, so
// the chat card, the contact pickers, and the Models roles can never drift
// into two versions of the same warning.

// What an ACP agent serving contacts costs the owner (ADR-0015 §2): the agent
// runs its own tools, NusaShell sees only the permission requests it reports,
// and a non-owner contact's turn needs the harness's always-ask mode. The
// risk half stands alone as a warn line; the detail half sits in a disclosure.
export const ACP_CONTACT_RISK = 'ACP agents run their own tools and can act without asking; NusaShell cannot control what they do not report.';
export const ACP_CONTACT_DETAIL = 'For contacts other than the owner, NusaShell requires always-ask mode and answers reported requests using the contact\'s access policy. This can be slower. If the harness has no always-ask mode, a non-owner contact\'s turn fails with agent_always_ask_unavailable.';
export const ACP_CONTACT_NOTICE = `${ACP_CONTACT_RISK} ${ACP_CONTACT_DETAIL}`;

// What stops when a Models role is left unassigned, keyed by role id. The
// RoleCard renders the entry under its picker. threads and chat have no
// entry: their empty value is an automatic pick, not off.
export const ROLE_OFF = {
  utility: 'Off: no automatic thread titles, commit drafts, or memory suggestions, and Enhance does not work.',
  guard: 'Off: every guarded request is denied.',
  embedding: 'Off: memory and thread search match words only.',
  rerank: 'Off: memory results stay in search order.',
  vision: 'Off: models that cannot see get no description of an image or video.',
  image: 'Off: threads cannot use the image tool.',
  video: 'Off: threads cannot use the video tool.',
  speech: 'Off: NusaShell cannot read text aloud.',
  transcription: 'Off: no voice input, and no transcripts of audio or video files.',
  music: 'Off: the music tool and the music studio are unavailable.',
};

// What an access policy's grants reach, keyed by tool category
// (server: infrastructure/domain/valueobject/accesspolicy.go AccessCategory).
// The policy detail renders one row per grant, present or absent. GRANT_INERT
// is a grant held but not yet usable: browser needs the network grant beside
// it, and owner memory its scope (Validate refuses owner scope on any other
// id). Every other grant, exec included, works as soon as it is held.
export const GRANT_EFFECT = {
  read_workspace: 'read_file, read_media, search, workspace, and project_context work only inside the granted folders.',
  write_workspace: 'write_file and apply_patch may change files inside the granted folders.',
  exec: 'exec, exec_session, write_stdin, and stop_session run in the room\'s folder as you, with no sandbox: anything your account can read, change, or send, a command can too.',
  network_egress: 'web_search, web_fetch, web_search_media, web_search_products, web_search_places, and web_answer reach the internet, and an external MCP server may attach over a remote transport.',
  send_files: 'A reply on a chat channel may carry a file.',
  browser: 'The browser tools. The owner policy drives your own browser. On any other policy each chat gets a separate browser that keeps its own cookies and logins and opens public sites only; a group shares one. An ACP agent can use it only if it tells NusaShell which tool it asks to run; otherwise its browser calls are refused.',
  memory: 'The memory tools — only when the policy also holds the owner memory scope.',
};

export const GRANT_ABSENT = {
  read_workspace: 'No file or search tool works.',
  write_workspace: 'Nothing in the workspace can be changed or deleted.',
  exec: 'exec, exec_session, write_stdin, and stop_session refuse, and an agent’s Execute permission request is rejected.',
  network_egress: 'No web search of any kind, no page fetch, and no external MCP server attaches.',
  send_files: 'Replies stay text; a file the turn produced is not sent.',
  browser: 'The browser MCP server never attaches.',
  memory: 'The memory tools refuse.',
};

export const GRANT_INERT = {
  browser: 'Granted, and inert: the browser also needs the Network grant.',
  memory: 'Granted, and inert: only the owner policy holds the owner memory scope, so no owner memory is read.',
};

// Advice, never a condition: the exec grant works with the guard off. Shown
// beside a held exec grant while any guard checkpoint is off.
export const EXEC_GUARD_ADVICE = 'Recommended: turn on all three guard checks, so a model judges the request, each command, and the reply.';

export const GRANT_MCP_RULE = 'A bundled server attaches only for memory with owner memory, or browser with the Browser and Network grants; every other bundled server is never handed to a contact, and an external one only over a remote transport with network granted.';

export const GRANT_NO_PROMISE = 'A grant says what a contact may reach; it does not sandbox what it reaches.';

// The profiles page and the policy Browser grant row share this sentence.
export const BROWSER_IDENTITY = 'A profile is your own signed-in identity: its cookies and logins persist across restarts, and a click, a form fill, a saved login, or a script in it acts as you on every site that profile is signed into.';

// What one auto-continue attempt buys a cut provider turn — the sentence the
// interruption card and the conversation.auto_continue setting share (#139).
// There is no window any more: the harness being dead is exactly when it
// could not have run, so downtime is not staleness — the crash-loop budget
// is the bound, and it stays server-side.
export const AUTO_CONTINUE_LIMIT = 'One automatic try after a restart, crash, or network cut — provider rooms only, however long the harness was down.';

// What an off guard checkpoint costs (ticket #160). Rendered under the three
// checkpoints whenever none of them is on: the turn proceeds and nothing
// reads that content. The runtime-split matrix and the configuration-change
// record are #126's.
export const GUARD_OFF = 'With no guard checkpoint on, NusaShell does not read the message, the tool call, or the reply for judgment — the turn proceeds without the guard.';

export const GUARD_OFF_GRANTS = 'The policy’s grants still decide which tools, folders, projects, MCP servers, and runtimes the contact may reach.';

// What stays and what is lost, split by runtime, at the moment a draft turns
// the last checkpoint off (ticket #126; ADR-0015 §2). Rendered as a pair
// before save — what the policy still decides on each runtime, and what
// nothing judges any more. Neither row promises protection the runtime does
// not give, and neither restates the guard's own prompt.
export const GUARD_MATRIX_PROVIDER = 'Provider runtimes: the policy still decides every tool call — NusaShell runs them itself.';

export const GUARD_MATRIX_ACP = 'ACP agents: calls on NusaShell’s own MCP servers are always checked. For the agent’s other tools, only the permission requests it reports are decided, and the policy answers them; an action the agent never reports is judged by nothing.';

// What a project's Local models only switch covers and what it cannot see
// (ADR-0021, ticket #394). The project form renders the hint under the
// toggle; the second line appears only while the switch is on, and the warn
// line only when the install has no local text model to bind.
export const LOCAL_MODELS_HINT = 'Model calls for this project’s threads, files, tickets, and automations stay on this computer. Cloud models and agents are not available in it.';

export const LOCAL_MODELS_SIDES = 'Commands, web tools, the browser, MCP servers, and chat channels can still send data out. What was sent before is not recalled.';

export const LOCAL_MODELS_NO_LOCAL = 'No local model is set up yet. Add one in Settings → Providers, for example Ollama.';

// What a picker row says for a model a local-models-only project cannot
// use, keyed by the wire's `away` verdict.
export const AWAY_REASON = {
  cloud_provider: 'Runs in the cloud',
  forwards: 'Passes requests on',
  cloud_model: 'Cloud model',
  agent: 'Agent',
  // A thread on an SSH machine: agents only ever run on this computer.
  ssh: 'Runs on this computer only',
  // The move back to this computer rides the next message; until then the
  // stored thread is still on its machine and refuses an agent.
  ssh_move: 'Send a message on this computer first',
  // A combo none of whose models can run: all are gone, or none is local.
  combo_empty: 'No model left in it',
  combo_cloud: 'No local model in it',
};

// The composer's refusal line for a fresh thread: an existing room reads
// the server's `localModels.refused`, but a thread that does not exist yet
// has no room to ask — the same static-rule sentences, composed from the
// picker's `away` verdicts (forwards never appears there: it needs the
// server's probe).
export const LOCAL_MODELS_REFUSED_AGENT = 'This project uses local models only. NusaShell cannot see where an agent sends content, so agents are not available here. Pick a local model, or turn the switch off in the project settings.';

export const localModelsRefusedText = (away, providerID, modelID) => {
  if (away === 'agent') return LOCAL_MODELS_REFUSED_AGENT;
  const pair = providerID + '/' + modelID;
  if (away === 'forwards') return `This project uses local models only, and ${pair} is passed on to another server. Pick a local model, or turn the switch off in the project settings.`;
  return `This project uses local models only, and ${pair} runs outside this machine. Pick a local model, or turn the switch off in the project settings.`;
};

// What turning a plugin on lets its MCP servers do, shown in the setup
// dialog's review step before the owner confirms (ticket #398). The first
// sentence covers stdio servers — local programs running with the account's
// rights; the second covers remote ones — the addresses the runtime will
// connect to and send tool-call content to.
export const PLUGIN_MCP_PROGRAMS = "This plugin runs these programs on this computer, with your account's permissions:";

export const PLUGIN_MCP_ADDRESSES = 'NusaShell will connect to these addresses and send them what a thread asks for:';

// What a registry's scan is worth, shown beside its result before an install.
export const PLUGIN_SCAN = 'Anyone can publish on ClawHub. Its scan helps, but it can miss things, so install what you trust.';

// What allowing a plugin's hooks means, shown in the plugin's Hooks section
// before Allow hooks (ADR-0023 §9, ticket #510). The allow is given for the
// files the owner read: the answer is kept as the package's content digest,
// so an update that changes them turns the hooks off until the owner reads
// the commands again.
export const PLUGIN_HOOKS = "This plugin wants to run these commands during every thread's turn. They run as you, with no sandbox.";
