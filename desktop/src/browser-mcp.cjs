'use strict';

const { timingSafeEqual } = require('node:crypto');
const { createServer } = require('node:http');
const { version } = require('../package.json');

const HOST = '127.0.0.1';
const PROTOCOL = '2025-06-18';
const TOKEN_ENV = 'NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN';
// 6 MiB admits a 4 MiB fulfill body base64-encoded (~5.4 MB) with headroom;
// only the token-holding Core ever reaches this listener.
const MAX_BODY = 6 * 1024 * 1024;

const ID = { type: 'string', minLength: 1, maxLength: 128, pattern: '^[A-Za-z0-9_-]+$' };
const URL = { type: 'string', minLength: 1, maxLength: 4096 };
const SHORT = { type: 'string', minLength: 0, maxLength: 64 };
const TEXT16 = { type: 'string', minLength: 0, maxLength: 16 };
// The profile name rule, mirrored from the open handler's own check:
// it becomes part of the persist: partition name.
const PROFILE = { type: 'string', minLength: 1, maxLength: 64, pattern: '^[A-Za-z0-9_-]+$' };
// Extension paths for profile_apply: at most 16 absolute paths, each a
// string of at most 4096 chars.
const EXTENSIONS = { type: 'array', maxItems: 16, items: { type: 'string', minLength: 1, maxLength: 4096 } };
const INT = (minimum, maximum) => ({ type: 'integer', minimum, maximum });
const NUM = (minimum, maximum) => ({ type: 'number', minimum, maximum });
const ENUM = (...values) => ({ type: 'string', enum: values });
const BOOL = { type: 'boolean' };
// A request header map, and a response header list: a response may repeat
// a name. Neither is bounded here — a cut or refused Cookie breaks the
// site's sign-in — MAX_BODY bounds the whole call.
const HEADERS = { type: 'object' };
const HEADER_LIST = {
  type: 'array',
  items: {
    type: 'object',
    properties: { name: { type: 'string' }, value: { type: 'string' } },
    required: ['name', 'value'],
    additionalProperties: false,
  },
};
// Fetch.failRequest takes a CDP error reason; anything else is refused at
// the schema so a bogus reason never reaches the debugger.
const ERROR_REASONS = ENUM('Failed', 'Aborted', 'TimedOut', 'AccessDenied', 'ConnectionClosed',
  'ConnectionReset', 'ConnectionRefused', 'ConnectionAborted', 'ConnectionFailed', 'NameNotResolved',
  'InternetDisconnected', 'AddressUnreachable', 'BlockedByClient', 'BlockedByResponse');

