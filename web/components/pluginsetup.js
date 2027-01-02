// The one setup dialog every plugin install and enable passes through
// (ticket #398): install when the plugin is not installed yet, settings when
// required config is missing, review when the plugin has programs or
// addresses to show, then connecting until the runtime reports. Steps come
// from server state, never local guesses — closing at any point leaves the
// plugin installed and off, and reopening resumes where the state says.
// A builtin plugin whose manifest pins a program (ticket #399) adds three
// things to the settings step: the download's progress line, presets for
// known mail domains, and a Check and continue button that proves the
// settings against the real program before they are stored.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { toast } from '../lib/store.js';
import { useFreshness } from '../lib/freshness.js';
import { newThreadIn } from '../lib/chat.js';
import { pollMCPRuntime } from '../lib/mcpruntime.js';
import { PLUGIN_MCP_PROGRAMS, PLUGIN_MCP_ADDRESSES, PLUGIN_SCAN } from '../lib/disclosures.js';
import { cx, Button, Dialog, ErrorBlock, ExternalLink, Spinner, TextInput, Toggle } from './ui.js';
import { PluginAccounts } from './pluginaccounts.js';
import { CatalogLimit, CatalogNotes, scanWords } from './plugincatalog.js';
import { ToolPrompt, missingPrograms } from './plugintool.js';

const arr = (x) => Array.isArray(x) ? x : [];
export const LONG_COPY = 'Downloading… this can take a minute.';

// pluginConfigMissing is the server's verdict: a required key with no value
// or default. pluginHasReview is whether the plugin declares programs or
// addresses the owner should see before turning it on. pluginNeedsDialog is
// what the toggle checks — something to ask or something to show.
export const pluginConfigMissing = (p) => arr(p?.config).some((r) => r.missing);

const reviewParts = (p) => {
  const servers = arr(p?.components?.mcpServers);
  return {
    programs: servers.filter((s) => s.command).map((s) => ({ name: s.name, command: s.command, args: arr(s.args) })),
    addresses: servers.filter((s) => !s.command && (s.address || s.url)).map((s) => ({ name: s.name, address: s.address || s.url })),
  };
};

export const pluginHasReview = (p) => {
  const { programs, addresses } = reviewParts(p);
  return programs.length > 0 || addresses.length > 0;
};

export const pluginNeedsDialog = (p) => !!p?.accountScoped || pluginConfigMissing(p) || pluginHasReview(p);

const firstStep = (p) => (p?.accountScoped ? 'accounts' : pluginConfigMissing(p) ? 'settings' : pluginHasReview(p) ? 'review' : 'connecting');

// A portable package names every value its servers read, needed or not, and
// says nothing about which. A fresh install shows that form once.
const stepAfterInstall = (p) => (p?.format === 'agent-plugins' && arr(p.config).some((r) => !r.set && !r.default) ? 'settings' : firstStep(p));

const countsLine = (p) => {
  const skills = arr(p?.components?.skills).length;
  const commands = arr(p?.components?.commands).length;
  const bits = [];
  if (skills) bits.push(`${skills} skill${skills === 1 ? '' : 's'}`);
  if (commands) bits.push(`${commands} command${commands === 1 ? '' : 's'}`);
  if (!bits.length) return '';
  return ` ${bits.join(' and ')} ${bits.length === 1 ? 'is' : 'are'} ready in every thread.`;
};

// programName is what the owner calls the pinned program — its catalog
// title, never the binary's file name.
const programName = (program) => program?.title || program?.name || 'the program';

const mbNum = (bytes) => {
  const mb = Math.round((bytes || 0) / 1048576);
  return mb > 0 ? String(mb) : '<1';
};

const orderedRowsNeedOne = (rows) => rows.some((r) => r.required || r.missing);

