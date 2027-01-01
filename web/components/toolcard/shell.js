// Shell calls read as the command they ran, not the JSON that carried it.
import { html } from '/vendor/preact/htm-preact.mjs';

const SHELL_TOOLS = new Set(['exec', 'exec_session', 'shell', 'bash']);
export function isShellTool(name) { return SHELL_TOOLS.has(name); }

// shellInput is the display form of a shell call's arguments: the command,
// then its stdin under a marker, labelled with the directory it ran in. null
// when there is no command to show — the caller keeps its generic input path.
export function shellInput(args, cwd) {
  if (!args?.command) return null;
  return {
    text: args.command + (args.stdin ? `\n# stdin:\n${args.stdin}` : ''),
    label: cwd ? html`Command in <span class="font-mono">${cwd}</span>` : 'Command',
  };
}
