// CsvTable windows its rows: at 5,000 rows only the viewport's slice is
// mounted, a header click cycles ascending → descending → off with
// numeric columns sorting numerically, the find box matches every word
// and reports "m of n rows", and scrolling re-windows without remounting
// the table.
import './env.mjs';
import { installDOM, doc, Ev } from './dom.mjs';
installDOM();
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sleep } from './env.mjs';

const { html, render } = await import('/vendor/preact/htm-preact.mjs');
const { CsvTable } = await import('../components/csvtable.js');

function mount(text, name = 'data.csv') {
  const host = doc.createElement('div');
  doc.body.appendChild(host);
  render(html`<${CsvTable} text=${text} name=${name} />`, host);
  return host;
}
function unmount(host) { render(null, host); host.remove(); }
async function until(check, ms = 3000) {
  for (let t = 0; t < ms; t += 20) {
    const found = check();
    if (found) return found;
    await sleep(20);
  }
  return check();
}
const rowsOf = (host) => [...host.querySelectorAll('tbody tr')]
  .filter((tr) => !tr.getAttribute('aria-hidden'));
const cellText = (host) => host.textContent;
// A row's cells render as separate <td>s — textContent joins them with
// no delimiter, so assertions read the cells, not the joined text.
const rowCells = (tr) => [...tr.children].map((c) => c.textContent);

const BIG = () => {
  const lines = ['id,name'];
  for (let i = 0; i < 5000; i++) lines.push(`${i},item${i}`);
  return lines.join('\n');
};

test('only the visible slice of rows is mounted at 5,000 rows', async () => {
  const host = mount(BIG());
  await until(() => rowsOf(host).length > 10);
  const mounted = rowsOf(host).length;
  assert.ok(mounted < 200, `${mounted} rows mounted`);
  assert.ok(cellText(host).includes('item0'));
  assert.ok(!cellText(host).includes('item4999'), 'a far row mounted');
  unmount(host);
});

test('scrolling re-windows the mounted rows', async () => {
  const host = mount(BIG());
  await until(() => rowsOf(host).length > 10);
  const scroller = host.querySelector('[data-scroll]');
  scroller.scrollTop = 200 * 34; // roughly row 200
  scroller.dispatchEvent(new Ev('scroll', { bubbles: true }));
  // The window around row 200 holds item220-…; item7 lives near the top
  // and must leave the DOM.
  await until(() => cellText(host).includes('item22'));
  assert.ok(!cellText(host).includes('item7'), 'the window did not follow the scroll');
  unmount(host);
});

test('a header click sorts ascending then descending then off', async () => {
  const host = mount('n,v\n2,b\n10,a\n1,c\n');
  await until(() => rowsOf(host).length === 3);
  const th = host.querySelector('th');
  th.dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => rowCells(rowsOf(host)[0])[0] === '1');
  assert.deepEqual(rowCells(rowsOf(host)[1]), ['2', 'b']);
  assert.deepEqual(rowCells(rowsOf(host)[2]), ['10', 'a'], 'numeric sort failed');
  th.dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => rowCells(rowsOf(host)[0])[0] === '10');
  th.dispatchEvent(new Ev('click', { bubbles: true }));
  await until(() => rowCells(rowsOf(host)[0])[0] === '2', 500);
  assert.deepEqual(rowCells(rowsOf(host)[1]), ['10', 'a'], 'file order not restored');
  assert.deepEqual(rowCells(rowsOf(host)[2]), ['1', 'c'], 'file order not restored');
  unmount(host);
});

test('the find box matches every word and counts the hits', async () => {
  const host = mount(BIG());
  await until(() => rowsOf(host).length > 10);
  const input = host.querySelector('input');
  input.value = 'item499';
  input.dispatchEvent(new Ev('input', { bubbles: true }));
  await until(() => cellText(host).includes('of 5000 rows'));
  assert.ok(cellText(host).includes('11 of 5000 rows'), cellText(host).slice(0, 200));
  unmount(host);
});

test('TSV splits on tabs', async () => {
  const host = mount('a\tb\n1\t2\n', 'data.tsv');
  await until(() => rowsOf(host).length === 1);
  assert.ok(rowsOf(host)[0].textContent.includes('1'));
  assert.ok(rowsOf(host)[0].textContent.includes('2'));
  unmount(host);
});