// ProgramStatus is the one line above the settings form (and the review
// step's gate): the download's progress, its failure with Try again, or a
// plain Download when no job is running — a restart loses the job, the
// plugin does not.
function ProgramStatus({ program, busy, onRetry }) {
  if (!program) return null;
  const name = programName(program);
  if (program.state === 'installing') {
    const text = program.phase === 'verify' ? 'Checking the download…'
      : program.phase === 'extract' ? `Unpacking ${name}…`
      : `Downloading ${name}… ${mbNum(program.received)} of ${mbNum(program.total || program.size)} MB`;
    return html`<div class="mt-3 flex items-center gap-2 text-sm text-muted"><${Spinner} size=${14} /><span>${text}</span></div>`;
  }
  if (program.state === 'missing') {
    if (program.error) {
      return html`<div class="mt-3 rounded-lg border border-line bg-raised p-3">
        <p class="text-xs text-bad">Could not download ${name}.</p>
        <p class="text-xs text-faint mt-1 break-words">${program.error}</p>
        <div class="mt-2"><${Button} busy=${busy === 'program'} onClick=${onRetry}>Try again</${Button}></div>
      </div>`;
    }
    return html`<div class="mt-3 flex flex-wrap items-center gap-2 text-sm text-muted">
      <span>${name} is not downloaded yet.</span>
      <${Button} busy=${busy === 'program'} onClick=${onRetry}>Download</${Button}>
    </div>`;
  }
  if (program.state === 'unsupported') {
    return html`<div class="mt-3 text-xs text-faint">NusaShell has no ${name} build for this system.</div>`;
  }
  return null;
}

// ScanReview is what the owner reads before anything of a registry's package is
// downloaded: which version, and what the registry's own scan says about it.
function ScanReview({ release, error, headingRef, label, onRetry }) {
  if (error) return html`<div><h3 ref=${headingRef} tabIndex=${-1} class="sr-only">Security scan</h3><${ErrorBlock} title="Could not read the security scan" message=${error} onRetry=${onRetry} /></div>`;
  if (!release) return html`<div><h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Before you install</h3>
    <div class="mt-3 flex items-center gap-2 text-sm text-muted"><${Spinner} size=${14} /><span>Asking ClawHub for its security scan…</span></div></div>`;
  const words = scanWords(release.scan);
  return html`<div>
    <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none break-words">${release.title || label} ${release.version}</h3>
    ${release.publisher && html`<p class="text-xs text-faint mt-0.5">by ${release.publisher} on ClawHub</p>`}
    ${!release.installable && html`<p class="mt-3 text-sm text-warn">${release.reason}</p>`}
    ${release.scan && html`<div class="mt-3 rounded-lg border border-line bg-raised p-3">
      <span class=${cx('inline-block text-2xs px-1.5 py-0.5 rounded', words.cls)}>${words.tag}</span>
      <p class="mt-1.5 text-sm">ClawHub's security scan ${words.line}</p>
      ${release.scan.summary && html`<p class="mt-1.5 text-xs text-muted whitespace-pre-line break-words max-h-60 overflow-y-auto">${release.scan.summary}</p>`}
      ${release.scan.url && html`<p class="mt-1.5 text-xs"><${ExternalLink} href=${release.scan.url} rel="noreferrer" class="text-accent hover:underline">Read the full scan on ClawHub</${ExternalLink}></p>`}
    </div>`}
    ${release.installable && html`<p class="mt-3 text-sm text-muted">${PLUGIN_SCAN}</p>`}
  </div>`;
}

