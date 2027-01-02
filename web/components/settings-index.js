// The settings search index: every page, and every setting on it, with where
// it lives. Settings that come from a shared list (General, Models,
// notifications) are read from that list. The rest are named here by the text
// their page shows, because that text is also how a result finds its row
// (lib/settings-target.js); tests/settings-index.test.mjs fails when a page
// no longer shows a label named here.
import { FIELDS, NOTIFY_LABELS } from '../lib/settings-fields.js';
import { searchItems } from '../lib/search.js';
import { ROLES } from './models.js';

const GENERAL_TABS = { general: 'Account & appearance', notifications: 'Notifications', conversation: 'Conversation', server: 'Server' };
const MODEL_TABS = { text: 'Text', image: 'Image', video: 'Video', audio: 'Audio' };

// PAGE_WORDS are what people type for a page whose name does not say it.
const PAGE_WORDS = {
  providers: 'api key endpoint base url openrouter openai anthropic gemini ollama connect',
  models: 'default model voice embedding',
  llama: 'local offline gguf hugging face ollama gpu vulkan cuda download model llm',
  combos: 'fallback backup failover round robin random rate limit quota model',
  fusions: 'pair lead sidekick',
  tools: 'mcp server browser chrome',
  web: 'search engine internet brave',
  memory: 'remember recall',
  plugins: 'install marketplace extension email home assistant',
  hooks: 'hook lifecycle command script guard block prompt tool stop submit run',
  computer: 'mouse keyboard screen optimus desktop control',
  ssh: 'remote server host dial connect',
  docker: 'container sandbox isolated image dockerfile rootless podman',
  channels: 'whatsapp telegram bot qr pair phone',
  contacts: 'people groups policies policy rules guest trusted allow block whatsapp telegram',
  automations: 'schedule cron webhook recurring',
  profile: 'about me soul user',
  personas: 'instructions role assistant character',
  boss: 'heartbeat watcher monitor incident',
  backup: 'export import archive move',
  about: 'version update upgrade release',
};

