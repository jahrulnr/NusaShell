'use strict';

const { timingSafeEqual } = require('node:crypto');
const { createServer } = require('node:http');
const { version } = require('../package.json');

const HOST = '127.0.0.1';
const PROTOCOL = '2025-06-18';
const TOKEN_ENV = 'NUSASHELL_ELECTRON_BROWSER_MCP_TOKEN';
const MAX_BODY = 16 * 1024;
const ID = { type: 'string', minLength: 1, maxLength: 128, pattern: '^[A-Za-z0-9_-]+$' };
const URL = { type: 'string', minLength: 1, maxLength: 4096 };

const tools = [
  ['open', 'Open an HTTP(S) page in a new native browser tab.', { roomId: ID, url: URL }],
  ['list', 'List the native browser tabs in this room.', { roomId: ID }],
  ['navigate', 'Navigate a native tab to an HTTP(S) page.', { roomId: ID, tabId: ID, url: URL }],
  ['show', 'Focus a native tab when it is the displayed one and return its metadata.', { roomId: ID, tabId: ID }],
  ['close', 'Close a native browser tab.', { roomId: ID, tabId: ID }],
  ['snapshot', 'Read a bounded main-frame accessibility snapshot.', { roomId: ID, tabId: ID }],
  ['screenshot', 'Capture the visible native tab as PNG.', { roomId: ID, tabId: ID }],
].map(([operation, description, properties]) => ({
  name: `native_browser_${operation}`,
  description,
  inputSchema: { type: 'object', properties, required: Object.keys(properties), additionalProperties: false },
}));

function object(value) {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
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
      return result({ tools });
    case 'tools/call': {
      const tool = tools.find(({ name }) => name === message.params?.name);
      if (!tool) return error(-32602, 'Unknown tool');
      const args = message.params.arguments;
      const toolError = (text) => result({ isError: true, content: [{ type: 'text', text }] });
      const { properties, required } = tool.inputSchema;
      if (!object(args) || Object.keys(args).length !== required.length || required.some((key) => {
        const schema = properties[key];
        const value = args[key];
        return !Object.hasOwn(args, key) || typeof value !== 'string' || value.length < schema.minLength ||
          value.length > schema.maxLength || (schema.pattern && !new RegExp(schema.pattern).test(value));
      })) return toolError(`invalid_arguments: expected ${required.join(', ')}`);
      const operation = tool.name.slice('native_browser_'.length);
      try {
        const value = await browser[operation](args);
        if (operation === 'screenshot') {
          return result({ content: [{ type: 'image', mimeType: 'image/png', data: value.toString('base64') }] });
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

module.exports = { BrowserToolError, startBrowserMCP, TOKEN_ENV };
