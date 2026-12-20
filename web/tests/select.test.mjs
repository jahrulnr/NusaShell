// The Select's resync is what a refused pick depends on: slim-select marks
// the choice at once, so when the server keeps the old value the control
// must be pushed back onto it — and `value` never moved to ask for that.
import { sleep } from './env.mjs';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { selectResync, Select } from '../components/ui.js';
import { installDOM, doc } from './dom.mjs';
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
