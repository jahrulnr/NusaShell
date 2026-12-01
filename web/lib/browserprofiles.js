// Browser profiles: the form the Settings page edits and the shape the API
// takes. Everything here is pure, so the rules a form follows (what a blank
// line means, which user agent a preset names, how a profile is named) are
// testable without a page.

// User agents a profile can present. "" is the browser's own (headless marker
// removed), so the default preset sends no override at all.
export const UA_PRESETS = [
  { id: 'default', label: 'Browser default (recommended)', value: '' },
  { id: 'win', label: 'Chrome on Windows', value: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36' },
  { id: 'mac', label: 'Chrome on macOS', value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36' },
  { id: 'android', label: 'Chrome on Android phone', value: 'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Mobile Safari/537.36' },
  { id: 'iphone', label: 'Safari on iPhone', value: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.3 Mobile/15E148 Safari/604.1' },
  { id: 'custom', label: 'Custom…', value: null },
];

// Languages offered as suggestions; the field takes any BCP 47 tag.
export const LANGUAGES = ['en-US', 'id-ID', 'en-GB', 'ja-JP', 'zh-CN', 'de-DE', 'fr-FR', 'es-ES', 'pt-BR', 'ar-SA'];

// The same rule the server checks, so a name that passes here is one it takes.
const PROFILE_NAME = /^[a-z0-9][a-z0-9_-]{0,31}$/;
export const validProfileName = (name) => PROFILE_NAME.test(name);

// Browser keys the import knows, and the words a person reads.
const BROWSER_LABELS = {
  chrome: 'Chrome', 'chrome-beta': 'Chrome Beta', chromium: 'Chromium', brave: 'Brave',
  edge: 'Edge', vivaldi: 'Vivaldi', opera: 'Opera', firefox: 'Firefox', custom: 'a folder',
};
export const browserLabel = (key) => BROWSER_LABELS[key] || key || 'a folder';

// emptyHeader is a new header row: a request header set to nothing yet.
export const emptyHeader = () => ({ on: true, where: 'request', action: 'set', name: '', value: '', pattern: '' });

// settingsToForm turns a stored profile's settings into the form's values.
export function settingsToForm(s = {}) {
  const ua = s.userAgent || '';
  const preset = ua === '' ? 'default' : (UA_PRESETS.find((p) => p.value === ua)?.id || 'custom');
  return {
    userAgentPreset: preset,
    userAgent: preset === 'custom' ? ua : '',
    locale: s.locale || '',
    timezone: s.timezone || '',
    headers: (s.headers || []).map((h) => ({
      on: !h.disabled, where: h.response ? 'response' : 'request', action: h.op,
      name: h.name || '', value: h.value || '', pattern: h.pattern || '',
    })),
    exec: s.exec || '',
    window: !!s.window,
    proxy: s.proxy || '',
    extensions: (s.extensions || []).join('\n'),
    args: (s.args || []).join('\n'),
  };
}

// formToSettings turns the form's values into the settings the API takes:
// trimmed, blank lines dropped, header rows without a name dropped, and empty
// fields left out. The import record (source) is never part of it.
export function formToSettings(f) {
  const lines = (text) => text.split('\n').map((x) => x.trim()).filter(Boolean);
  const userAgent = f.userAgentPreset === 'custom'
    ? f.userAgent.trim()
    : (UA_PRESETS.find((p) => p.id === f.userAgentPreset)?.value || '');
  const headers = f.headers
    .filter((h) => h.name.trim())
    .map((h) => {
      const rule = { op: h.action, name: h.name.trim() };
      if (h.action !== 'remove' && h.value !== '') rule.value = h.value;
      if (h.where === 'response') rule.response = true;
      if (h.pattern.trim()) rule.pattern = h.pattern.trim();
      if (!h.on) rule.disabled = true;
      return rule;
    });
  const out = {
    exec: f.exec.trim(),
    window: f.window || undefined,
    userAgent,
    locale: f.locale.trim(),
    timezone: f.timezone.trim(),
    proxy: f.proxy.trim(),
    extensions: lines(f.extensions),
    args: lines(f.args),
    headers,
  };
  for (const k of Object.keys(out)) {
    const v = out[k];
    if (v === undefined || v === '' || (Array.isArray(v) && !v.length)) delete out[k];
  }
  return out;
}

// slugProfileName suggests a profile name for an import: the browser and the
// profile's name ("Brave — Work (a@b.c)" → "brave-work"), lowercase, with
// "-2", "-3", … when taken, and never over 32 characters.
export function slugProfileName(browser, label = '', existing = []) {
  const person = (label.split(' — ')[1] || '').replace(/\s*\(.*$/, '');
  const head = browser && browser !== 'custom' ? browser : 'imported';
  const base = `${head}-${person}`.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 32).replace(/-+$/, '') || 'imported';
  if (!existing.includes(base)) return base;
  for (let n = 2; ; n++) {
    const suffix = `-${n}`;
    const candidate = base.slice(0, 32 - suffix.length).replace(/-+$/, '') + suffix;
    if (!existing.includes(candidate)) return candidate;
  }
}

// sourceLine says where a profile's data came from, for its row.
export function sourceLine(source) {
  if (!source) return '';
  const when = source.importedAt
    ? new Date(source.importedAt).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
    : '';
  const from = source.kind === 'firefox'
    ? 'Cookies from Firefox'
    : `From ${browserLabel(source.browser)}${source.profile ? ' · ' + source.profile : ''}`;
  return [from, when && `imported ${when}`].filter(Boolean).join(' · ');
}

// bytesText words a copied size.
export function bytesText(n) {
  if (!n) return '0 KB';
  if (n >= 1 << 30) return (n / (1 << 30)).toFixed(1) + ' GB';
  if (n >= 1 << 20) return Math.round(n / (1 << 20)) + ' MB';
  return Math.max(1, Math.round(n / 1024)) + ' KB';
}
