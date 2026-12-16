// DiagramPreview is the preview popup's diagram view: a fresh full-size
// Pele mount zoomed through ZoomView, with Copy as image and the source
// reachable underneath. A source that fails preflight — or a mount that
// errors — shows the source alone with the failure wording and gets no
// zoom view and no copy action.
import { html, useEffect, useRef, useState } from '/vendor/preact/htm-preact.mjs';
import { Button } from './ui.js';
import { Icon } from './icons.js';
import { ZoomView } from './zoom.js';
import { mountDiagram, validateDiagramSource, copyDiagramImage, DIAGRAM_COPY_OK, DIAGRAM_COPY_FALLBACK, DIAGRAM_SOURCE_FAIL, DIAGRAM_RENDER_FAIL } from '../lib/diagram.js';
import { toast } from '../lib/store.js';
import { errorText } from '../lib/api.js';

export function DiagramPreview({ source }) {
  const mountRef = useRef();
  const valid = validateDiagramSource(source);
  const [failed, setFailed] = useState(false);
  const [copying, setCopying] = useState(false);

  useEffect(() => {
    if (!valid) return;
    const el = mountRef.current;
    if (!el) return;
    let handle = null;
    try {
      handle = mountDiagram(el, source, { zoom: false, onError: () => setFailed(true) });
    } catch { setFailed(true); return; }
    return () => { try { handle?.destroy?.(); } catch { /* already gone */ } };
  }, [source, valid]);

  const onCopy = async () => {
    const svg = mountRef.current?.querySelector?.('svg');
    if (!svg || copying) return;
    setCopying(true);
    try {
      const how = await copyDiagramImage(svg);
      toast(how === 'clipboard' ? DIAGRAM_COPY_OK : DIAGRAM_COPY_FALLBACK);
    } catch (e) {
      toast(errorText(e), 'error');
    } finally {
      setCopying(false);
    }
  };

  const zoomable = valid && !failed;
  return html`<div class="flex flex-col gap-3 min-h-0">
    ${zoomable ? html`<${ZoomView} label="Diagram" class="h-[55dvh]" actions=${html`<${Button} kind="ghost" class="px-2 text-[12px] gap-1" onClick=${onCopy} busy=${copying}>
        <${Icon} name="copy" size=${13} /> Copy as image
      </${Button}>`}>
      <div ref=${mountRef} class="diagram-mount" />
    </${ZoomView}>` : html`<div class="rounded-xl border border-line p-3 text-[13px] text-muted" style="background:var(--code-bg)">
      ${valid ? DIAGRAM_RENDER_FAIL : DIAGRAM_SOURCE_FAIL}
    </div>`}
    <details class="diagram-source">
      <summary class="cursor-pointer text-[12px] text-muted select-none">Diagram source</summary>
      <pre class="mt-1 max-h-56 overflow-auto rounded-lg border border-line p-2 text-[12px] whitespace-pre-wrap break-words" style="background:var(--code-bg)">${source}</pre>
    </details>
  </div>`;
}
