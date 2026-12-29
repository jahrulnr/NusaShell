// document.js is the document page's entry: it mounts DocPage into the
// shell document.html serves on the file's own origin.
import { html, render } from '/vendor/preact/htm-preact.mjs';
import { DocPage } from './components/docpage.js';

render(html`<${DocPage} />`, document.getElementById('app'));
