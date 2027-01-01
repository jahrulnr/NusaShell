// ToolInput is the input half of a generic tool card. A shell call shows its
// command, a message-carrying brief shows the message itself, and every
// other argument set stays visible — copy always carries the raw input.
import { html } from '/vendor/preact/htm-preact.mjs';
import { Clip } from './clip.js';
import { prettyJSON, inputMembers } from './format.js';
import { shellInput } from './shell.js';

export function ToolInput({ item, args, shell, cwd }) {
  let inputText = item.input || '';
  let inputLang = 'json';
  let inputLabel = 'Input';
  // A message-carrying brief (the fusion side tools' input) reads as the
  // message itself; every other argument stays visible under its own
  // heading, and copy still carries the raw input.
  let message = null;
  const shellIn = shell ? shellInput(args, cwd) : null;
  if (shellIn) {
    inputText = shellIn.text;
    inputLang = 'bash';
    inputLabel = shellIn.label;
  } else if (args && !Array.isArray(args) && typeof args.message === 'string') {
    const shape = inputMembers(item.input || '');
    // A lone message member reads clean; anything more — other members or a
    // repeated message key — dumps the whole input losslessly, because a
    // reserialized subset could drop duplicate keys or lose number tokens.
    const clean = shape && shape.members === 1 && shape.messageKeys === 1;
    message = { text: args.message, dump: clean ? '' : (prettyJSON(item.input || '') || item.input || '') };
  } else if (args) {
    inputText = JSON.stringify(args, null, 2);
  }

  return html`<section class="px-3 pt-2 pb-3">
    <div class="text-xs text-faint mb-1.5 truncate">${inputLabel}${!shell && html` · <span class="font-mono">${item.name}</span>`}</div>
    ${message
      ? html`<${Clip} id=${item.id + ':in'} text=${message.text} mode="head" prose copyText=${item.input || ''} />
          ${message.dump && html`<div class="mt-3 mb-1.5 text-xs text-faint">Other arguments</div>
            <${Clip} id=${item.id + ':args'} text=${message.dump} mode="head" lang="json" copyText=${item.input || ''} />`}`
      : html`<${Clip} id=${item.id + ':in'} text=${inputText || '(no arguments)'} mode="head" lang=${inputLang} />`}
  </section>`;
}
