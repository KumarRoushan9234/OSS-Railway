'use strict';

// stdio to HTTP bridge for MCP clients that start a local command (Claude Desktop, and others):
// every JSON-RPC line on stdin is POSTed to <panel>/api/mcp with the API token, and each reply is
// written back as one line. Nothing but protocol messages goes to stdout.

const readline = require('node:readline');

function rpcError(id, message) {
  return JSON.stringify({ jsonrpc: '2.0', id: id ?? null, error: { code: -32000, message } });
}

function endpoint(raw) {
  let url;
  try {
    url = new URL(raw);
  } catch {
    throw new Error(`invalid panel address: ${raw}`);
  }
  if (url.protocol !== 'https:' && url.protocol !== 'http:') throw new Error('the panel address must start with https:// or http://');
  return new URL('/api/mcp', url).href;
}

async function forward(url, token, line, fetchImpl) {
  let id;
  try {
    id = JSON.parse(line).id;
  } catch {
    return rpcError(null, 'invalid JSON');
  }
  try {
    const res = await fetchImpl(url, {
      method: 'POST',
      headers: { 'content-type': 'application/json', accept: 'application/json', authorization: `Bearer ${token}` },
      body: line,
      signal: AbortSignal.timeout(60_000),
    });
    const text = await res.text();
    if (res.status === 202 || text.trim() === '') return null; // a notification: no reply
    if (res.status === 401) return rpcError(id, 'the panel refused the token: create one in Settings → API tokens');
    return text.replace(/\n/g, '');
  } catch (err) {
    return rpcError(id, `cannot reach the panel: ${err.message}`);
  }
}

function runBridge({ url, token, input = process.stdin, output = process.stdout, fetchImpl = fetch }) {
  const target = endpoint(url);
  if (!token) throw new Error('missing token');
  const rl = readline.createInterface({ input });
  let queue = Promise.resolve();
  rl.on('line', (line) => {
    if (!line.trim()) return;
    queue = queue.then(async () => {
      const reply = await forward(target, token, line, fetchImpl);
      if (reply !== null) output.write(reply + '\n');
    });
  });
  return new Promise((resolve) => rl.on('close', () => queue.then(resolve)));
}

module.exports = { runBridge, endpoint };
