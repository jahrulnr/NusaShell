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
const { Clip, SubagentCard, ToolRow, clipLong, CLIP_LINES, CLIP_CHARS } = await import('../components/toolcard.js');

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
    assert.ok(!host.textContent.includes('"critique"'), 'raw JSON leaked');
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
