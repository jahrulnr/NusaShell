// sleep waits on a timer that keeps the process alive, then lets a few
// event-loop turns pass. A render is a chain of turns (request, state, effect,
// next request), and on a busy machine the wall-clock time can run out before
// the chain has had its turns; counting turns does not depend on the load.
// Every test that waits for a render uses it instead of a timer of its own.
const realSetTimeout = globalThis.setTimeout;
const SETTLE_TURNS = 12;

export const sleep = async (ms) => {
  await new Promise((resolve) => realSetTimeout(resolve, ms));
  for (let i = 0; i < SETTLE_TURNS; i += 1) await new Promise((resolve) => realSetTimeout(resolve, 0));
};
