'use strict';

// The desktop browser bridge registration: this shell runs ONE native
// bridge per Electron run and keeps a lease on whichever Core is
// running — attached or spawned — by PUTting its coordinates to
// /api/desktop/browser-bridge. The bearer credential lives in the
// Core's data directory and the bridge token is this run's own secret;
// neither ever reaches a log.

const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');

const BRIDGE_PATH = '/api/desktop/browser-bridge';
const KEY_FILE = 'desktop-bridge.key';
const REGISTER_TIMEOUT_MS = 3000;
const RELEASE_TIMEOUT_MS = 2000;
const KEY_PATTERN = /^[0-9a-f]{64}$/;

// bridgeKeyPath is the credential's location inside the Core's data
// directory — the same rule the Go desktopkey.Path applies: XDG data
// home when set, else the platform's per-user share.
function bridgeKeyPath({ env = process.env, platform = process.platform, homedir = os.homedir } = {}) {
  const p = platform === 'win32' ? path.win32 : path.posix;
  if (env.XDG_DATA_HOME) {
    return p.join(p.resolve(env.XDG_DATA_HOME), 'nusashell', KEY_FILE);
  }
  if (platform === 'win32') {
    const share = env.LOCALAPPDATA
      ? p.resolve(env.LOCALAPPDATA)
      : p.join(homedir(), 'AppData', 'Local');
    return p.join(share, 'nusashell', KEY_FILE);
  }
  const home = env.HOME || homedir();
  return p.join(home, '.local', 'share', 'nusashell', KEY_FILE);
}

// readBridgeKey returns the credential's value, or null when the file
// is missing, unreadable, or malformed. The value is never logged.
function readBridgeKey(file) {
  let raw;
  try {
    raw = fs.readFileSync(file, 'utf8');
  } catch {
    return null;
  }
  const key = raw.endsWith('\n') ? raw.slice(0, -1) : raw;
  return KEY_PATTERN.test(key) ? key : null;
}

// bridgeRequest performs one registration call. It resolves with
// { status } for any HTTP response and rejects only on a network
// error or timeout — the Core is loopback http and redirects are
// never followed.
function bridgeRequest({ coreURL, key, method, body, timeoutMs }) {
  const url = new URL(BRIDGE_PATH, coreURL);
  const payload = JSON.stringify(body);
  return new Promise((resolve, reject) => {
    const req = http.request(url, {
      method,
      // A fresh connection per call: a pooled keep-alive socket carries
      // the previous request's armed inactivity timeout, so reuse can
      // trip the timeout before the request is even written.
      agent: false,
      headers: {
        Authorization: `Bearer ${key}`,
        'Content-Type': 'application/json',
        Accept: 'application/json',
        'Content-Length': Buffer.byteLength(payload),
      },
    }, (res) => {
      res.resume();
      res.once('end', () => resolve({ status: res.statusCode }));
      res.once('error', reject);
    });
    req.setTimeout(timeoutMs, () => {
      req.destroy(new Error('desktop bridge request timed out'));
    });
    req.once('error', reject);
    req.end(payload);
  });
}

// registerBridge PUTs the bridge's coordinates; the Core answers 204
// on a fresh lease or a same-credential refresh.
function registerBridge({ coreURL, key, endpoint, token, timeoutMs = REGISTER_TIMEOUT_MS }) {
  return bridgeRequest({
    coreURL, key, method: 'PUT', timeoutMs,
    body: { endpoint, token },
  });
}

// releaseBridge DELETEs the lease the bridge token names; a
// non-matching token is a no-op at the Core, so any 2xx/4xx answer is
// fine — only transport failure rejects.
function releaseBridge({ coreURL, key, token, timeoutMs = RELEASE_TIMEOUT_MS }) {
  return bridgeRequest({
    coreURL, key, method: 'DELETE', timeoutMs,
    body: { token },
  });
}

const STATE_MESSAGES = {
  'no-credential': '[nusashell-desktop] desktop browser credential not found at the Core data directory; native browser stays off until the Core starts once.',
  registered: '[nusashell-desktop] desktop browser bridge registered with the running NusaShell Core.',
  unsupported: '[nusashell-desktop] the running NusaShell Core does not support the desktop browser bridge; restart it on the current build.',
  rejected: '[nusashell-desktop] the running NusaShell Core rejected the desktop browser credential.',
  unreachable: '[nusashell-desktop] the running NusaShell Core is not reachable for the desktop browser bridge.',
};

function rejectedStatusMessage(status) {
  return `[nusashell-desktop] the running NusaShell Core did not accept the desktop browser bridge (HTTP ${status}).`;
}

// startBridgeRegistration runs the lease heartbeat: one immediate tick,
// then one every intervalMs. Each tick reads the Core's credential file
// and PUTs this run's bridge endpoint and token; only a state change is
// logged. stop() clears the interval and, while the last state is
// registered, DELETEs the lease before resolving.
function startBridgeRegistration({
  coreURL,
  endpoint,
  token,
  log = console,
  intervalMs = 5000,
  env = process.env,
  platform = process.platform,
  homedir = os.homedir,
  readKey = readBridgeKey,
  register = registerBridge,
} = {}) {
  let state = null;
  let lastStatus = 0;
  let lastKey = null;
  let everRegistered = false;
  let inFlight = false;
  let stopped = false;
  let timer = null;

  const emit = (next, key) => {
    if (next === state) return;
    state = next;
    if (key !== undefined) lastKey = key;
    if (next === 'registered') {
      everRegistered = true;
      log.info(STATE_MESSAGES.registered);
    } else if (next === 'rejected-status') {
      log.error(rejectedStatusMessage(lastStatus));
    } else {
      log.error(STATE_MESSAGES[next]);
    }
  };

  const classify = (status) => {
    lastStatus = status;
    if (status === 204) return 'registered';
    if (status === 404) return 'unsupported';
    if (status === 401) return 'rejected';
    return 'rejected-status';
  };

  async function tick() {
    if (inFlight || stopped) return;
    inFlight = true;
    try {
      const key = readKey(bridgeKeyPath({ env, platform, homedir }));
      if (key === null) {
        emit('no-credential');
        return;
      }
      let next;
      try {
        const res = await register({ coreURL, key, endpoint, token, timeoutMs: REGISTER_TIMEOUT_MS });
        next = classify(res?.status);
      } catch {
        next = 'unreachable';
      }
      if (stopped) return;
      emit(next, key);
    } catch {
      // A local failure (credential read, path resolution) degrades the
      // same way an unreachable Core does — the heartbeat never dies.
      emit('unreachable');
    } finally {
      inFlight = false;
    }
  }

  void tick();
  timer = setInterval(() => { void tick(); }, intervalMs);
  timer.unref?.();

  return {
    async stop() {
      stopped = true;
      if (timer !== null) {
        clearInterval(timer);
        timer = null;
      }
      // Release whenever a lease was ever registered — the last tick's
      // state may be a transient failure while the Core still holds the
      // lease. A DELETE matching no lease is a no-op there.
      if (everRegistered && lastKey !== null) {
        try {
          await releaseBridge({ coreURL, key: lastKey, token, timeoutMs: RELEASE_TIMEOUT_MS });
        } catch {
          // The lease expires on its own; a failed release is harmless.
        }
      }
    },
  };
}

module.exports = {
  bridgeKeyPath,
  readBridgeKey,
  registerBridge,
  releaseBridge,
  startBridgeRegistration,
};
