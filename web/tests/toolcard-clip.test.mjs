// B-138: Clip folds long output by lines OR characters; subagent reports
// render through the chat Markdown sanitizer (heading, table, code).
import { sleep, mockApi } from './env.mjs';
import { installDOM, doc, Element } from './dom.mjs';
installDOM();
globalThis.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
const { state } = await import('../lib/store.js');
const chat = await import('../lib/chat.js');

// renderInto → DOMPurify needs innerHTML + a few Element APIs the stub DOM
// did not ship. Enough structure for heading / table / codeblock asserts.
function patchDomForMarkdown() {
  if (Object.getOwnPropertyDescriptor(Element.prototype, 'innerHTML')) return;
  Object.defineProperty(Element.prototype, 'children', {
    get() { return this.childNodes.filter((n) => n.nodeType === 1); },
  });
  Object.defineProperty(Element.prototype, 'firstElementChild', {
    get() { return this.children[0] || null; },
  });
  Object.defineProperty(Element.prototype, 'dataset', {
    get() {
      const self = this;
      return new Proxy({}, {
        get(_, key) {
          const attr = 'data-' + String(key).replace(/[A-Z]/g, (m) => '-' + m.toLowerCase());
          return self.getAttribute(attr);
        },
        set(_, key, value) {
          const attr = 'data-' + String(key).replace(/[A-Z]/g, (m) => '-' + m.toLowerCase());
          self.setAttribute(attr, value);
          return true;
        },
      });
    },
  });
  Element.prototype.append = function (...nodes) {
    for (const n of nodes) this.appendChild(typeof n === 'string' ? doc.createTextNode(n) : n);
  };
  Element.prototype.replaceWith = function (...nodes) {
    const parent = this.parentNode;
    if (!parent) return;
    for (const n of nodes) {
      const node = typeof n === 'string' ? doc.createTextNode(n) : n;
      parent.insertBefore(node, this);
    }
    parent.removeChild(this);
  };
  Object.defineProperty(Element.prototype, 'innerHTML', {
    get() { return this._innerHTML || ''; },
    set(html) {
      this._innerHTML = String(html ?? '');
      while (this.childNodes.length) this.removeChild(this.childNodes[0]);
      const stack = [this];
      const re = /<!--[\s\S]*?-->|<\/?([a-zA-Z][\w:-]*)((?:\s+[\w:.-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'`=<>]+))?)*)\s*\/?>|([^<]+)/g;
      let m;
      while ((m = re.exec(this._innerHTML))) {
        if (m[0].startsWith('<!--')) continue;
        if (m[3] != null) {
          const t = m[3];
          if (t) stack[stack.length - 1].appendChild(doc.createTextNode(decodeEntities(t)));
          continue;
        }
        const tag = m[1].toLowerCase();
        const voidish = /^(br|hr|img|input|meta|link)$/.test(tag);
        if (m[0].startsWith('</')) {
          if (stack.length > 1) stack.pop();
          continue;
        }
        const el = doc.createElement(tag);
        const attrs = m[2] || '';
        const ar = /([^\s=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'`=<>]+)))?/g;
        let a;
        while ((a = ar.exec(attrs))) {
          el.setAttribute(a[1], a[2] ?? a[3] ?? a[4] ?? '');
        }
        stack[stack.length - 1].appendChild(el);
        if (!voidish && !m[0].endsWith('/>')) stack.push(el);
      }
    },
  });
}
const decodeEntities = (s) => s
  .replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>')
  .replace(/&quot;/g, '"').replace(/&#39;/g, "'");

patchDomForMarkdown();

const purify = (await import('/vendor/dompurify/purify.es.mjs')).default;
if (!purify.addHook) purify.addHook = () => {};
// Node has no browser root, so the vendored factory ships without sanitize.
// Patch the shared module instance markdown.js already imported.
if (typeof purify.sanitize !== 'function') {
  purify.sanitize = (html) => String(html ?? '')
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
    .replace(/\son\w+\s*=\s*("[^"]*"|'[^']*'|[^\s>]+)/gi, '');
}

const { beforeEach, test } = await import('node:test');
const assert = (await import('node:assert/strict')).default;
const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { ToolRow } = await import('../components/toolcard.js');
const { SubagentCard } = await import('../components/toolcard/subagent.js');
const { Clip, clipLong, CLIP_LINES, CLIP_CHARS } = await import('../components/toolcard/clip.js');

beforeEach(() => {
  while (doc.body.childNodes.length) doc.body.removeChild(doc.body.childNodes[0]);
});

const mount = (node) => {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(node, host);
  return host;
};

const expandBtn = (root) => [...root.querySelectorAll('button')].find((b) => {
  const label = b.getAttribute('aria-label') || '';
  return label.startsWith('Show all') || label === 'Collapse';
});

test('clipLong is true for many lines or many characters, false for short text', () => {
  assert.equal(clipLong('short'), false);
  assert.equal(clipLong(Array.from({ length: CLIP_LINES }, (_, i) => `l${i}`).join('\n')), false);
  assert.equal(clipLong(Array.from({ length: CLIP_LINES + 1 }, (_, i) => `l${i}`).join('\n')), true);
  assert.equal(clipLong('x'.repeat(CLIP_CHARS)), false);
  assert.equal(clipLong('x'.repeat(CLIP_CHARS + 1)), true);
  assert.equal(clipLong('{' + 'a'.repeat(CLIP_CHARS) + '}'), true); // one JSON line
});

test('a multi-line Clip starts folded, expands, then collapses', async () => {
  const text = Array.from({ length: 20 }, (_, i) => `line ${i}`).join('\n');
  const host = mount(html`<${Clip} id="clip-ml" text=${text} mode="head" />`);
  try {
    const btn = expandBtn(host);
    assert.ok(btn, 'expand control present');
    assert.equal(btn.getAttribute('aria-expanded'), 'false');
    assert.match(btn.getAttribute('aria-label'), /Show all 20 lines/);
    assert.ok(host.querySelector('pre').textContent.split('\n').length <= CLIP_LINES);
    btn.click();
    await sleep(20);
    assert.equal(expandBtn(host).getAttribute('aria-expanded'), 'true');
    assert.ok(host.querySelector('pre').textContent.includes('line 19'));
    expandBtn(host).click();
    await sleep(20);
    assert.equal(expandBtn(host).getAttribute('aria-expanded'), 'false');
  } finally {
    render(null, host);
    host.remove();
  }
});

test('a single long JSON line still gets a clip control (character rule)', async () => {
  const text = '{"memories":[' + '"x",'.repeat(500) + '"y"]}';
  assert.equal(text.includes('\n'), false);
  assert.ok(text.length > CLIP_CHARS);
  const host = mount(html`<${Clip} id="clip-json" text=${text} mode="tail" />`);
  try {
    const btn = expandBtn(host);
    assert.ok(btn, 'MCP/JSON one-liner must clip');
    assert.match(btn.getAttribute('aria-label'), /Show all \d+ characters/);
    assert.equal(btn.getAttribute('aria-expanded'), 'false');
    const pre = host.querySelector('pre');
    assert.ok(pre.className.includes('max-h-[15rem]'));
    assert.ok(pre.className.includes('overflow-hidden'));
    btn.click();
    await sleep(20);
    assert.equal(expandBtn(host).getAttribute('aria-expanded'), 'true');
    assert.ok(host.querySelector('pre').className.includes('max-h-[60vh]'));
  } finally {
    render(null, host);
    host.remove();
  }
});

test('subagent report renders markdown: heading, table, code; a script is only text', async () => {
  const report = [
    '## Code Review — pin-first ordering',
    '',
    '**Scope:** list.go and project.go',
    '',
    '| Category | Score |',
    '|---|---:|',
    '| Readability | 8/10 |',
    '',
    '```js',
    'const pin = true;',
    '```',
    '',
    '<script>window.__pwned=1</script>',
  ].join('\n');
  const item = {
    id: 'clip-sub',
    callId: 'sub',
    kind: 'subagent',
    input: JSON.stringify({ title: 'Review pinned-first ordering fix', task: 'review' }),
    output: report,
    keys: { 'acp.subagent.id': 'run-1' },
    members: [],
    subagentEnd: { ended: 'finished' },
    status: 'completed',
  };
  // Mount with the card forced open via the module open-map key (item.id).
  const host = mount(html`<${SubagentCard} item=${item} />`);
  try {
    // details content is always in the DOM; open the card for realism.
    const details = host.querySelector('details.subagent-card');
    assert.ok(details);
    details.setAttribute('open', '');
    details.open = true;
    await sleep(20);
    const md = host.querySelector('.md');
    assert.ok(md, 'markdown host present');
    assert.ok(md.querySelector('h2'), 'heading rendered');
    assert.ok(md.querySelector('table'), 'GFM table rendered');
    assert.ok(md.querySelector('.codeblock') || md.querySelector('code'), 'code fence rendered');
    // A tag outside the sanitizer's allowlist is never an element: it shows
    // as the text the report wrote.
    assert.equal(md.querySelector('script'), null);
    assert.ok(String(md.textContent).includes('<script>window.__pwned=1</script>'), 'the tag shows as written');
    assert.equal(globalThis.__pwned, undefined);
    assert.ok(expandBtn(host), 'long report still has clip control');
  } finally {
    render(null, host);
    host.remove();
  }
});

// #460: the owner sees that a review runs, reads its findings as text, and is
// told when it did not happen. The answer is the side path's report shape:
// status, checkpoint, runtime, the critique text, and the critic's thread.
const review = (over) => ({ id: over.id, kind: 'tool', name: 'critic', input: JSON.stringify({ checkpoint: 'plan', message: 'Goal: **ship it**' }), output: '', status: 'settled', ...over });
const answer = (o) => JSON.stringify({ checkpoint: 'plan', runtime: 'model p/m', critic: { id: 'c_critic', title: 'Critic' }, ...o });

test('a critic call reads as a review: running, done, failed, stopped, and refused', async () => {
  const cases = [
    [review({ id: 'cr-run', status: 'requested' }), 'Critic is reviewing the plan', 'live'],
    [review({ id: 'cr-run-all', status: 'requested', input: '{}' }), 'Critic is reviewing the work', 'live'],
    [review({ id: 'cr-done', output: answer({ status: 'completed', critique: 'No findings.' }) }), 'Critic reviewed the plan', 'ok'],
    [review({ id: 'cr-acp', name: 'mcp__fusion__critic', output: answer({ status: 'completed', critique: 'No findings.' }) }), 'Critic reviewed the plan', 'ok'],
    [review({ id: 'cr-fail', output: answer({ status: 'failed', error: 'the provider is down' }) }), 'Critic could not review the plan', 'warn'],
    [review({ id: 'cr-stop', output: answer({ status: 'stopped' }) }), 'The review of the plan was stopped', 'warn'],
    [review({ id: 'cr-wait', name: 'critic_wait', input: '{}', status: 'requested' }), 'Waiting for the critic', 'live'],
    [review({ id: 'cr-rel', output: answer({ status: 'running' }) }), 'Critic is still reviewing the plan', 'ok'],
    // A refused call (409 busy, 400 bad checkpoint) keeps its Critic: verb and
    // shows the refusal as the note; the row still reads failed.
    [review({ id: 'cr-refused', status: 'failed', output: 'error 409: the side is busy' }), 'Critic: the plan', 'bad'],
  ];
  for (const [item, words, mark] of cases) {
    const host = mount(html`<${ToolRow} item=${item} />`);
    try {
      assert.ok(host.textContent.includes(words), `${item.id}: ${host.textContent}`);
      assert.ok(host.querySelector('.orb').className.includes(mark), `${item.id}: mark`);
    } finally { render(null, host); host.remove(); }
  }
});

test('an open critic card shows the findings as Markdown, links the critic room, and an old stored call still renders', async () => {
  const item = review({ id: 'cr-open', output: answer({ status: 'completed', critique: '### [major] Stale cache\n\n- **Where:** a.go:3' }) });
  const host = mount(html`<${ToolRow} item=${item} />`);
  try {
    host.querySelector('button').click();
    await sleep(30);
    assert.ok(host.querySelector('h3')?.textContent.includes('[major] Stale cache'), 'findings are not rendered');
    assert.ok(host.textContent.includes('model p/m'));
    assert.ok(host.textContent.includes('Sent to the critic'));
    const link = [...host.querySelectorAll('a')].find((a) => a.textContent === "Open the critic's thread");
    assert.ok(link, 'the card lost its critic-thread link');
    assert.equal(link.getAttribute('href'), '#/c/c_critic');
    // The review itself stays readable — the raw report JSON lives only in
    // the Output section below it (#548).
    const reviewSection = [...host.querySelectorAll('section')].find((s) => s.textContent.includes('Review · '));
    assert.ok(reviewSection, 'review section missing');
    assert.ok(!reviewSection.textContent.includes('"critique"'), 'raw JSON leaked into the review');
    const outputSection = [...host.querySelectorAll('section')].find((s) => s.textContent.includes('"checkpoint"'));
    assert.ok(outputSection?.textContent.includes('"status": "completed"'), 'the stored output is not shown');
  } finally { render(null, host); host.remove(); }
  // A stored call from before the critic became a room names no `critic`
  // row: it renders the same and offers no thread link.
  const old = review({ id: 'cr-old', output: JSON.stringify({ checkpoint: 'plan', runtime: 'model p/m', status: 'completed', critique: 'No findings.' }) });
  const oldHost = mount(html`<${ToolRow} item=${old} />`);
  try {
    oldHost.querySelector('button').click();
    await sleep(30);
    assert.ok(oldHost.textContent.includes('No findings.'));
    assert.ok(!oldHost.textContent.includes("Open the critic's thread"), 'a roomless answer invented a link');
  } finally { render(null, oldHost); oldHost.remove(); }
  const failed = mount(html`<${ToolRow} item=${review({ id: 'cr-open-fail', output: answer({ status: 'failed', error: 'the provider is down' }) })} />`);
  try {
    assert.ok(failed.textContent.includes('no review'));
    failed.querySelector('button').click();
    await sleep(30);
    assert.ok(failed.textContent.includes('the provider is down'));
  } finally { render(null, failed); failed.remove(); }
});

// #460 follow-up: the card reads in the order it happened — what the critic
// was sent, then the review — so the request never sits under its answer.
test('an open critic card shows the sent message before the review', async () => {
  const item = review({
    id: 'cr-order',
    input: JSON.stringify({ checkpoint: 'plan', message: 'Plan: add greeting.py with tests' }),
    output: answer({ status: 'completed', critique: '### [major] Missing edge case\n\nThe empty name is not handled.' }),
  });
  const host = mount(html`<${ToolRow} item=${item} />`);
  try {
    host.querySelector('button').click();
    await sleep(30);
    const text = host.textContent;
    const sent = text.indexOf('Sent to the critic');
    const reviewHead = text.indexOf('Review · ');
    const message = text.indexOf('Plan: add greeting.py with tests');
    const critique = text.indexOf('Missing edge case');
    assert.ok(sent !== -1 && reviewHead !== -1 && message !== -1 && critique !== -1, `card text = ${text}`);
    assert.ok(sent < reviewHead, '"Sent to the critic" must come before "Review · "');
    assert.ok(sent < message && message < critique, 'the sent message must come before the critique');
  } finally { render(null, host); host.remove(); }
});

// #548: the critic card exposes the same stored output the generic tool
// card does — the side path's report JSON, tool calls and all — while the
// review itself stays readable above it. The report's tool trail also
// renders as a visible Activity list above the clipped raw Output, for
// every fusion side tool name, in the order the server sent it.
const sortKeys = (v) => {
  if (Array.isArray(v)) return v.map(sortKeys);
  if (v && typeof v === 'object') {
    return Object.fromEntries(Object.keys(v).sort().map((k) => [k, sortKeys(v[k])]));
  }
  return v;
};
// jsonResult marshals MarshalIndent(v, "", " "): one-space indent and Go's
// sorted map keys — so the calls array sits before the metadata that
// follows it (next, runtime, status).
const goJSON = (o) => JSON.stringify(sortKeys(o), null, ' ');
const report = (o) => goJSON({ checkpoint: 'plan', runtime: 'model p/m', ...o });
const sideReport = (o) => goJSON({ runtime: 'model p/m', sidekick: { id: 'c_side548', label: 'fixer', title: 'Side hands' }, ...o });
const openCard = async (host) => {
  host.querySelector('button').click();
  await sleep(30);
};
const sectionLabeled = (host, label) => [...host.querySelectorAll('section')].find((s) => {
  const head = s.querySelector('div');
  return head && head.textContent === label;
});
const outputSection = (host) => sectionLabeled(host, 'Output');
const activitySection = (host) => sectionLabeled(host, 'Activity');
const reviewSection = (host) => [...host.querySelectorAll('section')].find((s) => {
  const head = s.querySelector('div');
  return head && head.textContent.startsWith('Review');
});
const sideItem = (over) => ({ id: over.id, kind: 'tool', name: 'sidekick', input: JSON.stringify({ message: 'do it' }), output: '', status: 'settled', ...over });

test('a running fusion call lists its observed tool calls in Activity above the raw output, every side name', async () => {
  const calls = [
    { name: 'read_file', description: 'fusion.go', status: 'completed' },
    { name: 'exec', description: 'go test ./...', status: 'pending' },
  ];
  const criticOut = report({ status: 'running', recentToolCalls: calls, activity: 'tool_calls_observed', critic: { id: 'c_critic548', title: 'Critic' } });
  const sideOut = sideReport({ status: 'running', recentToolCalls: calls, activity: 'tool_calls_observed' });
  const cases = [
    [review({ id: 'cr-live', name: 'critic', status: 'streaming', output: criticOut }), criticOut],
    [review({ id: 'cr-live-wait', name: 'critic_wait', status: 'requested', input: '{}', output: criticOut }), criticOut],
    [review({ id: 'cr-live-mcp', name: 'mcp__fusion__critic', status: 'streaming', output: criticOut }), criticOut],
    [review({ id: 'cr-live-mcp-wait', name: 'mcp__fusion__critic_wait', status: 'requested', input: '{}', output: criticOut }), criticOut],
    [sideItem({ id: 'sk-live', name: 'sidekick', status: 'streaming', output: sideOut }), sideOut],
    [sideItem({ id: 'sk-live-wait', name: 'sidekick_wait', status: 'requested', input: '{}', output: sideOut }), sideOut],
    [sideItem({ id: 'sk-live-mcp', name: 'mcp__fusion__sidekick', status: 'streaming', output: sideOut }), sideOut],
    [sideItem({ id: 'sk-live-mcp-wait', name: 'mcp__fusion__sidekick_wait', status: 'requested', input: '{}', output: sideOut }), sideOut],
  ];
  for (const [item] of cases) {
    const host = mount(html`<${ToolRow} item=${item} />`);
    try {
      await openCard(host);
      const act = activitySection(host);
      assert.ok(act, `${item.name}: no Activity section`);
      for (const c of calls) {
        assert.ok(act.textContent.includes(c.name) && act.textContent.includes(c.description) && act.textContent.includes(c.status),
          `${item.name}: call ${c.name} missing name/description/status`);
      }
      assert.ok(outputSection(host), `${item.name}: raw Output section missing`);
      // The calls are visible without touching the output's Show all.
      assert.ok(host.querySelector('button[aria-expanded="false"]'), `${item.name}: nothing left folded`);
    } finally { render(null, host); host.remove(); }
  }
});

test('a settled wait that returned while the side still runs shows every observed call, metadata and all', async () => {
  // A wait_window answer: the call settled, the report still says running,
  // and fields the server wrote after recentToolCalls follow it in the JSON.
  const waitOut = (key, next) => goJSON({
    activity: 'tool_calls_observed',
    checkpoint: 'plan',
    next,
    recentToolCalls: [
      { name: 'read_file', description: 'application/control/fusion.go', status: 'completed' },
      { name: 'exec', description: 'go test ./application/...', status: 'pending' },
      { name: 'grep', description: 'recentToolCalls', status: 'completed' },
    ],
    [key]: { id: 'c_side548', label: 'fixer', title: 'Side hands' },
    runtime: 'model p/m',
    status: 'running',
  });
  const cases = [
    [review({ id: 'cr-wait-settled', name: 'critic_wait', status: 'settled', input: '{}', output: waitOut('critic', 'The critic is still working (waited 30s of this call).') }), 'critic_wait'],
    [sideItem({ id: 'sk-wait-settled', name: 'sidekick_wait', status: 'settled', input: '{}', output: waitOut('sidekick', 'The sidekick is still working (waited 30s of this call).') }), 'sidekick_wait'],
    [review({ id: 'cr-wait-mcp', name: 'mcp__fusion__critic_wait', status: 'settled', input: '{}', output: waitOut('critic', 'The critic is still working (waited 30s of this call).') }), 'mcp__fusion__critic_wait'],
    [sideItem({ id: 'sk-wait-mcp', name: 'mcp__fusion__sidekick_wait', status: 'settled', input: '{}', output: waitOut('sidekick', 'The sidekick is still working (waited 30s of this call).') }), 'mcp__fusion__sidekick_wait'],
  ];
  for (const [item, name] of cases) {
    const host = mount(html`<${ToolRow} item=${item} />`);
    try {
      await openCard(host);
      const act = activitySection(host);
      assert.ok(act, `${name}: no Activity section`);
      for (const c of [
        ['read_file', 'application/control/fusion.go', 'completed'],
        ['exec', 'go test ./application/...', 'pending'],
        ['grep', 'recentToolCalls', 'completed'],
      ]) {
        for (const field of c) assert.ok(act.textContent.includes(field), `${name}: ${field} missing`);
      }
      // One expansion is enough: the folded Output clip is still folded.
      assert.ok(host.querySelector('button[aria-expanded="false"]'), `${name}: output was expanded for the calls to show`);
    } finally { render(null, host); host.remove(); }
  }
});

test('a failed fusion call lists its tool calls in Activity and keeps the error in the review', async () => {
  const calls = [
    { name: 'read_file', description: 'a.go', status: 'completed' },
    { name: 'exec', description: 'go build ./...', status: 'failed' },
    { name: 'grep', description: 'TODO', status: 'completed' },
  ];
  const criticHost = mount(html`<${ToolRow} item=${review({ id: 'cr-act-fail', output: report({ status: 'failed', error: 'the provider is down', toolCalls: calls }) })} />`);
  try {
    await openCard(criticHost);
    assert.ok(reviewSection(criticHost)?.textContent.includes('the provider is down'), 'the error is not visible on first expansion');
    const act = activitySection(criticHost);
    assert.ok(act, 'critic: no Activity section');
    for (const c of calls) {
      assert.ok(act.textContent.includes(c.name) && act.textContent.includes(c.description) && act.textContent.includes(c.status), `critic: ${c.name} incomplete`);
    }
    assert.ok(outputSection(criticHost)?.textContent.includes('"error"'), 'critic: raw output not accessible');
  } finally { render(null, criticHost); criticHost.remove(); }
  const sideHost = mount(html`<${ToolRow} item=${sideItem({ id: 'sk-act-fail', name: 'sidekick', output: sideReport({ status: 'failed', error: 'the workspace driver refused', toolCalls: calls }) })} />`);
  try {
    await openCard(sideHost);
    const act = activitySection(sideHost);
    assert.ok(act, 'sidekick: no Activity section');
    for (const c of calls) assert.ok(act.textContent.includes(c.name), `sidekick: ${c.name} missing`);
    assert.ok(outputSection(sideHost), 'sidekick: raw Output section missing');
  } finally { render(null, sideHost); sideHost.remove(); }
});

test('a stopped fusion call retains its tool calls in Activity', async () => {
  const stopped = report({
    status: 'stopped',
    toolCalls: [
      { name: 'read_file', description: 'b.go', status: 'completed' },
      { name: 'exec', description: 'go vet ./...', status: 'pending' },
    ],
  });
  const host = mount(html`<${ToolRow} item=${review({ id: 'cr-act-stop', output: stopped })} />`);
  try {
    await openCard(host);
    const act = activitySection(host);
    assert.ok(act, 'no Activity section');
    assert.ok(act.textContent.includes('read_file') && act.textContent.includes('b.go'), 'first call missing');
    assert.ok(act.textContent.includes('exec') && act.textContent.includes('go vet ./...'), 'second call missing');
    assert.ok(outputSection(host), 'raw Output section missing');
  } finally { render(null, host); host.remove(); }
});

test('a completed critic card keeps the Markdown critique, the thread link, and the stored output — and no Activity', async () => {
  const item = review({ id: 'cr-out-done', output: answer({ status: 'completed', critique: '### [major] Stale cache\n\n- **Where:** a.go:3' }) });
  const host = mount(html`<${ToolRow} item=${item} />`);
  try {
    await openCard(host);
    assert.ok(host.querySelector('h3')?.textContent.includes('[major] Stale cache'), 'critique is not rendered');
    assert.ok([...host.querySelectorAll('a')].some((a) => a.getAttribute('href') === '#/c/c_critic'), 'thread link missing');
    const out = outputSection(host);
    assert.ok(out?.textContent.includes('"critique"'), 'the stored output is not shown');
    assert.equal(activitySection(host), undefined, 'a report without calls invented an Activity section');
  } finally { render(null, host); host.remove(); }
});

test('empty, call-free, and non-side outputs get no Activity section', async () => {
  // A running report whose recentToolCalls is empty says no tool activity
  // was observed — the client must not invent calls for it.
  const quiet = report({ status: 'running', recentToolCalls: [], activity: 'no_tool_calls_yet' });
  const host = mount(html`<${ToolRow} item=${review({ id: 'cr-act-none', status: 'streaming', output: quiet })} />`);
  try {
    await openCard(host);
    assert.equal(activitySection(host), undefined, 'empty recentToolCalls produced an Activity section');
    assert.ok(outputSection(host), 'raw Output section missing');
  } finally { render(null, host); host.remove(); }
  // The Activity list belongs to fusion side tools only: another tool whose
  // output happens to carry a toolCalls key does not get one.
  const exec = { id: 'exec-act-none', kind: 'tool', name: 'exec', input: '{}', status: 'settled', output: goJSON({ toolCalls: [{ name: 'x', description: 'y', status: 'completed' }] }) };
  const execHost = mount(html`<${ToolRow} item=${exec} />`);
  try {
    await openCard(execHost);
    assert.equal(activitySection(execHost), undefined, 'a non-side tool got an Activity section');
  } finally { render(null, execHost); execHost.remove(); }
});

test('a critic card with no output yet says so, and a plain-text refusal shows once in Output', async () => {
  const waiting = mount(html`<${ToolRow} item=${review({ id: 'cr-out-empty', status: 'requested', output: '' })} />`);
  try {
    await openCard(waiting);
    const out = outputSection(waiting);
    assert.ok(out?.textContent.includes('Waiting for output…'), `empty output fallback = ${out?.textContent}`);
  } finally { render(null, waiting); waiting.remove(); }
  const refused = mount(html`<${ToolRow} item=${review({ id: 'cr-out-raw', status: 'failed', output: 'error 409: the side is busy' })} />`);
  try {
    await openCard(refused);
    const out = outputSection(refused);
    assert.ok(out?.textContent.includes('error 409: the side is busy'), 'the raw answer is not accessible');
    // The refusal is not a review: no Review section, no misleading empty
    // fallback — the raw answer shows once, in Output.
    assert.equal(reviewSection(refused), undefined, 'a refusal grew a Review section');
    assert.ok(!refused.textContent.includes('No result recorded.'), 'the refusal card claims no result was recorded');
    assert.ok(refused.textContent.includes('Sent to the critic'), 'the sent message was dropped with the review');
    assert.equal((refused.textContent.match(/error 409: the side is busy/g) || []).length, 1, 'the refusal shows more than once');
  } finally { render(null, refused); refused.remove(); }
});

test('a generic tool card and a critic card share the same Output section', async () => {
  const tool = {
    id: 'tool-gen-out', kind: 'tool', name: 'exec',
    input: JSON.stringify({ command: 'go test ./...' }),
    output: 'ok  package\n(exit 0, 1.2s)',
    status: 'settled',
  };
  const host = mount(html`<${ToolRow} item=${tool} />`);
  try {
    await openCard(host);
    const out = outputSection(host);
    assert.ok(out, 'generic card lost its Output section');
    assert.ok(out.textContent.includes('ok  package'), 'output body missing');
    assert.ok(!out.textContent.includes('(exit 0, 1.2s)'), 'the status line leaked into the body');
  } finally { render(null, host); host.remove(); }
});

// #540: while a native sidekick call runs there is no output yet, so the row
// named the room by its id's tail. The peer record the tray already fetched
// carries the label — once it lands, the same card re-renders with @label.
test('a running sidekick call shows the peer label once its record loads, before the result', async () => {
  mockApi({
    'GET /api/conversations/c_side540': () => ({ id: 'c_side540', label: 'lead-sidekick', title: 'Side hands', sidekickOf: 'c_lead540' }),
  });
  const lead = { id: 'c_lead540', info: { id: 'c_lead540', fusionId: 'f1', sidekickId: 'c_side540' } };
  state.rooms.c_lead540 = lead;
  const item = { id: 'tool-side-540', kind: 'tool', name: 'sidekick', input: '{"message":"do it"}', output: '', status: 'streaming' };
  const vnode = () => html`<${ToolRow} item=${item} room=${lead} />`;
  const host = mount(vnode());
  try {
    // No peer record yet: the id's tail is all the row can honestly show.
    assert.ok(host.textContent.includes('@ide540'), `before peer: ${host.textContent}`);
    assert.ok(!host.textContent.includes('lead-sidekick'));
    // The tray's own read lands mid-call; the card re-renders with the label.
    await chat.loadSide(lead, 'sidekick');
    render(vnode(), host);
    await sleep(20);
    assert.ok(host.textContent.includes('@lead-sidekick'), `after peer: ${host.textContent}`);
    assert.ok(host.textContent.includes('Side hands'));
    // The settled answer keeps the same name — canonical output, not the cache.
    const done = { ...item, id: 'tool-side-540-done', output: JSON.stringify({ status: 'completed', sidekick: { id: 'c_side540', label: 'lead-sidekick', title: 'Side hands' } }), status: 'settled' };
    const doneHost = mount(html`<${ToolRow} item=${done} room=${lead} />`);
    try {
      assert.ok(doneHost.textContent.includes('@lead-sidekick'), `done: ${doneHost.textContent}`);
    } finally { render(null, doneHost); doneHost.remove(); }
  } finally {
    render(null, host);
    host.remove();
    delete state.rooms.c_lead540;
  }
});

// #548 follow-up: a message-carrying input reads as the message, remaining
// arguments keep their own heading, and copy still carries the raw input;
// a settled JSON output indents for reading while copy keeps the stored
// text. Node's navigator is getter-only — defineProperty hands the code a
// clipboard, the way diagram-preview.test.mjs does.
const inputSection = (host, name = 'sidekick') => sectionLabeled(host, `Input · ${name}`);
const withClipboard = async (fn) => {
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  const writes = [];
  Object.defineProperty(globalThis, 'navigator', {
    value: { clipboard: { writeText: (t) => { writes.push(t); return Promise.resolve(); } } },
    configurable: true,
  });
  try { await fn(writes); } finally {
    if (navDesc) Object.defineProperty(globalThis, 'navigator', navDesc);
    else delete globalThis.navigator;
  }
};
const copyButton = (section) => section?.querySelector('button[aria-label="Copy"]');

test('a message-only input reads as plain text and copy keeps the raw JSON', async () => {
  const raw = '{"message":"Run checks"}';
  const host = mount(html`<${ToolRow} item=${sideItem({ id: 'in-msg', input: raw, status: 'settled' })} />`);
  try {
    await openCard(host);
    const sec = inputSection(host);
    assert.ok(sec, 'input section missing');
    assert.ok(sec.textContent.includes('Run checks'), `the message text is not shown: ${sec.textContent}`);
    assert.ok(!sec.textContent.includes('"message"'), 'the JSON wrapper leaked into the input');
    assert.ok(!sec.textContent.includes('Other arguments'), 'a message-only input grew Other arguments');
    await withClipboard(async (writes) => {
      copyButton(sec)?.click();
      await sleep(10);
      assert.deepEqual(writes, [raw], `copy carried ${JSON.stringify(writes)}`);
    });
  } finally { render(null, host); host.remove(); }
});

test('other arguments show the whole input losslessly under their own heading', async () => {
  const raw = '{"message":"Run checks","wait":false,"retries":2}';
  const host = mount(html`<${ToolRow} item=${sideItem({ id: 'in-msg-args', input: raw, status: 'settled' })} />`);
  try {
    await openCard(host);
    const sec = inputSection(host);
    assert.ok(sec, 'input section missing');
    assert.ok(sec.textContent.includes('Run checks'), 'the message text is not shown');
    assert.ok(sec.textContent.includes('Other arguments'), 'the other-arguments heading is missing');
    // The dump is the entire original input — message included — so no
    // token can be lost the way a reserialized subset would lose them.
    for (const want of ['"message": "Run checks"', '"wait": false', '"retries": 2']) {
      assert.ok(sec.textContent.includes(want), `${want} missing from ${sec.textContent}`);
    }
    await withClipboard(async (writes) => {
      copyButton(sec)?.click();
      await sleep(10);
      assert.deepEqual(writes, [raw], `copy carried ${JSON.stringify(writes)}`);
    });
  } finally { render(null, host); host.remove(); }
});

test('a repeated message key or lossy numbers dump the input verbatim, never reserialized', async () => {
  // JSON.stringify cannot keep duplicate keys or the spellings of huge and
  // overflowing numbers — the card must show the stored text instead.
  const raw = '{"message":"first","message":"second","big":9007199254740993,"huge":1e400,"neg":-0,"exp":1.5e-7}';
  const host = mount(html`<${ToolRow} item=${sideItem({ id: 'in-msg-dup', input: raw, status: 'settled' })} />`);
  try {
    await openCard(host);
    const sec = inputSection(host);
    assert.ok(sec, 'input section missing');
    assert.ok(sec.textContent.includes('Other arguments'), 'the lossless dump is missing');
    for (const want of ['"message": "first"', '"message": "second"', '9007199254740993', '1e400', '-0', '1.5e-7']) {
      assert.ok(sec.textContent.includes(want), `${want} missing from ${sec.textContent}`);
    }
    await withClipboard(async (writes) => {
      copyButton(sec)?.click();
      await sleep(10);
      assert.deepEqual(writes, [raw], `copy carried ${JSON.stringify(writes)}`);
    });
  } finally { render(null, host); host.remove(); }
  // An escaped key that unescapes to "message" is still the one member.
  const esc = mount(html`<${ToolRow} item=${sideItem({ id: 'in-msg-esc', input: '{"mes\\u0073age":"hi"}', status: 'settled' })} />`);
  try {
    await openCard(esc);
    const sec = inputSection(esc);
    assert.ok(sec?.textContent.includes('hi'), 'the escaped-key message is not readable');
    assert.ok(!sec.textContent.includes('Other arguments'), 'a lone escaped message key grew the dump');
  } finally { render(null, esc); esc.remove(); }
});

test('deeply nested input and output never throw and keep the raw text accessible', async () => {
  const deep = '['.repeat(17000) + ']'.repeat(17000);
  // Output: whatever the parser makes of it, the stored text stays reachable.
  const outHost = mount(html`<${ToolRow} item=${sideItem({ id: 'out-deep', input: '{"message":"m"}', output: deep, status: 'settled' })} />`);
  try {
    await openCard(outHost);
    const pre = outputSection(outHost)?.querySelector('pre');
    assert.ok(pre?.textContent.includes('[[['), 'the deep output lost its raw text');
  } finally { render(null, outHost); outHost.remove(); }
  // Input: a message beside a deep value — the dump falls back to the raw
  // input when the indent would exceed the cap (or the parse refuses it).
  const inHost = mount(html`<${ToolRow} item=${sideItem({ id: 'in-deep', input: `{"message":"m","deep":${deep}}`, status: 'settled', output: '' })} />`);
  try {
    await openCard(inHost);
    const sec = inputSection(inHost);
    assert.ok(sec, 'input section missing');
    assert.ok(sec.textContent.includes('"deep"'), 'the deep input lost its raw text');
  } finally { render(null, inHost); inHost.remove(); }
});

test('inputs without a string message keep the JSON view; malformed and empty stay honest', async () => {
  const cases = [
    // No message key: the whole input stays one readable JSON block.
    ['in-plain', '{"foo":1}', '"foo": 1', false],
    // A non-string message is not a brief: the raw object still renders.
    ['in-num-msg', '{"message":42}', '"message": 42', false],
    // An array input is not a brief either.
    ['in-arr', '[1,2]', '"message"', true],
    // Partial JSON while streaming: shown exactly as it arrived.
    ['in-partial', '{"message": "cut', '{"message": "cut', false],
  ];
  for (const [id, input, want, absent] of cases) {
    const host = mount(html`<${ToolRow} item=${sideItem({ id, input, status: 'settled', output: '' })} />`);
    try {
      await openCard(host);
      const sec = inputSection(host);
      assert.ok(sec, `${id}: input section missing`);
      if (absent) {
        assert.ok(!sec.textContent.includes(want), `${id}: unexpected ${want}`);
      } else {
        assert.ok(sec.textContent.includes(want), `${id}: ${want} missing from ${sec.textContent}`);
      }
      assert.ok(!sec.textContent.includes('Other arguments'), `${id}: grew Other arguments`);
    } finally { render(null, host); host.remove(); }
  }
  // An empty message is still a message: the card renders, nothing invented.
  const empty = mount(html`<${ToolRow} item=${sideItem({ id: 'in-empty-msg', input: '{"message":""}', status: 'settled', output: '' })} />`);
  try {
    await openCard(empty);
    const sec = inputSection(empty);
    assert.ok(sec, 'empty-message input section missing');
    assert.ok(!sec.textContent.includes('Other arguments'), 'empty message grew Other arguments');
    await withClipboard(async (writes) => {
      copyButton(sec)?.click();
      await sleep(10);
      assert.deepEqual(writes, ['{"message":""}'], `copy carried ${JSON.stringify(writes)}`);
    });
  } finally { render(null, empty); empty.remove(); }
  // A long message clips like any long input.
  const long = mount(html`<${ToolRow} item=${sideItem({ id: 'in-long-msg', input: JSON.stringify({ message: 'word '.repeat(300) }), status: 'settled', output: '' })} />`);
  try {
    await openCard(long);
    assert.ok(expandBtn(long), 'a long message lost its clip control');
  } finally { render(null, long); long.remove(); }
});

test('a settled JSON output indents objects and arrays without touching a token, on critic and sidekick cards', async () => {
  // Hand-built compact JSON: duplicate keys, a huge integer, escapes —
  // none of which a parse-and-reserialize would keep.
  const raw = '{"a":1,"a":2,"big":9007199254740993,"esc":"x\\ny \\"q\\"","e":{},"ea":[]}';
  for (const item of [
    sideItem({ id: 'out-json-sk', output: raw, status: 'settled' }),
    review({ id: 'out-json-cr', output: raw }),
  ]) {
    const host = mount(html`<${ToolRow} item=${item} />`);
    try {
      await openCard(host);
      const out = outputSection(host);
      assert.ok(out, `${item.name}: no Output section`);
      const pre = out.querySelector('pre');
      assert.ok(pre, `${item.name}: output is not rendered as text`);
      for (const want of ['  "a": 1', '  "a": 2', '9007199254740993', 'x\\ny', '\\"q\\"', '"e": {}', '"ea": []']) {
        assert.ok(pre.textContent.includes(want), `${item.name}: ${want} missing from ${pre.textContent}`);
      }
      await withClipboard(async (writes) => {
        copyButton(out)?.click();
        await sleep(10);
        assert.deepEqual(writes, [raw], `${item.name}: copy carried ${JSON.stringify(writes)}`);
      });
    } finally { render(null, host); host.remove(); }
  }
  const arrHost = mount(html`<${ToolRow} item=${sideItem({ id: 'out-json-arr', output: '[1,{"b":2},[3],"s t"]', status: 'settled' })} />`);
  try {
    await openCard(arrHost);
    const pre = outputSection(arrHost)?.querySelector('pre');
    assert.ok(pre?.textContent.includes('  "b": 2'), `array not indented: ${pre?.textContent}`);
    assert.ok(pre.textContent.includes('"s t"'), 'a spaced string lost its content');
  } finally { render(null, arrHost); arrHost.remove(); }
});

test('non-documents, primitives, and partial JSON keep the original output text', async () => {
  const cases = [
    ['"just a string"', '"just a string"'],
    ['42', '42'],
    ['true', 'true'],
    ['{"cut":', '{"cut":'],
    ['plain text output', 'plain text output'],
  ];
  for (const [output, want] of cases) {
    const host = mount(html`<${ToolRow} item=${sideItem({ id: `out-raw-${output.slice(0, 8)}`, output, status: 'settled' })} />`);
    try {
      await openCard(host);
      const pre = outputSection(host)?.querySelector('pre');
      assert.ok(pre?.textContent.includes(want), `${output}: original text missing`);
      assert.ok(!pre.textContent.includes('\n  "'), `${output}: was re-indented`);
    } finally { render(null, host); host.remove(); }
  }
});

test('a long settled JSON reads head-first while a running call keeps the tail', async () => {
  const obj = { alpha: 'A' };
  for (let i = 0; i < 15; i++) obj[`k${i}`] = i;
  obj.omega = 'Z';
  const raw = JSON.stringify(obj);
  const settled = mount(html`<${ToolRow} item=${sideItem({ id: 'out-head', output: raw, status: 'settled' })} />`);
  try {
    await openCard(settled);
    const pre = outputSection(settled)?.querySelector('pre');
    assert.ok(pre.textContent.includes('"alpha"'), 'the head of a settled JSON is not visible folded');
    assert.ok(!pre.textContent.includes('"omega"'), 'the tail of a settled JSON showed before expanding');
    expandBtn(settled)?.click();
    await sleep(20);
    assert.ok(outputSection(settled).querySelector('pre').textContent.includes('"omega"'), 'Show all did not reveal the tail');
  } finally { render(null, settled); settled.remove(); }
  // A running call keeps the stored text tail-first: feed it the multi-line
  // document the server actually stores, so the fold has lines to slice.
  const running = mount(html`<${ToolRow} item=${sideItem({ id: 'out-tail', output: JSON.stringify(obj, null, ' '), status: 'streaming' })} />`);
  try {
    await openCard(running);
    const pre = outputSection(running)?.querySelector('pre');
    assert.ok(pre.textContent.includes('"omega"'), 'a running call lost its tail');
    assert.ok(!pre.textContent.includes('"alpha"'), 'a running call showed the head instead');
  } finally { render(null, running); running.remove(); }
});

// #548 follow-up: a complete JSON document gets highlight.js colors through
// the existing Clip lang machinery — settled reads indented head-first,
// running keeps the stored tail; partial and plain text stay plain.
test('a complete JSON output is highlighted on critic and sidekick cards, HTML-like text stays text', async () => {
  const raw = '{"note":"<img src=x onerror=alert(1)> <b>bold</b>","n":1}';
  for (const item of [
    sideItem({ id: 'hl-sk', output: raw, status: 'settled' }),
    review({ id: 'hl-cr', output: raw }),
  ]) {
    const host = mount(html`<${ToolRow} item=${item} />`);
    try {
      await openCard(host);
      const pre = outputSection(host)?.querySelector('pre');
      assert.ok(pre, `${item.name}: no output pre`);
      assert.ok(pre.querySelector('.hljs-attr'), `${item.name}: JSON key not highlighted`);
      assert.ok(pre.querySelector('.hljs-string'), `${item.name}: JSON string not highlighted`);
      assert.ok(pre.querySelector('.hljs-number'), `${item.name}: JSON number not highlighted`);
      // hljs escapes markup: the HTML-like string is text, never an element.
      assert.equal(pre.querySelector('img'), null, `${item.name}: markup became an element`);
      assert.equal(pre.querySelector('b'), null, `${item.name}: markup became an element`);
      assert.ok(pre.textContent.includes('<img src=x onerror=alert(1)>'), `${item.name}: the string lost its text`);
      await withClipboard(async (writes) => {
        copyButton(outputSection(host))?.click();
        await sleep(10);
        assert.deepEqual(writes, [raw], `${item.name}: copy carried ${JSON.stringify(writes)}`);
      });
    } finally { render(null, host); host.remove(); }
  }
  const arrHost = mount(html`<${ToolRow} item=${sideItem({ id: 'hl-arr', output: '[1,{"b":"two"}]', status: 'settled' })} />`);
  try {
    await openCard(arrHost);
    const pre = outputSection(arrHost)?.querySelector('pre');
    assert.ok(pre?.querySelector('.hljs-punctuation'), 'array output not highlighted');
    assert.ok(pre.textContent.includes('  "b": "two"'), 'array not indented');
  } finally { render(null, arrHost); arrHost.remove(); }
});

test('malformed, partial, and plain output stay unhighlighted; a running JSON call highlights but keeps its tail', async () => {
  const cases = [
    ['hl-bad', '{"cut":', 'settled'],
    ['hl-partial', '{"a": [1,', 'streaming'],
    ['hl-plain', 'plain text output', 'settled'],
    ['hl-prim', '42', 'settled'],
  ];
  for (const [id, output, status] of cases) {
    const host = mount(html`<${ToolRow} item=${sideItem({ id, output, status })} />`);
    try {
      await openCard(host);
      const pre = outputSection(host)?.querySelector('pre');
      assert.ok(pre, `${id}: no output pre`);
      assert.equal(pre.querySelector('.hljs-attr'), null, `${id}: partial/plain text got JSON highlighting`);
    } finally { render(null, host); host.remove(); }
  }
  // A running call whose whole current body is valid JSON: the stored text
  // stays tail-first, but it still gets the JSON colors.
  const obj = { alpha: 'A' };
  for (let i = 0; i < 15; i++) obj[`k${i}`] = i;
  obj.omega = 'Z';
  const running = mount(html`<${ToolRow} item=${sideItem({ id: 'hl-run', output: JSON.stringify(obj, null, ' '), status: 'streaming' })} />`);
  try {
    await openCard(running);
    const pre = outputSection(running)?.querySelector('pre');
    assert.ok(pre?.querySelector('.hljs-attr'), 'running valid JSON lost its highlighting');
    assert.ok(pre.textContent.includes('"omega"'), 'running call lost its tail');
    assert.ok(!pre.textContent.includes('"alpha"'), 'running call showed the head instead');
  } finally { render(null, running); running.remove(); }
});

// The card's family modules render what they always did: a shell call reads
// as its command with stdin and working directory, and a room tool names its
// thread — three names inline, the rest counted, every one linked.
test('a shell call shows its command, stdin marker, and working directory', async () => {
  const item = {
    id: 'sh-cmd', kind: 'tool', name: 'exec', status: 'settled',
    input: JSON.stringify({ command: 'make test', stdin: 'y\n' }),
    output: 'ok\n(exit 0, 1.2s)',
  };
  const host = mount(html`<${ToolRow} item=${item} cwd="/srv/app" />`);
  try {
    await openCard(host);
    const sec = [...host.querySelectorAll('section')].find((s) => s.querySelector('div')?.textContent === 'Command in /srv/app');
    assert.ok(sec, `no Command-in section: ${host.textContent}`);
    const pre = sec.querySelector('pre');
    assert.ok(pre.textContent.includes('make test'), 'command missing');
    assert.ok(pre.textContent.includes('# stdin:'), 'stdin marker missing');
    assert.ok(pre.textContent.includes('y'), 'stdin content missing');
    assert.ok(!pre.textContent.includes('"command"'), 'the raw JSON arguments leaked into the command view');
    assert.ok(sec.querySelector('code'), 'the bash command lost its highlighting');
  } finally { render(null, host); host.remove(); }
});

test('a room tool row names its thread, and a search counts names past three', async () => {
  const sent = {
    id: 'rm-send', kind: 'tool', name: 'conversation_send', status: 'settled',
    input: JSON.stringify({ conversationId: 'c_DEST123456', text: 'hi' }),
    output: JSON.stringify({ thread: { id: 'c_DEST123456', label: 'fixer', title: 'Side hands' } }),
  };
  const host = mount(html`<${ToolRow} item=${sent} />`);
  try {
    await openCard(host);
    assert.ok(host.textContent.includes('@fixer'), `label missing: ${host.textContent}`);
    assert.ok(host.textContent.includes('“Side hands”'), `title missing: ${host.textContent}`);
    const threadSec = [...host.querySelectorAll('section')].find((s) => s.querySelector('div')?.textContent === 'Thread');
    assert.ok(threadSec, 'no Thread section');
    const link = threadSec.querySelector('a');
    assert.equal(link?.getAttribute('href'), '#/c/c_DEST123456', 'thread link href');
    assert.ok(link.textContent.includes('@fixer'), 'thread link lost the label');
  } finally { render(null, host); host.remove(); }

  const hits = [1, 2, 3, 4].map((i) => ({ threadId: `c_HIT${i}ROOMID`, label: `room${i}`, title: '' }));
  const search = {
    id: 'rm-search', kind: 'tool', name: 'conversation_search', status: 'settled',
    input: JSON.stringify({ query: 'prepend scroll' }),
    output: JSON.stringify({ hits }),
  };
  const sHost = mount(html`<${ToolRow} item=${search} />`);
  try {
    await openCard(sHost);
    assert.ok(sHost.querySelector('button').textContent.includes('@room1') && sHost.querySelector('button').textContent.includes('@room3'), `first names missing: ${sHost.textContent}`);
    assert.ok(!sHost.querySelector('button').textContent.includes('@room4'), 'the fourth name rendered inline');
    assert.ok(sHost.textContent.includes('+1 more'), `overflow count missing: ${sHost.textContent}`);
    const threads = [...sHost.querySelectorAll('section')].find((s) => s.querySelector('div')?.textContent === 'Threads');
    assert.ok(threads, 'no Threads section');
    assert.equal(threads.querySelectorAll('a').length, 4, 'every hit keeps its thread link');
  } finally { render(null, sHost); sHost.remove(); }
});