// SETTINGS name what each page shows. words are extra search words; tab names
// the page's tab when it has one; href is where the setting is. wholeTab marks
// an entry that is the tab itself, so opening it looks for no row.
const SETTINGS = [
  { page: 'general', tab: 'general', href: '#/settings/general', items: [
    { title: 'Password', words: 'login owner security' },
    { title: 'Theme', words: 'dark mode light appearance color' },
    { title: 'Interface font', words: 'typeface text' },
    { title: 'Delete all threads', words: 'remove erase clear data reset' },
  ] },
  { page: 'general', tab: 'notifications', href: '#/settings/notifications', items: [
    { title: 'Desktop notifications', words: 'alert sound mute' },
    { title: 'Sidekick turns', words: 'notification' },
  ] },
  { page: 'providers', tab: 'OAuth', href: '#/settings/oauth', items: [{ title: 'OAuth', wholeTab: true, words: 'sign in account chatgpt plan subscription' }] },
  { page: 'providers', tab: 'ACP agents', href: '#/settings/agents', items: [{ title: 'ACP agents', wholeTab: true, words: 'claude codex gemini cli agent import sessions' }] },
  ...[['embedding', 'Embedding', 'meaning vector'], ['rerank', 'Rerank', 'relevance order'], ['decision', 'Decision', 'guard judge'],
    ['tts', 'Text to speech', 'voice read aloud kokoro'], ['stt', 'Speech to text', 'voice transcribe'], ['llm', 'Chat', 'llm text']]
    .map(([id, title, words]) => ({ page: 'llama', tab: title, href: '#/settings/llama/' + id, items: [{ title, wholeTab: true, words: 'local model ' + words }] })),
  { page: 'llama', tab: 'Runtime', href: '#/settings/llama/runtime', items: [
    { title: 'Version', words: 'llama.cpp update install release rollback' },
    { title: 'Build from git', words: 'source compile branch commit' },
    { title: 'Run local models', words: 'llama-server off stop' },
    { title: 'Unload a model when unused for', words: 'idle memory ram vram sleep' },
    { title: 'Models in memory at once', words: 'ram vram limit' },
  ] },
  { page: 'tools', tab: 'MCP servers', href: '#/settings/tools', items: [{ title: 'MCP servers', wholeTab: true, words: 'add tool server connector' }] },
  { page: 'tools', tab: 'Browser', href: '#/settings/browser', items: [
    { title: 'Browser', words: 'chrome chromium path' },
    { title: 'Show pages the agent starts', words: 'local page open automatically agent' },
    { title: 'Browser profiles', words: 'cookies identity proxy user agent' },
    { title: 'Browser logins', words: 'password vault saved' },
  ] },
  { page: 'tools', tab: 'Tool catalog', href: '#/settings/catalog', items: [{ title: 'Tool catalog', wholeTab: true, words: 'functions list permission' }] },
  { page: 'web', href: '#/settings/web', items: [
    { title: 'Let threads use the web', words: 'internet off' },
    { title: 'Where searches run', words: 'provider metasearch' },
    { title: 'Sources', words: 'api key brave serper tavily github youtube pixabay pexels' },
    { title: 'Results per search', words: 'limit' },
    { title: 'Timeout per source', words: 'limit seconds' },
    { title: 'Page text kept by a fetch', words: 'limit bytes size' },
    { title: 'Largest download', words: 'limit bytes size', advanced: true },
    { title: 'User agent', advanced: true },
    { title: 'Try it', words: 'test search' },
  ] },
  { page: 'memory', tab: 'Settings', href: '#/settings/memory/settings', items: [
    { title: 'Use memory', words: 'off disable' },
    { title: 'Suggest memories after compaction', words: 'consolidation' },
    { title: 'Rerank memory search' },
    { title: 'Reset memory', words: 'delete clear forget' },
  ] },
  { page: 'skills', tab: 'Settings', href: '#/settings/skills/settings', items: [
    { title: 'Learned skills', words: 'reset delete folder path library' },
  ] },
  { page: 'plugins', href: '#/settings/plugins', items: [
    { title: 'More plugins', words: 'marketplace anthropic' },
    { title: 'Install from a link or folder', words: 'git url path' },
  ] },
  { page: 'hooks', href: '#/settings/hooks', items: [
    { title: 'Run hooks', words: 'disable off turn all' },
    { title: 'Add hook', words: 'command matcher event timeout' },
  ] },
  { page: 'computer', href: '#/settings/computer', items: [
    { title: 'Control this computer', words: 'mouse keyboard screen allow' },
    { title: 'Pace', words: 'speed fast natural' },
    { title: 'Pointer ring', words: 'cursor overlay' },
  ] },
  { page: 'ssh', href: '#/settings/ssh', items: [
    { title: 'SSH machines', words: 'remote host server add check trust key fingerprint' },
    { title: 'Add machine', words: 'host port user key file folder known hosts' },
  ] },
  { page: 'docker', href: '#/settings/docker', items: [
    { title: 'Install Docker', words: 'rootless desktop engine setup guide' },
    { title: 'Which Docker', words: 'socket endpoint context host' },
    { title: 'Other hosts', words: 'remote server ssh tcp tls certificates address add host' },
    { title: 'Templates', words: 'dockerfile image build export import starter' },
    { title: 'Containers', words: 'stop delete ports download files' },
    { title: 'Registries', words: 'private image sign in token hub' },
  ] },
  { page: 'channels', href: '#/settings/channels', items: [
    { title: 'Chat folders', words: 'workspace path' },
    { title: 'WhatsApp', words: 'pair qr phone link' },
    { title: 'Telegram', words: 'bot token' },
    { title: 'Read-only archive', words: 'never answer keep messages' },
    { title: 'Answer in groups', words: 'mention policy' },
    { title: 'When a message arrives mid-turn', words: 'queue steer' },
    { title: 'What goes back to the chat', words: 'reply progress final' },
    { title: 'Show “typing…” while working', words: 'indicator' },
    { title: 'Send read receipts', words: 'blue ticks seen' },
    { title: 'Gap between two messages to one chat', words: 'delay seconds rate' },
    { title: 'Messages waiting per chat', words: 'queue limit' },
    { title: 'Keep messages for search', words: 'retention days history' },
  ] },
  { page: 'contacts', href: '#/settings/contacts', items: [
    { title: 'Strangers’ direct messages:', label: 'Strangers’ direct messages', words: 'unknown refuse allow' },
  ] },
  { page: 'profile', href: '#/settings/profile', items: [
    { title: 'Your assistant', words: 'soul.md tone voice language character' },
    { title: 'You', words: 'user.md name who' },
    { title: 'Learned about you', words: 'memory notes style' },
  ] },
  { page: 'boss', href: '#/settings/boss', items: [
    { title: 'Folder', label: 'NusaBoss folder', words: 'workspace path' },
    { title: 'Heartbeat', words: 'check interval schedule' },
    { title: 'Watching', words: 'disk crash journal failing turns' },
    { title: 'Watchers', words: 'port url health monitor' },
    { title: 'Reports', words: 'delivery notify' },
  ] },
  { page: 'pet', href: '#/settings/pet', items: [{ title: 'Show the pet' }] },
  { page: 'backup', href: '#/settings/backup', items: [
    { title: 'Create a backup', words: 'export save archive' },
    { title: 'Import & restart', words: 'restore backup' },
    { title: 'Import a chat', words: 'thread json export' },
  ] },
  { page: 'about', href: '#/settings/about', items: [{ title: 'Version', words: 'update latest release' }] },
];

