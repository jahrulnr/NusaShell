// DefaultOptions: the editor for a pick list of an agent's session options,
// shared by an agent's defaults (Settings → Agents) and a persona's model
// (Settings → Personas). It reads the options from the agent itself.
import { html, useMemo, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { api, errorText } from '../lib/api.js';
import { useFreshness } from '../lib/freshness.js';
import { agentOptionMap, agentOptionList, agentCatalog } from '../lib/chat.js';
import { Button, Select, ErrorBlock, Spinner } from './ui.js';
import { groupCatalogModels, rankModels } from '../lib/models.js';
import { OptionSearch } from './option-search.js';
import { rememberOptionCatalog } from '../lib/fusions.js';

// DefaultOptions picks what a thread of this agent starts with, for the
// session options the agent offers (its mode, a model parameter, …). The
// options come from the agent itself, so reading them starts it; a thread
// that picks its own keeps its pick. value carries the wire's ordered
// [{id, value}] form; the rows index it through agentOptionMap so an older
// {id: value} document reads the same. Without model the model row stays
// out, for a caller that picks the model itself (the persona editor does,
// through the model picker); a pick it does not show is kept.
export function DefaultOptions({ id, value, onChange, model = true, action = 'Choose defaults' }) {
  const [doc, setDoc] = useState({ status: 'idle' });
  const [modelQuery, setModelQuery] = useState('');
  const picks = agentOptionMap(value);
  const modelItems = useMemo(
    () => rankModels(doc.models, modelQuery).map((m) => ({ value: m.id, text: m.name || m.id })),
    [doc.models, modelQuery],
  );
  const seq = useRef(0);
  const load = async (quiet = false) => {
    const mine = ++seq.current;
    setDoc((d) => (quiet && d.status === 'ready' ? d : { status: 'loading' }));
    try {
      const [res, catalog] = await Promise.all([api.agentOptionsFor(id), api.agentModels(id)]);
      if (mine !== seq.current) return;
      const cat = agentCatalog(catalog);
      const models = cat.report === 'known' ? groupCatalogModels(cat.list || [], { source: 'agent' }) : [];
      rememberOptionCatalog(id, res.data || []);
      setDoc({ status: 'ready', options: res.data || [], models, report: res.status === 'empty' ? 'empty' : 'ready' });
    } catch (e) {
      if (mine !== seq.current) return;
      setDoc((d) => (quiet && d.status === 'ready' ? d : { status: 'error', error: errorText(e) }));
    }
  };
  // An agent notice re-reads the options only once the owner asked for
  // them — reading starts the agent, so an unopened editor stays idle. The
  // picks live in the caller's value and are never touched here.
  useFreshness(['agent'], () => { if (doc.status === 'ready') void load(true); });
  if (doc.status === 'idle') {
    return html`<div class="flex items-center gap-3"><${Button} kind="ghost" onClick=${() => load()}>${action}</${Button}>
      <span class="text-xs text-faint">${Object.keys(picks).length ? `${Object.keys(picks).length} set. ` : ''}Starts the agent to read its options.</span></div>`;
  }
  if (doc.status === 'loading') return html`<div class="flex items-center gap-2 text-muted"><${Spinner} /> Asking the agent for its options…</div>`;
  if (doc.status === 'error') return html`<${ErrorBlock} title="Could not read the agent's options" message=${doc.error} onRetry=${() => load()} />`;
  if (!doc.options?.length && doc.report === 'empty') {
    return html`<div class="flex items-center gap-3">
      <span class="flex-1 text-xs text-faint">The agent reports no options right now.</span>
      <${Button} kind="ghost" onClick=${() => load()}>Refresh</${Button}>
    </div>`;
  }
  if (!doc.options?.length && !(model && doc.models?.length)) return html`<p class="text-xs text-faint">This agent offers no session options.</p>`;
  const order = ['model', ...(doc.options || []).map((x) => x.id)];
  const change = (id, v) => {
    const next = { ...picks };
    if (v) next[id] = v; else delete next[id];
    onChange(agentOptionList(next, order));
  };
  const modelText = !picks.model ? 'Agent’s default'
    : (doc.models || []).find((m) => m.id === picks.model)?.name || picks.model;
  return html`<div class="flex flex-col gap-2">
    ${model && doc.models?.length > 0 && html`<div class="flex items-center gap-3">
      <span class="flex-1 min-w-0 truncate" title="Model">Model</span>
      <div class="w-44"><${OptionSearch} label="Model" value=${picks.model || ''} text=${modelText}
        none=${{ value: '', text: 'Agent’s default' }} items=${modelItems} query=${modelQuery}
        onQuery=${setModelQuery} status="ready" hasMore=${false} onPick=${(v) => change('model', v)}
        placeholder="Search models" emptyText="No models match." /></div>
    </div>`}
    ${doc.options.map((o) => {
    const choices = o.type === 'boolean' ? [{ value: 'true', text: 'On' }, { value: 'false', text: 'Off' }] : (o.choices || []).map((c) => ({ value: c.value, text: c.name || c.value }));
    return html`<div key=${o.id} class="flex items-center gap-3">
      <span class="flex-1 min-w-0 truncate" title=${o.description || o.name}>${o.name || o.id}</span>
      <${Select} dense label=${o.name || o.id} class="w-44" value=${picks[o.id] || ''}
        options=${[{ value: '', text: 'Agent’s default' }, ...choices]}
        onChange=${(v) => change(o.id, v)} />
    </div>`;
  })}</div>`;
}
