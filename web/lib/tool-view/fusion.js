// CRITIC_TOOLS are the names a fusion lead's review calls go by: the tools
// themselves on a provider model, and the MCP names an agent gives them.
const CRITIC_TOOLS = new Set(['critic', 'critic_wait', 'mcp__fusion__critic', 'mcp__fusion__critic_wait']);
const CRITIC_WAITS = new Set(['critic_wait', 'mcp__fusion__critic_wait']);

// criticView reads a review call for its row and card, or null for any other
// tool: what the row says, the message the critic got, and the review itself.
// A call that failed, was stopped, or was released before the review ended
// says so — its own result is a success, because the lead goes on without
// the review. Stored calls from before the critic became a room carry no
// `critic` row; the card links only the room an answer names.
export function criticView(item) {
  if (!CRITIC_TOOLS.has(item?.name)) return null;
  const wait = CRITIC_WAITS.has(item.name);
  let args = null;
  try { args = JSON.parse(item.input || '{}'); } catch { /* partial while streaming */ }
  let out = null;
  try { out = JSON.parse(item.output || ''); } catch { /* no result yet, or an error text */ }
  const running = item.status === 'requested' || item.status === 'streaming';
  const asked = args?.checkpoint || /"checkpoint"\s*:\s*"(plan|result)"/.exec(item.input || '')?.[1] || '';
  const checkpoint = String(out?.checkpoint || asked || '');
  const what = { plan: 'the plan', result: 'the result' }[checkpoint] || '';
  const subject = what || 'the work';
  const status = running ? 'running' : out?.status || (item.status === 'failed' ? 'refused' : '');
  let verb = what ? `Critic: ${what}` : 'Critic';
  if (running) verb = wait ? 'Waiting for the critic' : `Critic is reviewing ${subject}`;
  else if (status === 'completed') verb = `Critic reviewed ${subject}`;
  else if (status === 'running') verb = `Critic is still reviewing ${subject}`;
  else if (status === 'failed') verb = `Critic could not review ${subject}`;
  else if (status === 'stopped') verb = `The review of ${subject} was stopped`;
  return {
    verb, status, checkpoint,
    message: typeof args?.message === 'string' ? args.message : '',
    runtime: String(out?.runtime || ''),
    critique: String(out?.critique || ''),
    error: String(out?.error || ''),
    room: String(out?.critic?.id || ''),
    // An answer the row cannot read, such as a refusal, is shown as it came.
    note: status === 'completed' || status === 'running' || status === 'failed' || status === 'stopped' ? '' : String(out?.error || (out ? '' : item.output) || ''),
  };
}