// Built on first use: models.js and settings.js import each other, so its
// list is not ready while this module loads.
let settings = null;
function allSettings() {
  if (settings) return settings;
  settings = [
    ...SETTINGS.flatMap((g) => g.items.map((x) => ({
      ...x, page: g.page, tab: g.page === 'general' ? GENERAL_TABS[g.tab] : g.tab, href: g.href,
    }))),
    ...FIELDS.flatMap((g) => g.items.map((f) => ({
      title: f.label, desc: f.desc, words: g.group, advanced: !!g.advanced,
      page: 'general', tab: GENERAL_TABS[g.tab], href: '#/settings/' + g.tab,
    }))),
    ...Object.values(NOTIFY_LABELS).map(([title, desc]) => ({
      title, desc, words: 'notification', page: 'general', tab: GENERAL_TABS.notifications, href: '#/settings/notifications',
    })),
    ...ROLES.map((r) => ({
      title: r.title, desc: r.desc, words: 'model', page: 'models', tab: MODEL_TABS[r.tab],
      href: '#/settings/models' + (r.tab === 'text' ? '' : '/' + r.tab),
    })),
  ];
  return settings;
}

const textOf = (x) => [x.label || x.title, x.words, x.desc].filter(Boolean).join(' ');

// searchSettings answers the pages and settings a query finds, best first:
// page names, then settings whose own name matches, then the rest. pages are
// the nav's entries, so a page this server or shell does not have is never
// found, nor is a setting on it. A setting answers with `target`, what
// openSetting needs to find its row.
export function searchSettings(query, pages) {
  if (!query.trim()) return [];
  const byId = new Map(pages.map((p) => [p.id, p]));
  const pageRows = pages.map((p) => ({
    kind: 'page', key: 'page:' + p.id, title: p.label, icon: p.icon, href: '#/settings/' + p.id, target: null,
    words: PAGE_WORDS[p.id] || '', desc: p.desc,
  }));
  const settingRows = allSettings().filter((x) => byId.has(x.page)).map((x) => ({
    kind: 'setting', key: x.href + ':' + x.title, title: x.label || x.title, icon: byId.get(x.page).icon,
    where: byId.get(x.page).label + (x.tab ? ' › ' + x.tab : ''),
    href: x.href, target: x.wholeTab ? null : { text: x.title, advanced: !!x.advanced }, words: x.words, desc: x.desc,
  }));
  const find = (rows, text) => searchItems(rows, query, { text });
  const byName = (x) => x.title;
  const seen = new Set();
  return [...find(pageRows, byName), ...find(settingRows, byName), ...find(pageRows, textOf), ...find(settingRows, textOf)]
    .filter((x) => !seen.has(x.key) && seen.add(x.key));
}

// listedLabels is what the drift test checks against each page's source.
export const listedLabels = SETTINGS.flatMap((g) => g.items.map((x) => ({ page: g.page, text: x.title })));
