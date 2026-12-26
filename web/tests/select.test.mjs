// The Select's resync is what a refused pick depends on: slim-select marks
// the choice at once, so when the server keeps the old value the control
// must be pushed back onto it — and `value` never moved to ask for that.
import { sleep } from './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { selectResync, Select } from '../components/ui.js';
import { installDOM, doc, Ev } from './dom.mjs';
import { html, render } from '/vendor/preact/htm-preact.mjs';

const OPTS = [
  { value: 'accept-edits', text: 'Code' },
  { value: 'bypass', text: 'Bypass permissions' },
];

const harness = () => {
  const el = { _value: undefined, _data: undefined };
  const pushed = [];
  const ss = { setData: (d) => pushed.push(d) };
  const selected = () => pushed.at(-1)?.find((o) => o.selected)?.value;
  return { el, ss, pushed, selected };
};

test('a refused pick is pushed back onto the value the server kept', () => {
  const { el, ss, selected } = harness();
  // The mount push marks the stored value.
  selectResync(el, ss, 'accept-edits', OPTS);
  assert.equal(selected(), 'accept-edits');
  // slim-select's afterChange marks the pick before the answer comes back.
  el._value = 'bypass';
  // The PUT is refused: `value` stays accept-edits and the props' deps never
  // moved — divergence alone has to ask for the push.
  assert.equal(selectResync(el, ss, 'accept-edits', OPTS), true);
  assert.equal(selected(), 'accept-edits', 'the control shows the stored value, not the failed pick');
  assert.equal(el._value, 'accept-edits');
});

test('a value that actually changed still syncs, and an accepted pick costs no push', () => {
  const { el, ss, pushed, selected } = harness();
  selectResync(el, ss, 'accept-edits', OPTS);
  // An external change — another tab, a server answer — still reaches the display.
  assert.equal(selectResync(el, ss, 'bypass', OPTS), true);
  assert.equal(selected(), 'bypass');
  // The owner picks bypass and the server takes it: value arrives at what
  // slim-select already shows; pushing again would be churn.
  pushed.length = 0;
  el._value = 'bypass';
  assert.equal(selectResync(el, ss, 'bypass', OPTS), false);
  assert.equal(pushed.length, 0);
});

test('a steady control does not rewrite itself every render', () => {
  const { el, ss, pushed } = harness();
  selectResync(el, ss, 'accept-edits', OPTS);
  pushed.length = 0;
  for (let i = 0; i < 5; i++) assert.equal(selectResync(el, ss, 'accept-edits', OPTS), false);
  assert.equal(pushed.length, 0, 'renders with no divergence push nothing');
  // ...but a new option list is a real change and does push.
  assert.equal(selectResync(el, ss, 'accept-edits', [...OPTS, { value: 'plan', text: 'Plan' }]), true);
});

test('grouped options mark the stored value inside their group', () => {
  const { el, ss, pushed } = harness();
  const grouped = [{ label: 'Session', options: OPTS }];
  el._value = 'bypass';
  selectResync(el, ss, 'accept-edits', grouped);
  const flat = pushed.at(-1).flatMap((e) => e.options || [e]);
  assert.equal(flat.find((o) => o.selected)?.value, 'accept-edits');
});

test('an option search field reaches slim-select as data.search', () => {
  const { el, ss, pushed } = harness();
  selectResync(el, ss, 'a', [
    { value: 'a', text: 'TypeSafe: Jev 1.13', search: 'typesafe/jev-1.13' },
    { value: 'b', text: 'Plain' },
  ]);
  const [withSearch, without] = pushed.at(-1);
  assert.deepEqual(withSearch.data, { search: 'typesafe/jev-1.13' });
  assert.equal('data' in without, false, 'an option without search pushes no data');
});

// The Select's searchFilter is what makes a model id findable: the query's
// every word must appear in the option text plus the raw id carried as
// data.search. slim-select reads the filter from the events it is given.
globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
const inViewRect = (el) => {
  el.getBoundingClientRect = () => ({ top: 10, bottom: 30, left: 0, right: 100, width: 100, height: 20 });
};