export function PluginSetup({ target, onClose, onChanged }) {
  const install = target.install || null;
  const [plugin, setPlugin] = useState(target.plugin || null);
  const [step, setStep] = useState(install?.release ? 'scan' : install ? 'install' : target.review ? 'review' : target.plugin ? firstStep(target.plugin) : 'boot');
  const [label, setLabel] = useState(target.label || target.plugin?.name || install?.label || '');
  const [drafts, setDrafts] = useState({});
  const [cleared, setCleared] = useState({});
  const [busy, setBusy] = useState('');
  const [installError, setInstallError] = useState(null);
  const [configError, setConfigError] = useState(null);
  const [release, setRelease] = useState(null);
  const [releaseError, setReleaseError] = useState('');
  const [connect, setConnect] = useState(null);
  const [attempt, setAttempt] = useState(0);
  const headingRef = useRef(null);
  const settingsRef = useRef(null);
  const configErrorRef = useRef(null);
  const stopPoll = useRef(null);
  const pluginRef = useRef(plugin);
  pluginRef.current = plugin;
  const installStarted = useRef(false);
  const connectStarted = useRef('');
  // presetFilled holds the draft keys a preset wrote, so a later preset
  // may replace them but never something the owner typed.
  const presetFilled = useRef(new Set());
  // pluginSeq orders the plugin view: every write's own answer and every
  // notice-driven read bump it, so an older GET never lands after a newer
  // answer. The step, drafts, and a connect attempt in flight are untouched
  // — only the view the steps derive from is refreshed.
  const pluginSeq = useRef(0);
  const applyPlugin = (view) => { pluginSeq.current += 1; setPlugin(view); };
  const readPlugin = async () => {
    const id = pluginRef.current?.id;
    if (!id) return;
    const mine = ++pluginSeq.current;
    try {
      const one = await api.plugin(id);
      if (mine === pluginSeq.current) setPlugin(one);
    } catch {
      // A failed re-read keeps the view on screen; nothing else reads it.
    }
  };

  const configRows = arr(plugin?.config);
  const orderedRows = [...configRows].sort((a, b) => Number(b.required) - Number(a.required));
  const hasConfig = configRows.length > 0;
  const { programs, addresses } = reviewParts(plugin);
  const needs = missingPrograms(plugin);
  const notes = arr(plugin?.catalog?.notes);
  const allOptional = !orderedRowsNeedOne(configRows);
  const program = plugin?.program || null;
  const hasCheck = !!program?.checks;
  // The program gates the primary action until its pinned version is on
  // disk: the check cannot run without it and neither can the launch.
  const programGate = !!program && program.state !== 'ready';

  // The effective value a row would save: the draft when one exists, else
  // the stored value or manifest default. A sensitive row reads 'set' when
  // the vault holds one — its content never reaches the page.
  const effValue = (row) => {
    const dk = plugin?.id + '\0' + row.key;
    if (row.sensitive) {
      const d = drafts[dk];
      return d !== undefined && String(d).trim() !== '' ? String(d) : (row.set ? 'set' : '');
    }
    if (drafts[dk] !== undefined) return String(drafts[dk]);
    return String(row.value || row.default || '');
  };
  const rowByKey = (key) => configRows.find((r) => r.key === key);
  const triggerOn = (key) => effValue(rowByKey(key) || { key }) === 'true';

  // requiredWhen is server data: a `requires` row hides while its `setting`
  // switch is off (unless the manifest itself requires it) and is required
  // while it is on. Draft values drive the preview, stored values the rest.
  const hiddenKeys = new Set();
  const condRequired = new Set();
  for (const rule of arr(plugin?.requiredWhen)) {
    const req = rowByKey(rule.requires);
    if (!req) continue;
    if (triggerOn(rule.setting)) condRequired.add(rule.requires);
    else if (!req.required) hiddenKeys.add(rule.requires);
  }
  const visibleRows = orderedRows.filter((r) => !hiddenKeys.has(r.key));
  const needsValue = (row) => row.type !== 'boolean' && (row.required || row.missing || condRequired.has(row.key));
  const canContinue = visibleRows.every((row) => !needsValue(row) || effValue(row).trim() !== '');

  // Presets: the manifest names one setting whose value's domain picks a
  // provider option. A match fills the option's values only into empty or
  // preset-filled fields; a blocked provider shows its text and stops the
  // form; an unknown domain fills nothing.
  const presetSetting = plugin?.presets?.setting || '';
  const presetRow = presetSetting ? rowByKey(presetSetting) : null;
  const presetDomain = presetRow ? String(effValue(presetRow)).split('@')[1]?.trim().toLowerCase() || '' : '';
  const presetMatch = presetDomain
    ? arr(plugin?.presets?.options).find((o) => arr(o.domains).map((d) => String(d).toLowerCase()).includes(presetDomain)) || null
    : null;
  const presetKey = presetMatch ? (presetMatch.blocked ? 'blocked:' + presetMatch.title : 'preset:' + presetMatch.title) : 'none';
  // presetNote derives in render: the fill effect writes drafts, and the
  // note shows only while the preset still covers at least one field —
  // owner-typed fields are never claimed as filled.
  const presetValues = presetMatch && !presetMatch.blocked ? presetMatch.values || {} : {};
  const presetKeys = Object.keys(presetValues).filter((k) => k !== presetSetting);
  const presetNote = (() => {
    if (!presetMatch) return null;
    if (presetMatch.blocked) return { blocked: presetMatch.blocked };
    const covered = presetKeys.some((k) => {
      const dk = plugin.id + '\0' + k;
      const row = rowByKey(k);
      const current = drafts[dk] !== undefined ? String(drafts[dk]) : (row?.sensitive ? '' : String(row?.value || row?.default || ''));
      return current === '' || presetFilled.current.has(dk);
    });
    return covered ? { title: presetMatch.title, help: presetMatch.help } : null;
  })();
  useEffect(() => {
    if (!plugin || !presetSetting) return;
    const values = presetMatch && !presetMatch.blocked ? presetMatch.values || {} : {};
    const keys = Object.keys(values).filter((k) => k !== presetSetting);
    // Reconcile drafts: fill allowed fields, drop preset-filled fields the
    // new match no longer covers. Owner-typed fields are never touched.
    setDrafts((prev) => {
      const next = { ...prev };
      const nowFilled = new Set();
      for (const k of keys) {
        const dk = plugin.id + '\0' + k;
        const row = rowByKey(k);
        const current = prev[dk] !== undefined ? String(prev[dk]) : (row?.sensitive ? '' : String(row?.value || row?.default || ''));
        if (current === '' || presetFilled.current.has(dk)) {
          next[dk] = values[k];
          nowFilled.add(dk);
        }
      }
      for (const dk of presetFilled.current) {
        if (!nowFilled.has(dk) && !keys.some((k) => plugin.id + '\0' + k === dk)) delete next[dk];
      }
      presetFilled.current = nowFilled;
      return next;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [presetKey, plugin?.id]);

  // While the pinned program downloads the page re-reads the plugin about
  // once a second; the view's program.state is the only progress source.
  const programInstalling = program?.state === 'installing';
  useEffect(() => {
    if (!programInstalling || !plugin?.id) return;
    const timer = setInterval(() => {
      void readPlugin();
    }, 1000);
    return () => clearInterval(timer);
  }, [programInstalling, plugin?.id]);

  // The plugin's own state and the MCP servers it runs can change elsewhere
  // (another tab, the CLI, an agent): re-read quietly. The view answer lands
  // through pluginSeq, so it can never overwrite a write's own answer, and
  // the step, drafts, and pending connect are not touched.
  useFreshness(['plugin', 'mcp-server'], () => { void readPlugin(); });

  // Focus follows the step: each step's heading takes focus when it appears
  // or when the connecting outcome replaces the pending one — except
  // settings, where the first still-empty required input takes it.
  useEffect(() => {
    if (step === 'settings') {
      const missingKey = orderedRows.find((r) => r.missing && !hiddenKeys.has(r.key))?.key;
      const input = missingKey && settingsRef.current
        ? [...settingsRef.current.querySelectorAll('input')].find((i) => i.getAttribute('data-config-key') === missingKey)
        : null;
      (input || headingRef.current)?.focus?.();
      return;
    }
    headingRef.current?.focus?.();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [step, connect?.state]);

  // Leaving connecting (Change settings, Turn off, Done) re-arms the enable:
  // coming back must run it again, not replay the last attempt's outcome.
  useEffect(() => {
    if (step !== 'connecting') connectStarted.current = '';
  }, [step]);

  // Dismiss or unmount stops the runtime poll.
  useEffect(() => () => stopPoll.current?.(), []);

  // The refusal is the form's last row, below the fold on a phone.
  useEffect(() => { if (configError) configErrorRef.current?.scrollIntoView?.({ block: 'nearest' }); }, [configError]);

  // readRelease asks the registry about the package. The install then names the
  // version that was read, so what runs is what the scan was about.
  const readRelease = async () => {
    setRelease(null);
    setReleaseError('');
    try {
      setRelease(await api.pluginRelease(install.release.marketplace, install.release.ref));
    } catch (e) {
      setReleaseError(errorText(e));
    }
  };

  const runInstall = async () => {
    setBusy('install');
    setInstallError(null);
    const reviewed = release && { version: release.version, acceptScan: release.scan?.verdict !== 'clean' };
    try {
      const view = await api.installPlugin({ ...install.body, ...reviewed });
      onChanged?.();
      if (install.update) {
        toast(`Updated to ${view.version}.`);
        onClose();
        return;
      }
      applyPlugin(view);
      setLabel((l) => l || view.name);
      setStep(stepAfterInstall(view));
    } catch (e) {
      // The scan changed since it was read: show the new one.
      if (e?.code === 'plugin_scan_review' && install.release) {
        setStep('scan');
        void readRelease();
        return;
      }
      setInstallError({ message: errorText(e), code: e?.code, source: install.source });
    } finally {
      setBusy('');
    }
  };

  useEffect(() => {
    if (!install || installStarted.current) return;
    installStarted.current = true;
    void (install.release ? readRelease() : runInstall());
  }, []);

  const addMarket = async () => {
    if (!installError?.source) return;
    setBusy('addmarket');
    try {
      await api.addMarketplace(installError.source);
      onChanged?.();
      onClose();
    } catch (e) {
      setInstallError({ ...installError, message: errorText(e) });
    } finally {
      setBusy('');
    }
  };

  // Owner edits mark their field as theirs: a preset may no longer replace
  // it, and a preset cleanup may no longer delete it.
  const ownerSetDrafts = (updater) => setDrafts((prev) => {
    const next = typeof updater === 'function' ? updater(prev) : updater;
    for (const dk of Object.keys(next)) {
      if (next[dk] !== prev[dk]) presetFilled.current.delete(dk);
    }
    return next;
  });

  const saveSettings = async () => {
    setBusy('config');
    setConfigError(null);
    const set = {}, unset = [];
    for (const row of configRows) {
      const key = plugin.id + '\0' + row.key;
      const v = drafts[key];
      const hasDraft = v !== undefined && String(v).trim() !== '';
      if (!hasDraft) {
        if (cleared[row.key] && row.set) unset.push(row.key);
        continue;
      }
      if (row.type === 'boolean') {
        const current = row.value || row.default || '';
        if (v !== current) set[row.key] = v;
      } else if (row.sensitive) {
        set[row.key] = v;
      } else if (v !== (row.value || '')) {
        set[row.key] = v;
      }
    }
    try {
      const one = await api.configurePlugin(plugin.id, { set, unset });
      onChanged?.();
      applyPlugin(one);
      setDrafts({});
      setCleared({});
      presetFilled.current = new Set();
      setStep(firstStep(one));
    } catch (e) {
      // The check's refusal keeps every typed value; the message and the
      // masked program output render apart, and focus returns to the form.
      setConfigError({ message: errorText(e), output: e?.data?.output || '', code: e?.code });
      settingsRef.current?.querySelector('input')?.focus();
    } finally {
      setBusy('');
    }
  };

  const retryProgram = async () => {
    setBusy('program');
    try {
      const view = await api.startProgram(plugin.id);
      onChanged?.();
      applyPlugin(view);
    } catch (e) {
      toast(errorText(e), 'error');
    } finally {
      setBusy('');
    }
  };

  // An account save or removal changes the plugin view (hasReadyAccount,
  // program gate), so the accounts step re-reads it through the plugin's
  // own identity — a refresh failure toasts instead of pretending it saved.
  const refreshAccountPlugin = async () => {
    const id = pluginRef.current?.id;
    if (!id) return;
    try {
      const one = await api.plugin(id);
      applyPlugin(one);
      onChanged?.();
    } catch (e) {
      toast(errorText(e), 'error');
    }
  };

  // The connecting step: enable once per attempt, then let the runtime's own
  // report decide — connected counts, an error, or the 60s "still starting".
  useEffect(() => {
    if (step !== 'connecting') return;
    const p = pluginRef.current;
    if (!p) return;
    const key = p.id + '#' + attempt;
    if (connectStarted.current === key) return;
    connectStarted.current = key;
    let live = true;
    setConnect({ state: 'pending' });
    (async () => {
      try {
        const result = await api.enablePlugin(p.id);
        if (!live) return;
        onChanged?.();
        applyPlugin(result.view);
        const servers = arr(result.view.components?.mcpServers);
        if (!servers.length) {
          setConnect({ state: 'ok', tools: 0 });
          return;
        }
        stopPoll.current?.();
        // Enable reloads the runtime before it answers, so the first reads
        // already carry this attempt's verdict; the poll keeps running so a
        // dropped-and-recovered connection still lands.
        stopPoll.current = pollMCPRuntime({
          done: (d) => {
            const states = servers.map((s) => d[s.runtimeName]);
            if (states.some((r) => !r)) return false;
            const failed = states.find((r) => r?.error);
            if (failed) {
              setConnect({ state: 'fail', kind: failed.errorKind || 'failed', reason: failed.error });
              return false;
            }
            if (states.some((r) => !r?.connected)) return false;
            const tools = states.reduce((n, r) => n + (r?.tools || 0), 0);
            setConnect({ state: 'ok', tools });
            return true;
          },
          onTimeout: () => setConnect((c) => (c?.state === 'pending' ? { state: 'late' } : c)),
        });
      } catch (e) {
        if (live) setConnect({ state: 'fail', kind: 'failed', reason: errorText(e) });
      }
    })();
    return () => {
      live = false;
      stopPoll.current?.();
      stopPoll.current = null;
    };
  }, [step, attempt]);

  const turnOff = async () => {
    setBusy('off');
    try {
      await api.disablePlugin(plugin.id);
      onChanged?.();
      onClose();
    } catch (e) {
      toast(errorText(e), 'error');
    } finally {
      setBusy('');
    }
  };

  const retry = () => {
    setConnect({ state: 'pending' });
    setAttempt((a) => a + 1);
  };

  const title = install && (step === 'install' || step === 'scan') ? `${install.update ? 'Update' : 'Install'} ${install.label || label || 'plugin'}` : `Set up ${label || plugin?.title || plugin?.name || 'plugin'}`;
  const pname = label || plugin?.title || plugin?.name || '';
  const state = connect?.state;
  // failLine words a connect failure by the runtime's errorKind; the raw
  // reason stays behind the Details disclosure. A plugin with no settings
  // has nothing to "check", so the hint half drops out.
  const failLine = (() => {
    if (connect?.kind === 'unreachable') return `${pname} did not answer.${hasConfig ? ' Check the address, and that it is running.' : ''}`;
    if (connect?.kind === 'unauthorized') return `${pname} refused the sign-in.${hasConfig ? ' Check the key or token.' : addresses.length ? ' It may want you to sign in through the browser, which NusaShell cannot do for a plugin yet.' : ''}`;
    return `${pname} could not start.`;
  })();

  // The review step's program block prefers the server's resolved launch
  // lines (program.servers) — full arguments as they will run — and falls
  // back to the manifest declarations for plugins without a program.
  const launchServers = arr(plugin?.program?.servers);
  const reviewServers = launchServers.length ? launchServers : programs;
  // An account-scoped plugin's "settings" are its accounts — Back and
  // Change settings return there, never to the empty singleton form.
  const backStep = plugin?.accountScoped ? 'accounts' : 'settings';

  const footer = (() => {
    if (step === 'scan') {
      const clean = release?.scan?.verdict === 'clean';
      const act = install.update ? 'Update' : 'Install';
      return html`<${Button} key="cancel" kind="ghost" onClick=${onClose}>Cancel</${Button}>${release?.installable && html`<${Button} key="install" kind=${clean ? 'primary' : 'danger'} onClick=${() => { setStep('install'); void runInstall(); }}>${clean ? act : `${act} anyway`}</${Button}>`}`;
    }
    if (step === 'accounts') {
      if (plugin?.enabled) {
        return html`<${Button} key="done" kind="primary" onClick=${onClose}>Done</${Button}>`;
      }
      // Continue waits for a ready account and the pinned program — the
      // review's Turn on is what actually enables the plugin.
      const ready = !!plugin?.hasReadyAccount && !programGate;
      return html`<${Button} key="continue" kind="primary" disabled=${!ready} onClick=${() => setStep('review')}>Continue</${Button}>`;
    }
    if (step === 'settings') {
      const label = hasCheck ? 'Check and continue' : 'Continue';
      const shown = busy === 'config' ? (hasCheck ? 'Signing in…' : 'Saving…') : label;
      return html`<${Button} key="continue" kind="primary" busy=${busy === 'config'} disabled=${!canContinue || !!busy || programGate || !!presetMatch?.blocked} onClick=${saveSettings}>${shown}</${Button}>`;
    }
    if (step === 'review') {
      return html`${hasConfig && html`<${Button} key="back" kind="ghost" onClick=${() => setStep(backStep)}>Back</${Button}>`}<${Button} key="turnon" kind="primary" disabled=${programGate || needs.some((n) => n.tool)} onClick=${() => setStep('connecting')}>Turn on</${Button}>`;
    }
    if (step === 'connecting' && state === 'ok') {
      return html`<${Button} key="thread" kind="ghost" onClick=${() => { onClose(); newThreadIn(''); }}>Start a thread</${Button}><${Button} key="done" kind="primary" onClick=${onClose}>Done</${Button}>`;
    }
    if (step === 'connecting' && state === 'fail') {
      return html`<${Button} key="off" kind="ghost" busy=${busy === 'off'} onClick=${turnOff}>Turn off</${Button}>${hasConfig && html`<${Button} key="settings" onClick=${() => setStep(backStep)}>Change settings</${Button}>`}<${Button} key="retry" kind="primary" onClick=${retry}>Retry</${Button}>`;
    }
    if (step === 'connecting' && state === 'late') {
      return html`<${Button} key="done" kind="primary" onClick=${onClose}>Done</${Button}>`;
    }
    return null;
  })();

  return html`<${Dialog} open onClose=${onClose} title=${title} footer=${footer}>
    ${step === 'scan' && html`<${ScanReview} release=${release} error=${releaseError} headingRef=${headingRef} label=${label} onRetry=${readRelease} />`}
    ${step === 'install' && html`<div>
      <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">${install?.label || label ? `Installing ${install?.label || label}` : 'Installing…'}</h3>
      <div class="mt-3 flex items-center gap-2 text-sm text-muted">${busy === 'install' && html`<${Spinner} size=${14} />`}<span>${install?.long ? LONG_COPY : `Installing ${label || 'the plugin'}…`}</span></div>
      <p class="mt-2 text-xs text-faint">You can close this window — the install keeps running.</p>
      ${installError && html`<div class="mt-3 rounded-lg border border-line bg-raised p-3">
        <p class="text-xs text-bad">${installError.message}</p>
        <div class="mt-2 flex flex-wrap gap-2">
          <${Button} busy=${busy === 'install'} onClick=${runInstall}>Retry</${Button}>
          ${installError.code === 'plugin_source_is_marketplace' && installError.source && html`<${Button} kind="primary" busy=${busy === 'addmarket'} onClick=${addMarket}>Add marketplace</${Button}>`}
        </div>
      </div>`}
    </div>`}
    ${step === 'settings' && plugin && html`<div ref=${settingsRef}>
      <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Settings for ${pname}</h3>
      <p class="text-muted text-sm mt-1">${allOptional ? 'The plugin works with these values, and none is marked as required. Fill in what you have, and leave the rest empty.' : 'Fill in the required settings to finish setup.'}</p>
      <${ProgramStatus} program=${program} busy=${busy} onRetry=${retryProgram} />
      ${presetNote?.blocked && html`<p class="mt-3 text-xs text-warn">${presetNote.blocked}</p>`}
      ${presetNote && !presetNote.blocked && html`<p class="mt-3 text-xs text-muted">${presetNote.title} settings filled in.${presetNote.help && html` <${ExternalLink} href=${presetNote.help} class="text-accent hover:underline">Get an app password</${ExternalLink}>`}</p>`}
      <div class="grid gap-3 sm:grid-cols-2 mt-4">${visibleRows.map((row) => html`<${ConfigField} key=${row.key} p=${plugin}
        row=${condRequired.has(row.key) ? { ...row, required: true } : row} drafts=${drafts} setDrafts=${ownerSetDrafts}
        onClear=${(p, r) => { setCleared((c) => ({ ...c, [r.key]: true })); ownerSetDrafts((d) => ({ ...d, [p.id + '\0' + r.key]: undefined })); }} />`)}</div>
      ${configError && html`<div ref=${configErrorRef} role="alert" class="mt-3 rounded-lg border border-bad/30 bg-bad/10 p-3">
        <p class="text-xs text-bad">${configError.message}</p>
        ${configError.output && html`<details class="mt-2 text-xs"><summary class="cursor-pointer text-muted select-none">Details</summary><pre class="mt-1 text-faint whitespace-pre-wrap break-words">${configError.output}</pre></details>`}
      </div>`}
    </div>`}
    ${step === 'accounts' && plugin && html`<div>
      <${ProgramStatus} program=${program} busy=${busy} onRetry=${retryProgram} />
      <${PluginAccounts} plugin=${plugin} headingRef=${headingRef} programGate=${programGate} onChanged=${refreshAccountPlugin} />
    </div>`}
    ${step === 'review' && plugin && html`<div>
      <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">What ${pname} will do</h3>
      ${reviewServers.length > 0 && html`<div class="mt-3">
        <p class="text-muted text-sm">${PLUGIN_MCP_PROGRAMS}</p>
        <div class="mt-2 rounded-lg bg-raised border border-line p-3 font-mono text-xs flex flex-col gap-1.5">${reviewServers.map((s) => html`<div key=${s.name} class="break-all">${s.command} ${arr(s.args).join(' ')}</div>`)}</div>
        ${program && html`<p class="mt-2 text-xs text-faint">${[program.title || program.name, program.version, program.license].filter(Boolean).join(' · ')}${program.homepage && html` · `}${program.homepage && html`<${ExternalLink} href=${program.homepage} class="text-accent hover:underline">homepage</${ExternalLink}>`}</p>`}
      </div>`}
      ${addresses.length > 0 && html`<div class=${reviewServers.length ? 'mt-4' : 'mt-3'}>
        <p class="text-muted text-sm">${PLUGIN_MCP_ADDRESSES}</p>
        <div class="mt-2 rounded-lg bg-raised border border-line p-3 font-mono text-xs flex flex-col gap-1.5">${addresses.map((a) => html`<div key=${a.name} class="break-all">${a.address}</div>`)}</div>
      </div>`}
      ${plugin.catalog?.limit && html`<${CatalogLimit} text=${plugin.catalog.limit} class="mt-4 text-sm" />`}
      ${notes.length > 0 && html`<div class="mt-4">
        <p class="text-muted text-sm">Its marketplace warns:</p>
        <${CatalogNotes} notes=${notes} class="mt-1.5 text-sm text-muted" />
      </div>`}
      ${needs.map((n) => html`<${ToolPrompt} key=${n.tool || n.command} need=${n} onReady=${() => { void readPlugin(); onChanged?.(); }} />`)}
      ${plugin.review && html`<p class="mt-4 text-muted text-sm">${plugin.review}</p>`}
      <${ProgramStatus} program=${program} busy=${busy} onRetry=${retryProgram} />
    </div>`}
    ${step === 'connecting' && html`<div>
      ${(!state || state === 'pending') && html`<div>
        <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Connecting ${pname}</h3>
        <div class="mt-3 flex items-center gap-2 text-sm text-muted"><${Spinner} size=${14} /><span>Starting its tools…</span></div>
      </div>`}
      ${state === 'ok' && html`<div>
        <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">${pname} is on</h3>
        <p class="text-muted text-sm mt-1">${connect.tools ? `${connect.tools} tools are ready in every thread.` : countsLine(plugin)}</p>
      </div>`}
      ${state === 'fail' && html`<div>
        <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Could not connect</h3>
        <p class="text-sm text-muted mt-1">${failLine}</p>
        ${connect.reason && html`<details class="mt-2 text-xs"><summary class="cursor-pointer text-muted select-none">Details</summary><p class="mt-1 text-faint break-words">${connect.reason}</p></details>`}
      </div>`}
      ${state === 'late' && html`<div>
        <h3 ref=${headingRef} tabIndex=${-1} class="text-lg font-semibold outline-none">Still starting</h3>
        <p class="text-muted text-sm mt-1">Still starting. You can close this; the status stays on the plugin.</p>
      </div>`}
    </div>`}
    ${step === 'boot' && html`<div class="skeleton rounded-xl h-24"></div>`}
  </${Dialog}>`;
}

export function ConfigField({ p, row, drafts, setDrafts, onClear }) {
  const key = p.id + '\0' + row.key;
  const value = drafts[key] !== undefined ? drafts[key] : row.sensitive ? '' : (row.value || (row.type === 'boolean' ? row.default || '' : ''));
  const setValue = (v) => setDrafts((d) => ({ ...d, [key]: String(v) }));
  const label = row.title || row.key;
  const required = row.required ? html`<span class="text-2xs text-warn">Required</span>` : null;
  const clear = row.set && !row.required ? html`<button type="button" class="text-accent hover:underline" onClick=${(e) => { e.preventDefault(); onClear(p, row); }}>Clear</button>` : null;
  if (row.type === 'boolean') {
    return html`<div class="block min-w-0">
      <div class="flex items-center gap-2 text-xs text-muted">
        <${Toggle} checked=${value === 'true'} onChange=${(v) => setValue(v ? 'true' : 'false')} label=${label} />
        <span>${label}</span>${required}${clear}
      </div>
      ${row.description && html`<span class="block text-xs text-faint mt-1">${row.description}</span>`}
    </div>`;
  }
  return html`<label class="block min-w-0">
    <span class="flex items-center gap-2 text-xs text-muted mb-1">${label}${required}${clear}</span>
    <${TextInput} type=${row.sensitive ? 'password' : 'text'} inputmode=${row.type === 'number' ? 'decimal' : undefined} value=${value} data-config-key=${row.key}
      placeholder=${row.sensitive ? row.set ? 'Saved — type to replace' : 'Not set' : row.default || ''} onInput=${(e) => setValue(e.target.value)} />
    ${row.description && html`<span class="block text-xs text-faint mt-1">${row.description}</span>`}
  </label>`;
}
