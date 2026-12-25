// The one /api/mcp-runtime poll both the Plugins page and the plugin setup
// dialog use: an immediate read, then every 3 seconds for at most 60. done
// gets each answer and returning true stops the polling; onTimeout fires
// once when the deadline passes with done never satisfied, and polling
// stops. The returned function stops everything — call it on unmount or
// when the watcher is dismissed.
import { api } from './api.js';

export function pollMCPRuntime({ onData, done, onTimeout, intervalMs = 3000, timeoutMs = 60_000 } = {}) {
  let stopped = false;
  let timer = null;
  let timedOut = false;
  const started = Date.now();
  const expired = () => Date.now() - started >= timeoutMs;
  const giveUp = () => {
    if (timedOut) return;
    timedOut = true;
    stopped = true;
    clearTimeout(timer);
    onTimeout?.();
  };
  const read = () => {
    if (stopped) return;
    api.mcpRuntime().then(
      (d) => {
        if (stopped) return;
        const data = d?.data || {};
        onData?.(data);
        if (done?.(data)) return;
        if (expired()) {
          giveUp();
          return;
        }
        timer = setTimeout(read, intervalMs);
      },
      () => {
        if (stopped) return;
        if (expired()) {
          giveUp();
          return;
        }
        timer = setTimeout(read, intervalMs);
      },
    );
  };
  read();
  return () => {
    stopped = true;
    clearTimeout(timer);
  };
}