test('an open list survives a scroll of an element that does not hold the select', async () => {
  const restore = installDOM();
  const holder = doc.createElement('div');
  holder.style.overflow = 'auto';
  holder.style.height = '100px';
  holder.style.height = '400px';
  const pane = doc.createElement('div');
  doc.body.appendChild(holder);
  doc.body.appendChild(pane);
  try {
    render(html`<${Select} label="Status" value="a" onChange=${() => {}}
      options=${[{ value: 'a', text: 'Open' }, { value: 'b', text: 'Done' }]} />`, pane);
    const slim = await (async () => {
      for (let i = 0; i < 100; i++) {
        await sleep(10);
        const s = pane.querySelector('select')?._slim;
        if (s) return s;
      }
      return null;
    })();
    assert.ok(slim, 'slim-select did not mount');
    inViewRect(pane.querySelector('select'));
    slim.open();
    assert.equal(slim.settings.isOpen, true);
    holder.scrollTop = 40;
    holder.dispatchEvent(new Ev('scroll', { bubbles: true }));
    assert.equal(slim.settings.isOpen, true, 'a foreign scroll closed the list');
    assert.equal(slim.moveCalls, 0, 'a foreign scroll moved the list');
  } finally {
    render(null, pane);
    pane.remove();
    holder.remove();
    restore();
  }
});

test('a scroll of an element that holds the select moves the list and keeps it open', async () => {
  const restore = installDOM();
  globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
  const holder = doc.createElement('div');
  holder.setAttribute('data-overflow-y', 'auto');
  holder.style.height = '100px';
  holder.getBoundingClientRect = () => ({ top: 0, bottom: 100, left: 0, right: 200, height: 100, width: 200 });
  const inner = doc.createElement('div');
  inner.style.height = '400px';
  holder.appendChild(inner);
  doc.body.appendChild(holder);
  try {
    render(html`<${Select} label="Status" value="a" onChange=${() => {}}
      options=${[{ value: 'a', text: 'Open' }]} />`, inner);
    const slim = await (async () => {
      for (let i = 0; i < 100; i++) {
        await sleep(10);
        const s = inner.querySelector('select')?._slim;
        if (s) return s;
      }
      return null;
    })();
    assert.ok(slim);
    inViewRect(inner.querySelector('select'));
    slim.open();
    holder.scrollTop = 12;
    holder.dispatchEvent(new Ev('scroll', { bubbles: true }));
    assert.equal(slim.settings.isOpen, true);
    assert.ok(slim.moveCalls >= 1, 'the list was not moved with its select');
  } finally {
    render(null, holder);
    holder.remove();
    restore();
  }
});

test('a scroll with the select outside the holding box closes the list', async () => {
  const restore = installDOM();
  globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
  globalThis.innerHeight = 200;
  const holder = doc.createElement('div');
  holder.setAttribute('data-overflow-y', 'auto');
  holder.getBoundingClientRect = () => ({ top: 0, bottom: 80, left: 0, right: 200, height: 80, width: 200 });
  const inner = doc.createElement('div');
  holder.appendChild(inner);
  doc.body.appendChild(holder);
  try {
    render(html`<${Select} label="Status" value="a" onChange=${() => {}}
      options=${[{ value: 'a', text: 'Open' }]} />`, inner);
    await sleep(20);
    const select = inner.querySelector('select');
    const slim = select?._slim;
    assert.ok(slim);
    select.getBoundingClientRect = () => ({ top: 300, bottom: 320, left: 0, right: 100, width: 100, height: 20 });
    slim.open();
    holder.dispatchEvent(new Ev('scroll', { bubbles: true }));
    assert.equal(slim.settings.isOpen, false, 'the list stayed open after the select left view');
  } finally {
    globalThis.innerHeight = 800;
    render(null, holder);
    holder.remove();
    restore();
  }
});