// The P1 contract tool table: every argument is required, unknown keys are
// rejected, and each property carries the type and bounds the validator
// enforces. The same schema object is advertised in tools/list.
const tools = [
  { name: 'native_browser_open', method: 'open', description: 'Open a new blank native browser tab in the given profile partition. Navigate loads its first page.', args: { roomId: ID, profile: PROFILE } },
  { name: 'native_browser_list', method: 'list', description: 'List the native browser tabs in this room.', args: { roomId: ID } },
  { name: 'native_browser_icon', method: 'icon', description: 'Read the bytes of the native tab\'s site icon; no data when it has none.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_show', method: 'show', description: 'Focus a native tab when it is the displayed one and return its page state.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_close', method: 'close', description: 'Close a native browser tab.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_state', method: 'state', description: 'Read the live page state of a native tab.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_navigate', method: 'navigate', description: 'Navigate a native tab to an HTTP(S) page. wait answers once the page has loaded and fails when it cannot load; without it the call starts the load and answers at once, even on a busy or loading tab.', args: { roomId: ID, tabId: ID, url: URL, wait: BOOL } },
  { name: 'native_browser_history', method: 'history', description: 'Move one entry back (-1) or forward (1) in the tab history.', args: { roomId: ID, tabId: ID, delta: { type: 'integer', enum: [-1, 1] } } },
  { name: 'native_browser_reload', method: 'reload', description: 'Reload the native tab. hard bypasses the browser cache. wait answers once the page has loaded and fails when it cannot load; without it the call answers at once.', args: { roomId: ID, tabId: ID, hard: BOOL, wait: BOOL } },
  { name: 'native_browser_stop', method: 'stop', description: 'Stop the native tab\'s current load.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_evaluate', method: 'evaluate', description: 'Evaluate a JavaScript expression in the native tab. live skips the busy/loading gates for read-only programs.', args: { roomId: ID, tabId: ID, expression: { type: 'string', minLength: 1, maxLength: 65536 }, awaitPromise: BOOL, live: BOOL } },
  { name: 'native_browser_add_init_script', method: 'addInitScript', description: 'Install a JavaScript program that runs at document start in the native tab.', args: { roomId: ID, tabId: ID, source: { type: 'string', minLength: 1, maxLength: 131072 }, runImmediately: BOOL } },
  { name: 'native_browser_remove_init_script', method: 'removeInitScript', description: 'Remove an init script previously installed on the native tab.', args: { roomId: ID, tabId: ID, identifier: { type: 'string', minLength: 1, maxLength: 128 } } },
  { name: 'native_browser_net_drain', method: 'netDrain', description: 'Drain the native tab\'s recorded network events after a sequence cursor.', args: { roomId: ID, tabId: ID, after: { type: 'integer', minimum: 0, maximum: 9007199254740991 }, limit: { type: 'integer', minimum: 1, maximum: 500 } } },
  { name: 'native_browser_nav_drain', method: 'navDrain', description: 'Drain the native tab\'s recorded navigation events after a sequence cursor.', args: { roomId: ID, tabId: ID, after: { type: 'integer', minimum: 0, maximum: 9007199254740991 }, limit: { type: 'integer', minimum: 1, maximum: 500 } } },
  { name: 'native_browser_mouse', method: 'mouse', description: 'Dispatch a mouse move, press, or release at viewport coordinates.', args: { roomId: ID, tabId: ID, type: ENUM('move', 'press', 'release'), x: INT(0, 100000), y: INT(0, 100000), button: ENUM('left', 'middle', 'right'), clickCount: INT(1, 3) } },
  { name: 'native_browser_wheel', method: 'wheel', description: 'Dispatch a mouse wheel event at viewport coordinates.', args: { roomId: ID, tabId: ID, x: INT(0, 100000), y: INT(0, 100000), deltaX: INT(-10000, 10000), deltaY: INT(-10000, 10000) } },
  { name: 'native_browser_key_event', method: 'keyEvent', description: 'Dispatch a raw key event (keyDown, keyUp, or char).', args: { roomId: ID, tabId: ID, type: ENUM('keyDown', 'keyUp', 'char'), key: SHORT, code: SHORT, text: TEXT16, windowsVirtualKeyCode: INT(0, 255), modifiers: INT(0, 15) } },
  { name: 'native_browser_insert_text', method: 'insertText', description: 'Insert text into the focused element of the native tab.', args: { roomId: ID, tabId: ID, text: { type: 'string', minLength: 1, maxLength: 65536 } } },
  { name: 'native_browser_device', method: 'device', description: 'Emulate viewport size, pixel ratio, page zoom in percent, touch, and user agent. When identity also sets a user agent, the last call wins.', args: { roomId: ID, tabId: ID, width: INT(1, 16384), height: INT(1, 16384), dpr: NUM(0.1, 8), mobile: BOOL, touch: BOOL, userAgent: { type: 'string', minLength: 0, maxLength: 512 }, responsive: BOOL, zoom: INT(25, 500) } },
  // The profile primitives: apply configures the tab's partition
  // session (proxy + unpacked extensions), identity sets the tab's
  // Emulation overrides, clear wipes the partition's storage. All are
  // tab-scoped — they name the profile through the tab.
  { name: 'native_browser_profile_apply', method: 'profileApply', description: 'Apply proxy and unpacked extension settings to the tab\'s profile partition. proxy "" means direct; non-directory or manifest-less extension paths are reported in notApplied, not loaded.', args: { roomId: ID, tabId: ID, proxy: { type: 'string', minLength: 0, maxLength: 512 }, extensions: EXTENSIONS } },
  { name: 'native_browser_identity', method: 'identity', description: 'Set the tab\'s user agent, locale, and timezone overrides; "" restores the real user agent and clears the overrides. When device also sets a user agent, the last call wins — Core decides precedence.', args: { roomId: ID, tabId: ID, userAgent: { type: 'string', minLength: 0, maxLength: 512 }, locale: { type: 'string', minLength: 0, maxLength: 64 }, timezone: { type: 'string', minLength: 0, maxLength: 64 } } },
  { name: 'native_browser_profile_clear', method: 'profileClear', description: 'Clear a profile partition\'s storage (cookies, storage, cache) for every tab sharing it, whether or not a tab is open. The partition folder stays on disk.', args: { profile: PROFILE } },
  { name: 'native_browser_screenshot', method: 'screenshot', description: 'Capture the native tab as a PNG or JPEG image.', args: { roomId: ID, tabId: ID, format: ENUM('png', 'jpeg') } },
  // The Fetch pause-and-answer loop: enable arms the debugger's request
  // pauses, wait long-polls the oldest queued one, answer dispatches the
  // CDP disposition. Pauses the Core never answers continue unchanged on
  // the bridge's own timer, so a dead Core cannot hang the page.
  { name: 'native_browser_fetch_enable', method: 'fetchEnable', description: 'Pause this tab\'s requests through the Fetch domain; responseStage also pauses responses.', args: { roomId: ID, tabId: ID, responseStage: BOOL } },
  { name: 'native_browser_fetch_disable', method: 'fetchDisable', description: 'Stop Fetch pauses on this tab, continuing every queued pause unchanged first.', args: { roomId: ID, tabId: ID } },
  { name: 'native_browser_fetch_wait', method: 'fetchWait', description: 'Return the oldest unanswered Fetch pause for this tab, waiting up to timeoutMs; one waiter per tab.', args: { roomId: ID, tabId: ID, timeoutMs: INT(0, 1000) } },
  { name: 'native_browser_fetch_answer', method: 'fetchAnswer', description: 'Answer a queued Fetch pause by requestId: fulfill, fail, continue, or continueResponse.', args: {
    roomId: ID, tabId: ID,
    requestId: { type: 'string', minLength: 1, maxLength: 128 },
    action: ENUM('fulfill', 'fail', 'continue', 'continueResponse'),
    url: { ...URL, optional: true },
    headers: { ...HEADERS, optional: true },
    status: { ...INT(100, 599), optional: true },
    responseHeaders: { ...HEADER_LIST, optional: true },
    bodyBase64: { type: 'string', minLength: 0, maxLength: 5592408, optional: true },
    errorReason: { ...ERROR_REASONS, optional: true },
  } },
  // The pending-security answers: an untrusted certificate or an open
  // HTTP sign-in prompt is reported on every page-carrying response and
  // resolved through these two. Both are live — the load that raised
  // them still holds the tab's busy gate.
  { name: 'native_browser_trust_certificate', method: 'trustCertificate', description: 'Trust the pending untrusted certificate on this tab for its host in the tab\'s profile; writes the trust file and returns { trusted: true } without reloading.', args: { roomId: ID, tabId: ID, host: { type: 'string', minLength: 1, maxLength: 253 } } },
  { name: 'native_browser_auth_answer', method: 'authAnswer', description: 'Answer the tab\'s open sign-in prompt by id — credentials, or cancel to decline; a stale id answers no_auth_prompt.', args: {
    roomId: ID, tabId: ID,
    id: { type: 'string', minLength: 1, maxLength: 128 },
    cancel: BOOL,
    username: { type: 'string', minLength: 0, maxLength: 256, optional: true },
    password: { type: 'string', minLength: 0, maxLength: 1024, optional: true },
  } },
  { name: 'native_desktop_notify', method: 'notify', description: 'Show a desktop notification from the NusaShell Desktop app, so it carries the app\'s own name and icon.', args: { title: { type: 'string', minLength: 1, maxLength: 256 }, body: { type: 'string', minLength: 0, maxLength: 4096 } } },
];

