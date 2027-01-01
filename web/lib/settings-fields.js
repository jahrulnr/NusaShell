// FIELDS is the settings document as the General page edits it: which leaf
// sits on which tab, in which group, with the unit and bounds its control
// reads. The labels and descs are the owner's copy — they change here, not
// in a component. AUTO_CONTINUE_LIMIT is the shared sentence the
// interruption card quotes too.
import { AUTO_CONTINUE_LIMIT } from './disclosures.js';

export const FIELDS = [
  { tab: 'conversation', group: 'Turns', note: 'Applies to the next turn.', items: [
    { key: 'conversation.max_turn_steps', label: 'Max steps per turn', desc: 'Model calls one turn may make before it stops.', type: 'int', unit: 'steps', min: 1, step: 1 },
    { key: 'conversation.slow_down', label: 'Slow down', desc: 'Pause before each model call, for a provider with a tight rate limit. 0 is off. Running turns follow it too.', type: 'duration', unit: 's', min: 0, max: 60 },
    { key: 'conversation.auto_continue', label: 'Auto continue interrupted turns', desc: `${AUTO_CONTINUE_LIMIT} Off by default. Each room can override it from its interruption card.`, type: 'bool' },
  ] },
  { tab: 'conversation', group: 'Context', note: 'Applies to the next turn.', items: [
    { key: 'conversation.compact_budget_pct', label: 'Auto-compact threshold', desc: 'How full the context window gets before older messages are summarized.', type: 'int', unit: '%', min: 1, max: 100 },
    { key: 'conversation.compact_keep_tail', label: 'Messages kept on compaction', desc: 'The most recent messages stay word for word.', type: 'int', unit: 'messages', min: 1 },
    { key: 'conversation.prompt_cache_ttl', label: 'Prompt cache', desc: 'How long a provider that supports it keeps your context cached.', type: 'select', options: [
      { value: '', text: 'Off' },
      { value: '5m', text: '5 minutes' },
      { value: '1h', text: '1 hour' },
    ] },
    { key: 'conversation.idle_compact', label: 'Compact idle threads before the cache expires', desc: 'On by default. A provider thread with a large context that goes quiet is compacted shortly before its prompt cache expires, so your next message does not pay to cache the whole history again. A thread you never return to still pays for that one compaction.', type: 'onoff' },
    { key: 'conversation.cache_keep_alive', label: 'Keep the cache warm during background work', desc: 'On by default. While a provider thread waits for its own background command or sidekick, a small request now and then keeps its prompt cache from expiring, so the result does not cost the whole history again. It stops when it would cost more than it saves.', type: 'onoff' },
  ] },
  { tab: 'conversation', group: 'Agents', items: [
    { key: 'agents.idle_timeout', label: 'Stop idle agents after', desc: 'An agent that runs no turn for this long stops. The next message starts it again. Agents set to start with the server stay.', type: 'duration', unit: 'm', min: 1 },
  ] },
  { tab: 'conversation', group: 'Advanced', advanced: true, note: 'Applies to the next turn.', items: [
    { key: 'conversation.mailbox_cap', label: 'Room queue size', desc: 'Messages and jobs that may wait in one thread.', type: 'int', unit: 'jobs', min: 1 },
    { key: 'conversation.idle_compact_lead', label: 'Idle compaction lead', desc: 'How long before the cache expires it starts.', type: 'duration', unit: 's', min: 30, step: 10 },
    { key: 'conversation.idle_compact_min_tokens', label: 'Idle compaction minimum', desc: 'Smaller contexts are left alone.', type: 'int', unit: 'tokens', min: 1, step: 1000 },
  ] },
  { tab: 'server', group: 'Server', note: 'Applies after restart. For LAN access, listen on a LAN interface and add its IP to Allowed host names.', items: [
    { key: 'server.port', label: 'Port', desc: 'Port for the web UI and API.', type: 'int' },
    { key: 'server.bind', label: 'Listen address', desc: 'IP to bind. Use 127.0.0.1 for this device, or the server\'s LAN IP (0.0.0.0 listens on all IPv4 interfaces).', type: 'text' },
    { key: 'server.hosts', label: 'Allowed host names', desc: 'Accepted browser host names or IPs, comma-separated without ports. Does not open a listener.', type: 'list' },
    { key: 'server.auth', label: 'Ask for a login', desc: 'Without one, every program on this computer can use NusaShell, and so can a container with internet under Docker Desktop.', type: 'select', options: [
      { value: 'auto', text: 'When others can reach it' },
      { value: 'on', text: 'Always' },
      { value: 'off', text: 'Never' },
    ] },
    { key: 'server.public_url', label: 'Public URL', desc: 'The URL the outside world opens this server at (a reverse proxy\'s address). Does not open a listener; serve --open prefers it.', type: 'text' },
  ] },
  { tab: 'server', group: 'Advanced', advanced: true, note: 'Applies after restart.', items: [
    { key: 'service.header_timeout', label: 'First-byte timeout', desc: 'How long to wait for a provider to start answering.', type: 'duration', unit: 's', min: 1, step: 10 },
    { key: 'service.idle_timeout', label: 'Stream idle timeout', desc: 'Longest silence allowed while a reply streams.', type: 'duration', unit: 's', min: 1, step: 10 },
    { key: 'log.max_lines', label: 'Lines per log file', type: 'int', unit: 'lines', min: 1, max: 2000, step: 100 },
    { key: 'log.max_files', label: 'Log files kept', type: 'int', unit: 'files', min: 1, max: 9 },
  ] },
];

// NOTIFY_LABELS is the owner-facing name and one-line truth of each
// notification category the server lists. A category missing here still
// renders — named by categoryLabel, without a description — so a newer
// server never loses a row; 'test' is the probe the Test button sends and
// never a row.
export const NOTIFY_LABELS = {
  reply_ready: ['Reply ready', 'A thread finished its turn.'],
  approval: ['Approval needed', 'An agent asks for permission to go on.'],
  turn_failed: ['Turn failed', 'A turn stopped with an error.'],
  automation: ['Automation finished', 'A scheduled or webhook run ended.'],
  update: ['Update available', 'A new NusaShell version is ready.'],
  boss_report: ['NusaBoss report', 'NusaBoss has something to tell you.'],
  boss_urgent: ['Urgent from NusaBoss', 'Something needs you now, such as a full disk or a crash.'],
  contact_request: ['New contact', 'Someone new wrote on WhatsApp or Telegram.'],
};
