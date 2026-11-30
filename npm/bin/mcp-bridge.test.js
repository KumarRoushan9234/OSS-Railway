'use strict';

const test = require('node:test');
const assert = require('node:assert');
const { PassThrough } = require('node:stream');
const { runBridge, endpoint } = require('./mcp-bridge');

function run(lines, fetchImpl) {
  const input = new PassThrough();
  const output = new PassThrough();
  const seen = [];
  output.on('data', (d) => seen.push(d.toString()));
  const done = runBridge({ url: 'https://panel.example', token: 'ossr_x', input, output, fetchImpl });
  input.end(lines.join('\n') + '\n');
  return done.then(() => seen.join('').split('\n').filter(Boolean));
}

test('forwards each request with the token and returns the reply as one line', async () => {
  const calls = [];
  const out = await run(['{"jsonrpc":"2.0","id":1,"method":"ping"}'], async (url, init) => {
    calls.push({ url, auth: init.headers.authorization, body: init.body });
    return new Response('{"jsonrpc":"2.0","id":1,\n"result":{}}', { status: 200 });
  });
  assert.deepStrictEqual(calls.map((c) => [c.url, c.auth]), [['https://panel.example/api/mcp', 'Bearer ossr_x']]);
  assert.deepStrictEqual(out, ['{"jsonrpc":"2.0","id":1,"result":{}}']);
});

test('a notification gets no reply', async () => {
  const out = await run(['{"jsonrpc":"2.0","method":"notifications/initialized"}'], async () => new Response(null, { status: 202 }));
  assert.deepStrictEqual(out, []);
});

test('replies stay in request order', async () => {
  const out = await run(['{"jsonrpc":"2.0","id":1,"method":"a"}', '{"jsonrpc":"2.0","id":2,"method":"b"}'], async (_u, init) => {
    const id = JSON.parse(init.body).id;
    if (id === 1) await new Promise((r) => setTimeout(r, 30));
    return new Response(JSON.stringify({ jsonrpc: '2.0', id, result: {} }), { status: 200 });
  });
  assert.deepStrictEqual(out.map((l) => JSON.parse(l).id), [1, 2]);
});

test('a refused token and an unreachable panel become protocol errors with the request id', async () => {
  const refused = await run(['{"jsonrpc":"2.0","id":7,"method":"ping"}'], async () => new Response('{}', { status: 401 }));
  assert.match(JSON.parse(refused[0]).error.message, /refused the token/);
  assert.strictEqual(JSON.parse(refused[0]).id, 7);
  const down = await run(['{"jsonrpc":"2.0","id":8,"method":"ping"}'], async () => { throw new Error('connect ECONNREFUSED'); });
  assert.match(JSON.parse(down[0]).error.message, /cannot reach the panel/);
});

test('rejects a bad panel address', () => {
  assert.throws(() => endpoint('ftp://x'), /https/);
  assert.throws(() => endpoint('nonsense'), /invalid panel address/);
});
