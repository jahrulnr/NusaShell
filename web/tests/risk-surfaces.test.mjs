// docs/risk-surfaces.md is the single list of risk-bearing surfaces: if a choice
// can weaken safety, privacy, or cost, it has a row there. This check fails when a
// cited sentence leaves the file it names or a gap row loses its ticket; the
// 40-line window absorbs ordinary edits above a line, not a rewrite of the sentence.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const docPath = join(root, 'docs/risk-surfaces.md');
const lines = readFileSync(docPath, 'utf8').split('\n');

const rows = [];
lines.forEach((lineText, index) => {
  if (!lineText.startsWith('|')) return;
  const line = index + 1;
  const parts = lineText.split('|');
  if (parts.length !== 7) {
    throw new Error(
      `docs/risk-surfaces.md:${line}: inventory row must have exactly 7 parts (5 cells) split on '|', got ${parts.length} — fix the row at line ${line}: ${lineText}`,
    );
  }
  const cells = parts.slice(1, -1).map((cell) => cell.trim());
  if (cells[0] === 'Surface') return;
  if (cells[0].startsWith('---')) return;
  rows.push({
    surface: cells[0],
    where: cells[1],
    text: cells[2],
    consequence: cells[3],
    status: cells[4],
    line,
  });
});

const anchorOf = (row) => row.text.match(/^`([^`\n]+)`/)?.[1];

test('the inventory still parses', () => {
  assert.ok(
    rows.length >= 10,
    `docs/risk-surfaces.md: the inventory table parsed only ${rows.length} rows — check that the table header, separator, and rows still split into 5 cells`,
  );
});

test('every quoted sentence still exists where the row cites it', () => {
  for (const row of rows) {
    const cited = row.where.match(/([A-Za-z0-9_./-]+\.(?:js|go|md|toml|json)):(\d+)/);
    const anchor = anchorOf(row);
    if (anchor && !cited) {
      assert.fail(
        `${row.surface} (docs/risk-surfaces.md:${row.line}): quotes a sentence but cites no path:line — add the file and line that carry \`${anchor}\` to the Where cell`,
      );
    }
    if (!cited) continue;
    const file = cited[1];
    const citedLine = Number(cited[2]);
    const absPath = join(root, file);
    assert.ok(
      existsSync(absPath),
      `${row.surface} (docs/risk-surfaces.md:${row.line}): cited file ${file} does not exist — fix the Where cell to name a file in the repo`,
    );
    const fileLines = readFileSync(absPath, 'utf8').split('\n');
    assert.ok(
      citedLine >= 1 && citedLine <= fileLines.length,
      `${row.surface} (docs/risk-surfaces.md:${row.line}): cited ${file}:${citedLine} is outside ${file} (${fileLines.length} lines) — update the row to the sentence's current line`,
    );
    if (!anchor) continue;
    const foundIndex = fileLines.findIndex((fileLine) => fileLine.includes(anchor));
    assert.ok(
      foundIndex !== -1,
      `${row.surface} (docs/risk-surfaces.md:${row.line}): \`${anchor}\` is no longer in ${file} — update this row or restore the sentence`,
    );
    const foundLine = foundIndex + 1;
    assert.ok(
      Math.abs(foundLine - citedLine) <= 40,
      `${row.surface} (docs/risk-surfaces.md:${row.line}): now at ${file}:${foundLine}, row cites ${file}:${citedLine} — update the row`,
    );
  }
});

test('every gap row names its ticket', () => {
  for (const row of rows) {
    if (!/gap/i.test(row.status)) continue;
    assert.ok(
      /#\d+/.test(row.status),
      `${row.surface} (docs/risk-surfaces.md:${row.line}): a gap row must name its follow-up ticket — status is "${row.status}", add the ticket as #N`,
    );
  }
});

test('a documented row quotes the sentence it relies on', () => {
  for (const row of rows) {
    if (/gap/i.test(row.status)) continue;
    assert.ok(
      anchorOf(row),
      `${row.surface} (docs/risk-surfaces.md:${row.line}): a documented or partly-documented row must quote its sentence in backticks — start the Text cell with the quoted sentence the row relies on`,
    );
  }
});
