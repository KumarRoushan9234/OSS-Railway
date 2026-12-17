'use strict';

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const zlib = require('node:zlib');
const { up, pack, listFiles, panelBase, serviceName } = require('./up');

function folder(files) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ossr-up-'));
  for (const [name, body] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(dir, name)), { recursive: true });
    fs.writeFileSync(path.join(dir, name), body);
  }
  return dir;
}

test('secrets, dependencies and git data are never sent', () => {
  const dir = folder({ 'index.js': 'a', 'src/b.js': 'b', '.env': 'KEY=1', '.env.local': 'KEY=2', 'node_modules/x/i.js': 'x', '.git/config': 'g' });
  assert.deepStrictEqual(listFiles(dir).sort(), ['index.js', 'src/b.js']);
  const tar = zlib.gunzipSync(pack(dir).data);
  assert.ok(!tar.includes('KEY='), 'a .env value is in the archive');
});

test('a token is only sent over https or to a local panel', () => {
  assert.strictEqual(panelBase('https://panel.example.com/x'), 'https://panel.example.com');
  assert.strictEqual(panelBase('http://192.168.1.5:80'), 'http://192.168.1.5');
  assert.throws(() => panelBase('http://panel.example.com'));
});

test('names come from the folder', () => {
  assert.strictEqual(serviceName('/tmp/My Cool_App'), 'my-cool-app');
  assert.strictEqual(serviceName('/tmp/1'), 'app');
});

test('up creates the service, sends the folder and follows the deploy', async () => {
  const dir = folder({ 'index.html': '<h1>hi</h1>' });
  const seen = [];
  let polls = 0;
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      seen.push(`${req.method} ${req.url}`);
      assert.strictEqual(req.headers.authorization, 'Bearer ossr_t');
      const json = (v) => res.end(JSON.stringify(v));
      if (req.url === '/api/services' && req.method === 'GET') return json([]);
      if (req.url === '/api/services') return json({ id: 7, name: 'web', source: 'upload' });
      if (req.url === '/api/services/7/upload') return json({ deployment: 3 });
      if (req.url === '/api/services/7/deployments') return json([{ id: 3, status: polls++ ? 'live' : 'building' }]);
      return json({ urls: ['https://web.example.com'] });
    });
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const lines = [];
  await up({ dir, name: 'web', url: `http://127.0.0.1:${server.address().port}`, token: 'ossr_t', log: (l) => lines.push(l), wait: 1 });
  server.close();
  assert.ok(seen.includes('POST /api/services/7/upload'));
  assert.ok(lines.includes('https://web.example.com'), lines.join('\n'));
});
