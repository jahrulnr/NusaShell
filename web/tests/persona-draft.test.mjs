// #480: a persona that suggests an agent cannot move a thread onto a
// machine, and a project thread never leaves this computer. These tests
// hold the draft-side rules: the persona's parked selection (personaDraft)
// that Default hands back, the ssh toast that applies the persona alone,
// and the resolved selection turnPayload/placeParams read so a staged
// machine a here-only room cannot use never reaches the wire.
import { calls, mockApi, sockets } from './env.mjs';
import { before, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { state } from '../lib/store.js';
import * as chat from '../lib/chat.js';
import { placeParams, remotePlace } from '../lib/place.js';

let ws;
const lastTurn = () => ws.sent.filter((c) => c.type === 'turn.send').at(-1);
const annotateCalls = () => calls.filter((c) => c.method === 'PATCH' && /\/api\/conversations\/[^/]+$/.test(c.url));

const T1 = { id: 't1', name: 'Build box', host: '192.168.1.20', port: 22, username: 'deploy',
  identityFile: '', knownHostsFile: '', workspace: '/srv/app',
  createdAt: '2025-01-01T00:00:00Z', updatedAt: 'v1' };

const BASE = {
  'GET /api/providers': { data: [] },
  'GET /api/agents': { data: [] },
  'GET /api/commands': { data: [] },
  'GET /api/references': { items: [], truncated: false },
  'GET /api/context': { estimate: 0, total: 0 },
  'GET /api/approval-rules': { data: [] },
  'GET /api/fs/browse': { path: '/', parent: '', roots: [], truncated: false, entries: [] },
  'GET /api/ssh-targets': { items: [T1] },
};

before(() => {
  mockApi(BASE);
  chat.start();
  ws = sockets[0];
  ws.open();
});

beforeEach(() => {
  state.rooms = {};
  state.toasts = [];
  state.agentModels = {};
  state.agents = { items: [{ id: 'devin', name: 'Devin' }], status: 'ready', error: null };
  state.providers = {
    items: [{ id: 'or', name: 'OpenRouter', broken: false,
      models: [{ id: 'm1', name: 'M1', listed: true }, { id: 'm2', name: 'M2', listed: true }] }],
    status: 'ready', error: null,
  };
  state.fusions = { items: [{ id: 'f1', name: 'Pair',
    lead: { providerId: 'or', modelId: 'm1' }, sidekick: { providerId: 'or', modelId: 'm2' } }], status: 'ready', error: null };
  state.personas = { items: [
    { id: 'default', name: 'Default', icon: 'spark', builtin: true },
    { id: 'pa', name: 'Agent Pal', icon: 'spark', agentId: 'devin', modelId: 'dm' },
    { id: 'pp', name: 'Provider Pal', icon: 'spark', providerId: 'or', modelId: 'm2', effort: 'high' },
  ], status: 'ready', error: null };
  state.projects = { items: [{ id: 'prj1', name: 'Proj One', folders: ['/work/one'] }] };
  state.sshTargets = { items: [T1], status: 'ready', error: null };
  state.prefs = { lastModel: { runtime: 'harness', providerId: 'or', modelId: 'other', effort: 'default', upstream: '' } };
  state.threadDefault = null;
  state.newProjectId = '';
  state.route = { view: 'home', id: '' };
  calls.length = 0;
  ws.sent.length = 0;
  chat.navigate('#/');
});

const draftOn = (sel = {}) => {
  const r = chat.freshRoom();
  r.sel = { runtime: 'harness', providerId: 'or', modelId: 'm1', effort: 'default', upstream: '', ...sel };
  return r;
};

// ---------- the parked selection (personaDraft) ----------

test('an agent persona on a draft parks the pick; Default hands it back', async () => {
  const r = draftOn();
  await chat.setPersona(r, 'pa');
  let s = chat.selection(r);
  assert.equal(s.runtime, 'agent');
  assert.equal(s.agentId, 'devin');
  assert.ok(r.personaDraft, 'the pre-persona pick was not parked');
  assert.equal(r.personaDraft.providerId, 'or');
  assert.equal(r.personaDraft.modelId, 'm1');
  assert.equal(state.prefs.lastModel.modelId, 'other', 'the persona bind became the remembered model');

  await chat.setPersona(r, 'default');
  s = chat.selection(r);
  assert.equal(s.runtime, 'harness');
  assert.equal(s.providerId, 'or');
  assert.equal(s.modelId, 'm1');
  assert.equal(r.personaDraft, undefined, 'the parked pick was not spent');
  assert.equal(state.prefs.lastModel.modelId, 'other', 'the restore became the remembered model');
});

test('agent persona, then a bound persona, then Default returns the original — fusion included', async () => {
  const r = draftOn();
  chat.setFusion(r, 'f1');
  assert.equal(chat.selection(r).fusionId, 'f1');
  await chat.setPersona(r, 'pa');
  assert.equal(chat.selection(r).runtime, 'agent');
  assert.equal(r.personaDraft.fusionId, 'f1', 'the parked pick lost the fusion');
  await chat.setPersona(r, 'pp');
  let s = chat.selection(r);
  assert.equal(s.providerId, 'or');
  assert.equal(s.modelId, 'm2', 'the second persona did not bind');
  assert.equal(r.personaDraft.providerId, 'or', 'the second persona overwrote the parked original');
  await chat.setPersona(r, 'default');
  s = chat.selection(r);
  assert.equal(s.runtime, 'harness');
  assert.equal(s.providerId, 'or');
  assert.equal(s.modelId, 'm1');
  assert.equal(s.fusionId, 'f1', 'the restore lost the fusion');
  assert.equal(r.personaDraft, undefined);
});

test('a manual pick spends the parked selection; an effort pick does not', async () => {
  const r = draftOn();
  await chat.setPersona(r, 'pa');
  chat.setSelection(r, { effort: 'high' });
  assert.ok(r.personaDraft, 'an effort-only pick spent the parked selection');
  await chat.setPersona(r, 'default');
  assert.equal(chat.selection(r).modelId, 'm1', 'the effort pick broke the restore');

  const r2 = draftOn();
  await chat.setPersona(r2, 'pa');
  chat.setSelection(r2, { runtime: 'harness', agentId: '', providerId: 'or', modelId: 'm2', effort: 'default', upstream: '', fusionId: '' });
  assert.equal(r2.personaDraft, undefined, 'the manual pick kept the parked selection');
  await chat.setPersona(r2, 'default');
  const s = chat.selection(r2);
  assert.equal(s.modelId, 'm2', 'Default restored over the owner\'s pick');
});

// ---------- agent-suggesting persona on ssh ----------

test('a machine pick survives an agent-suggesting persona: model, machine, and payload stay', async () => {
  const r = draftOn({ environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  await chat.setPersona(r, 'pa');
  const s = chat.selection(r);
  assert.equal(s.runtime, 'harness', 'the persona bind moved the draft to the agent');
  assert.equal(s.modelId, 'm1');
  assert.equal(s.environment, 'ssh');
  assert.equal(s.environmentTargetId, 't1');
  assert.equal(s.workspace, '/srv/app');
  assert.equal(r.sel.agentId ?? '', '', 'an agent id was staged anyway');
  assert.equal(state.toasts.at(-1).message,
    'Agent Pal suggests an agent, which runs on this computer only. The model stays.');

  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.environment, 'ssh');
  assert.equal(p.environmentTargetId, 't1');
  assert.equal(p.workspace, '/srv/app');
  assert.equal(p.agentId, undefined, 'the payload named an agent');
  assert.equal(p.personaId, 'pa', 'the persona did not ride the first send');
});

test('an agent-suggesting persona on an ssh room annotates the persona alone', async () => {
  mockApi({
    ...BASE,
    'PATCH /api/conversations/c_ssh': { id: 'c_ssh', title: 'T', runtime: 'harness', providerId: 'or', modelId: 'm1',
      environment: 'ssh', environmentTargetId: 't1', personaId: 'pa' },
  });
  const r = chat.room('c_ssh');
  r.info = { id: 'c_ssh', title: 'T', runtime: 'harness', providerId: 'or', modelId: 'm1',
    environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' };
  r.sel = {};
  await chat.setPersona(r, 'pa');
  const ann = annotateCalls().at(-1);
  assert.ok(ann, 'no annotate went out');
  assert.deepEqual(ann.body, { personaId: 'pa' }, 'the annotate carried a model change');
  const s = chat.selection(r);
  assert.equal(s.runtime, 'harness');
  assert.equal(s.agentId, '');
  assert.equal(state.toasts.at(-1).message,
    'Agent Pal suggests an agent, which runs on this computer only. The model stays.');
  assert.equal(state.toasts.filter((t) => t.message.includes('from the next turn')).length, 0,
    'the next-turn toast fired alongside the stays toast');
});

// ---------- the resolved selection owns "where" ----------

test('a project draft ignores its staged machine: payload, placeParams, and the way back', async () => {
  state.newProjectId = 'prj1';
  const r = draftOn({ environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  const s = chat.selection(r);
  assert.equal(s.hereOnly, true, 'the project draft is not here-only');
  assert.equal(s.environment, 'local');
  assert.equal(s.environmentTargetId, '');
  assert.equal(s.workspace, '');
  assert.deepEqual(placeParams(r), { projectId: 'prj1' });
  assert.equal(remotePlace(r), false);

  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.projectId, 'prj1');
  assert.equal('environment' in p, false, 'the payload carried environment');
  assert.equal('environmentTargetId' in p, false, 'the payload carried a target');
  assert.equal('workspace' in p, false, 'the payload carried the machine workspace');

  // The pick was never erased: leaving the project resolves it again.
  state.newProjectId = '';
  const back = chat.selection(r);
  assert.equal(back.environment, 'ssh');
  assert.equal(back.environmentTargetId, 't1');
  assert.equal(back.workspace, '/srv/app');
  assert.equal(chat.submit(r, 'again'), true);
  const p2 = lastTurn().payload;
  assert.equal(p2.environment, 'ssh');
  assert.equal(p2.environmentTargetId, 't1');
  assert.equal(p2.workspace, '/srv/app');
});

test('an agent pick with a staged machine sends neither environment nor workspace', async () => {
  const r = draftOn({ runtime: 'agent', agentId: 'devin', providerId: '', modelId: 'dm',
    environment: 'ssh', environmentTargetId: 't1', workspace: '/srv/app' });
  const s = chat.selection(r);
  assert.equal(s.hereOnly, true);
  assert.equal(s.environment, 'local');
  assert.equal(s.workspace, '');
  assert.equal(chat.submit(r, 'hello'), true);
  const p = lastTurn().payload;
  assert.equal(p.agentId, 'devin');
  assert.equal('environment' in p, false, 'the payload carried environment');
  assert.equal('environmentTargetId' in p, false, 'the payload carried a target');
  assert.equal('workspace' in p, false, 'the payload carried the machine workspace');
});
