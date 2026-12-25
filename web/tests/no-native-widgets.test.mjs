// No native widgets: every checkbox, radio, number, date and time control
// comes from the shared primitives in components/ui.js, so the client never
// shows browser chrome. The scan is literal — a type="..." on any element is
// a violation, because no component has a reason to write one.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const COMPONENTS = join(dirname(fileURLToPath(import.meta.url)), '..', 'components');
const NATIVE = /type="(?:checkbox|radio|number|date|time|datetime-local)"/;

test('no component file renders a native widget input', () => {
  for (const name of readdirSync(COMPONENTS).filter((n) => n.endsWith('.js'))) {
    const src = readFileSync(join(COMPONENTS, name), 'utf8');
    assert.ok(!NATIVE.test(src), `${name} still renders a native widget input`);
  }
});
