// Docker machines: the Docker on this computer, the templates containers are
// made from, and the containers. The settings page, the "Runs on" picker,
// and the thread header read the same three lists. A job's progress arrives
// as docker.update frames, which chat.js hands to dockerFrame; everything
// else is read again when the server says that it changed.
import { api, errorText } from './api.js';
import { emit, state } from './store.js';
import { onResourceChange } from './freshness.js';

const seqs = new Map();

// load reads one slot. A quiet read keeps what is shown when it fails; of
// two that overlap the later one wins.
async function load(slot, read, quiet) {
  const mine = (seqs.get(slot) || 0) + 1;
  seqs.set(slot, mine);
  if (!quiet && slot.status === 'error') { slot.status = 'loading'; emit(); }
  try {
    const patch = await read();
    if (seqs.get(slot) !== mine) return;
    Object.assign(slot, patch, { status: 'ready', error: null });
  } catch (e) {
    if (seqs.get(slot) !== mine || (quiet && slot.status === 'ready')) return;
    Object.assign(slot, { status: 'error', error: errorText(e) });
  }
  emit();
}

const quietly = (opts) => opts?.quiet === true;
export const loadDocker = (opts) => load(state.docker, async () => ({ data: await api.docker() }), quietly(opts));
export const loadDockerHosts = (opts) => load(state.dockerHosts, async () => ({ items: (await api.dockerHosts()).items || [] }), quietly(opts));
export const loadDockerTemplates = (opts) => load(state.dockerTemplates, async () => {
  const res = await api.dockerTemplates();
  return { items: res.items || [], starters: res.starters || [] };
}, quietly(opts));
export const loadDockerContainers = (opts) => load(state.dockerContainers, async () => ({ items: (await api.dockerContainers()).items || [] }), quietly(opts));

// Only what a screen has read is read again.
const fresh = (slot, read) => () => { if (slot.status !== 'loading' || seqs.has(slot)) void read({ quiet: true }); };
onResourceChange('docker-host', fresh(state.dockerHosts, loadDockerHosts));
onResourceChange('docker-template', fresh(state.dockerTemplates, loadDockerTemplates));
onResourceChange('docker-container', fresh(state.dockerContainers, loadDockerContainers));

// putContainer shows a container's answer without reading the list again.
export function putContainer(c) {
  const list = state.dockerContainers;
  const at = list.items.findIndex((x) => x.id === c.id);
  list.items = at < 0 ? [...list.items, c] : list.items.map((x, i) => (i === at ? { ...x, ...c } : x));
  emit();
}

// offComputer says that threads in an environment do not work on this
// computer, where agents only ever run.
export const offComputer = (environment) => environment === 'ssh' || environment === 'docker';

export const jobRunning = (job) => job?.phase === 'running';

// dockerFrame takes one docker.update payload: the job of the installation,
// or of the template it is named after.
export function dockerFrame(job = {}) {
  if (!job.id) return;
  if (job.id === 'setup') {
    if (state.docker.data) state.docker.data = { ...state.docker.data, job };
    if (!jobRunning(job)) void loadDocker({ quiet: true });
  } else {
    const list = state.dockerTemplates;
    list.items = list.items.map((t) => (t.id === job.id ? { ...t, job } : t));
    if (!jobRunning(job) && list.status === 'ready') void loadDockerTemplates({ quiet: true });
  }
  emit();
}

// containerOf finds a container by id.
export const containerOf = (id) => state.dockerContainers.items.find((c) => c.id === id) || null;

// DOCKER_TOOLS_NOTE is what a thread in a container cannot reach, in one
// sentence for the owner.
export const CONTAINER_NOTE = 'Threads in a container cannot reach this computer’s files, browser, MCP servers, or agents.';

// stateOf is the word and the color of a template or a container.
const TEMPLATE_STATE = {
  ready: { text: 'Ready', tone: 'text-ok' },
  outdated: { text: 'Changed, not built', tone: 'text-warn' },
  not_built: { text: 'Not built', tone: 'text-muted' },
};
export function templateState(t) {
  if (jobRunning(t.job)) return { text: 'Building…', tone: 'text-accent' };
  if (t.error || t.job?.phase === 'failed') return { text: 'Build failed', tone: 'text-bad' };
  return TEMPLATE_STATE[t.state] || TEMPLATE_STATE.not_built;
}
const CONTAINER_STATE = {
  running: { text: 'Running', tone: 'text-ok' },
  stopped: { text: 'Stopped', tone: 'text-muted' },
  new: { text: 'Not started yet', tone: 'text-muted' },
  missing: { text: 'Deleted outside NusaShell', tone: 'text-warn' },
  unknown: { text: 'Docker does not answer', tone: 'text-warn' },
};
export const containerState = (c) => CONTAINER_STATE[c.state] || CONTAINER_STATE.unknown;