test('a parent re-render with new option objects keeps the list open', async () => {
  const restore = installDOM();
  globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  let opts = [{ value: 'a', text: 'One' }];
  try {
    render(html`<${Select} label="Status" value="a" onChange=${() => {}} options=${opts} />`, host);
    await sleep(20);
    const slim = host.querySelector('select')?._slim;
    assert.ok(slim);
    inViewRect(host.querySelector('select'));
    slim.open();
    opts = [{ value: 'a', text: 'One' }];
    render(html`<${Select} label="Status" value="a" onChange=${() => {}} options=${opts} />`, host);
    assert.equal(slim.settings.isOpen, true);
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});

test('a parent re-render after the value changes keeps the list open', async () => {
  const restore = installDOM();
  globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  let val = 'a';
  const opts = [{ value: 'a', text: 'One' }, { value: 'b', text: 'Two' }];
  try {
    render(html`<${Select} label="Status" value=${val} onChange=${(v) => { val = v; }} options=${opts} />`, host);
    await sleep(20);
    const slim = host.querySelector('select')?._slim;
    inViewRect(host.querySelector('select'));
    slim.open();
    val = 'b';
    render(html`<${Select} label="Status" value=${val} onChange=${(v) => { val = v; }} options=${opts} />`, host);
    assert.equal(slim.settings.isOpen, true);
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});

test('Escape in an open list closes the list and goes no further', async () => {
  const restore = installDOM();
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  let outer = 0;
  const escape = () => {
    const e = new Ev('keydown', { bubbles: true });
    e.key = 'Escape';
    host.querySelector('select').dispatchEvent(e);
  };
  try {
    render(html`<div onKeyDown=${() => { outer += 1; }}><${Select} label="Status" value="a" onChange=${() => {}} options=${[{ value: 'a', text: 'Open' }]} /></div>`, host);
    await sleep(20);
    const slim = host.querySelector('select')._slim;
    slim.open();
    escape();
    assert.equal(slim.settings.isOpen, false, 'Escape left the list open');
    assert.equal(outer, 0, 'the page around the list saw the Escape');
    escape();
    assert.equal(outer, 1, 'Escape with a closed list belongs to the page');
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});

test('a closed list does nothing on scroll', async () => {
  // effect-mounted slim-select
  const restore = installDOM();
  globalThis.getComputedStyle = (el) => ({ overflowY: el.getAttribute?.('data-overflow-y') || 'visible' });
  const holder = doc.createElement('div');
  doc.body.appendChild(holder);
  render(html`<${Select} label="Status" value="a" onChange=${() => {}}
    options=${[{ value: 'a', text: 'Open' }]} />`, holder);
  await sleep(20);
  const slim = holder.querySelector('select')?._slim;
  assert.ok(slim);
  inViewRect(holder.querySelector('select'));
  assert.equal(slim.settings.isOpen, false);
  slim.moveCalls = 0;
  holder.dispatchEvent(new Ev('scroll', { bubbles: true }));
  assert.equal(slim.moveCalls, 0);
  assert.equal(slim.settings.isOpen, false);
  render(null, holder);
  holder.remove();
  restore();
});

test('a mounted Select hands slim-select a searchFilter over text plus search data', async () => {
  const restore = installDOM();
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  try {
    render(html`<${Select} label="Model" search value="a" onChange=${() => {}}
      options=${[{ value: 'a', text: 'NVIDIA: Nemotron 3.5 Decision 8B (free)', search: 'nvidia/nemotron-3.5-decision-8b:free' }]} />`, host);
    let slim;
    for (let i = 0; i < 100 && !slim; i++) {
      await sleep(10);
      slim = host.querySelector('select')?._slim;
    }
    assert.ok(slim, 'the SlimSelect double never mounted');
    const filter = slim.events.searchFilter;
    assert.equal(typeof filter, 'function', 'the constructor got no searchFilter');
    const opt = { text: 'NVIDIA: Nemotron 3.5 Decision 8B (free)', data: { search: 'nvidia/nemotron-3.5-decision-8b:free' } };
    assert.equal(filter(opt, 'nvidia/nemotron-3.5'), true, 'the raw id prefix matches through data.search');
    assert.equal(filter(opt, 'mistral'), false);
    assert.equal(filter({ text: opt.text, data: {} }, 'nemotron 8b'), true, 'an option without search data still matches its text');
  } finally {
    render(null, host);
    host.remove();
    restore();
  }
});