const advertised = tools.map(({ name, description, args }) => ({
  name,
  description,
  inputSchema: {
    type: 'object',
    properties: args,
    required: Object.keys(args).filter((key) => !args[key].optional),
    additionalProperties: false,
  },
}));

function object(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

// validateArguments checks one tools/call argument object against the
// tool's schema and returns an error description, or null when valid.
// Every declared property is required unless it is marked optional;
// undeclared keys are rejected.
function validateArguments(args, properties) {
  if (!object(args)) return 'arguments must be an object';
  for (const key of Object.keys(args)) {
    if (!Object.hasOwn(properties, key)) return `unknown argument "${key}"`;
  }
  for (const [key, schema] of Object.entries(properties)) {
    if (!Object.hasOwn(args, key)) {
      if (schema.optional) continue;
      return `missing argument "${key}"`;
    }
    const value = args[key];
    switch (schema.type) {
      case 'string':
        if (typeof value !== 'string') return `"${key}" must be a string`;
        if (schema.minLength !== undefined && value.length < schema.minLength) {
          return `"${key}" must be at least ${schema.minLength} characters`;
        }
        if (schema.maxLength !== undefined && value.length > schema.maxLength) {
          return `"${key}" must be at most ${schema.maxLength} characters`;
        }
        if (schema.pattern && !new RegExp(schema.pattern).test(value)) return `"${key}" has an invalid format`;
        break;
      case 'integer':
        if (typeof value !== 'number' || !Number.isInteger(value)) return `"${key}" must be an integer`;
        break;
      case 'number':
        if (typeof value !== 'number' || !Number.isFinite(value)) return `"${key}" must be a number`;
        break;
      case 'boolean':
        if (typeof value !== 'boolean') return `"${key}" must be a boolean`;
        break;
      case 'object':
        if (!object(value)) return `"${key}" must be an object`;
        for (const entry of Object.values(value)) {
          if (typeof entry !== 'string') return `"${key}" values must be strings`;
        }
        break;
      case 'array':
        if (!Array.isArray(value)) return `"${key}" must be an array`;
        if (schema.maxItems !== undefined && value.length > schema.maxItems) {
          return `"${key}" must have at most ${schema.maxItems} items`;
        }
        if (schema.items?.type === 'object') {
          for (const item of value) {
            if (!object(item) || Object.keys(item).length !== 2 ||
                typeof item.name !== 'string' || typeof item.value !== 'string') {
              return `"${key}" items must be { name, value } strings`;
            }
          }
          break;
        }
        for (const item of value) {
          if (typeof item !== 'string') return `"${key}" items must be strings`;
          if (schema.items?.minLength !== undefined && item.length < schema.items.minLength) {
            return `"${key}" items must be at least ${schema.items.minLength} characters`;
          }
          if (schema.items?.maxLength !== undefined && item.length > schema.items.maxLength) {
            return `"${key}" items must be at most ${schema.items.maxLength} characters`;
          }
        }
        break;
      default:
        return `"${key}" has an unsupported schema type`;
    }
    if (schema.enum && !schema.enum.includes(value)) return `"${key}" must be one of ${schema.enum.join(', ')}`;
    if (schema.minimum !== undefined && value < schema.minimum) return `"${key}" must be at least ${schema.minimum}`;
    if (schema.maximum !== undefined && value > schema.maximum) return `"${key}" must be at most ${schema.maximum}`;
  }
  return null;
}

async function dispatch(message, browser) {
  const id = message?.id;
  const error = (code, message) => ({ jsonrpc: '2.0', id: id ?? null, error: { code, message } });
  const result = (value) => ({ jsonrpc: '2.0', id, result: value });
  if (!object(message) || message.jsonrpc !== '2.0' || typeof message.method !== 'string' ||
      (id !== undefined && typeof id !== 'string' && !Number.isSafeInteger(id))) {
    return { ...error(-32600, 'Invalid Request'), id: null };
  }
  // Stateless: accept notifications without a response, but only requests can run tools.
  if (id === undefined) return null;
  switch (message.method) {
    case 'initialize':
      if (typeof message.params?.protocolVersion !== 'string' || !object(message.params.capabilities) ||
          typeof message.params.clientInfo?.name !== 'string' || typeof message.params.clientInfo?.version !== 'string') {
        return error(-32602, 'Invalid initialize parameters');
      }
      return result({
        protocolVersion: PROTOCOL,
        capabilities: { tools: {} },
        serverInfo: { name: 'nusashell-electron-browser', version },
      });
    case 'ping':
      return result({});
    case 'tools/list':
      return result({ tools: advertised });
    case 'tools/call': {
      const tool = tools.find(({ name }) => name === message.params?.name);
      if (!tool) return error(-32602, 'Unknown tool');
      const args = message.params.arguments;
      const toolError = (text) => result({ isError: true, content: [{ type: 'text', text }] });
      const invalid = validateArguments(args, tool.args);
      if (invalid) return toolError(`invalid_arguments: ${invalid}`);
      try {
        const value = await browser[tool.method](args);
        if (tool.method === 'screenshot') {
          return result({ content: [{ type: 'image', mimeType: value.mimeType, data: value.data.toString('base64') }] });
        }
        return result({ content: [{ type: 'text', text: JSON.stringify(value) }], structuredContent: value });
      } catch (cause) {
        return toolError(cause instanceof BrowserToolError ? cause.message : 'browser_failed: Native browser operation failed');
      }
    }
    default:
      return error(-32601, 'Method not found');
  }
}

class BrowserToolError extends Error {}

async function startBrowserMCP(browser, token) {
  if (typeof token !== 'string' || !/^[0-9a-f]{64}$/i.test(token)) {
    throw new Error(`${TOKEN_ENV} must be a 64-character hexadecimal token`);
  }
  const expected = Buffer.from(`Bearer ${token}`);
  const server = createServer({ headersTimeout: 5000, requestTimeout: 10000, maxHeaderSize: 8192 }, async (req, res) => {
    const status = (code) => res.writeHead(code, { Connection: 'close' }).end();
    if (req.headers.host !== server.address()?.address + ':' + server.address()?.port || req.headers.origin !== undefined) {
      return status(403);
    }
    const supplied = Buffer.from(req.headers.authorization ?? '');
    if (supplied.length !== expected.length || !timingSafeEqual(supplied, expected)) {
      res.setHeader('WWW-Authenticate', 'Bearer');
      return status(401);
    }
    if (req.url !== '/mcp') return status(404);
    if (req.method !== 'POST') {
      res.setHeader('Allow', 'POST');
      return status(405);
    }
    if (req.headers['content-type']?.split(';')[0].trim().toLowerCase() !== 'application/json') return status(415);
    if (Number(req.headers['content-length']) > MAX_BODY) return status(413);
    const version = req.headers['mcp-protocol-version'];
    if (version !== undefined && version !== PROTOCOL) return status(400);

    const chunks = [];
    let size = 0;
    try {
      // Do not destroy the request on early exit before sending the 413 response.
      for await (const chunk of req.iterator({ destroyOnReturn: false })) {
        size += chunk.length;
        if (size > MAX_BODY) return status(413);
        chunks.push(chunk);
      }
    } catch {
      return status(400);
    }

    let reply;
    try {
      const message = JSON.parse(Buffer.concat(chunks, size).toString('utf8'));
      reply = await dispatch(message, browser);
    } catch (cause) {
      reply = {
        jsonrpc: '2.0', id: null,
        error: cause instanceof SyntaxError ? { code: -32700, message: 'Parse error' } :
          { code: -32603, message: 'Internal error' },
      };
    }
    if (!reply) return status(202);
    res.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' }).end(JSON.stringify(reply));
  });
  server.maxConnections = 16;
  await new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(0, HOST, resolve);
  });
  return {
    url: `http://${HOST}:${server.address().port}/mcp`,
    close() {
      server.close();
      server.closeAllConnections();
    },
  };
}

module.exports = { BrowserToolError, startBrowserMCP, validateArguments, TOKEN_ENV };
