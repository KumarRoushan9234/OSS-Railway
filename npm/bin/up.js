'use strict';

// `oss-railway up`: pack a folder, send it to the panel and follow the deploy. No Git needed.

const fs = require('node:fs');
const path = require('node:path');
const zlib = require('node:zlib');

// Never sent: version control, installed dependencies (the build installs them) and secret files.
const SKIP = [/^\.git$/, /^node_modules$/, /^\.env(\..*)?$/, /^\.venv$/, /^__pycache__$/, /^\.DS_Store$/];
const MAX_UNPACKED = 1024 * 1024 * 1024;

function listFiles(root, dir = '', out = []) {
  for (const entry of fs.readdirSync(path.join(root, dir), { withFileTypes: true })) {
    if (SKIP.some((re) => re.test(entry.name))) continue;
    const rel = dir ? `${dir}/${entry.name}` : entry.name;
    if (entry.isDirectory()) listFiles(root, rel, out);
    else if (entry.isFile()) out.push(rel); // links are left out: the panel refuses them
  }
  return out;
}

// A ustar header holds a name of 100 bytes and a folder prefix of 155.
function splitName(name) {
  if (Buffer.byteLength(name) <= 100) return ['', name];
  for (let i = name.indexOf('/'); i !== -1; i = name.indexOf('/', i + 1)) {
    const prefix = name.slice(0, i);
    const rest = name.slice(i + 1);
    if (Buffer.byteLength(prefix) <= 155 && Buffer.byteLength(rest) <= 100) return [prefix, rest];
  }
  throw new Error(`path is too long to send: ${name}`);
}

function header(name, size, mode) {
  const h = Buffer.alloc(512);
  const [prefix, base] = splitName(name);
  const octal = (value, at, len) => h.write(value.toString(8).padStart(len - 1, '0'), at, len - 1, 'ascii');
  h.write(base, 0, 100);
  octal(mode, 100, 8);
  octal(0, 108, 8);
  octal(0, 116, 8);
  octal(size, 124, 12);
  octal(0, 136, 12);
  h.write('        ', 148, 8, 'ascii'); // the checksum is computed with spaces here
  h.write('0', 156, 1);
  h.write('ustar\u000000', 257, 8, 'binary');
  h.write(prefix, 345, 155);
  const sum = h.reduce((a, b) => a + b, 0);
  h.write(`${sum.toString(8).padStart(6, '0')}\u0000 `, 148, 8, 'binary');
  return h;
}

function pack(root) {
  const files = listFiles(root);
  if (!files.length) throw new Error(`nothing to send in ${root}`);
  const parts = [];
  let total = 0;
  for (const rel of files) {
    const file = path.join(root, rel);
    const data = fs.readFileSync(file);
    total += data.length;
    if (total > MAX_UNPACKED) throw new Error('the folder is larger than 1 GB');
    const executable = process.platform !== 'win32' && (fs.statSync(file).mode & 0o111) !== 0;
    parts.push(header(rel, data.length, executable || rel.endsWith('.sh') ? 0o755 : 0o644), data);
    parts.push(Buffer.alloc((512 - (data.length % 512)) % 512));
  }
  parts.push(Buffer.alloc(1024));
  return { files: files.length, data: zlib.gzipSync(Buffer.concat(parts)) };
}

// A token must not cross the internet unencrypted.
function panelBase(url) {
  const u = new URL(url);
  const local = /^(localhost|.*\.localhost|127\.|10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/.test(u.hostname);
  if (u.protocol !== 'https:' && !(u.protocol === 'http:' && local)) {
    throw new Error('use https:// (http is only for this computer or your home network)');
  }
  return u.origin;
}

function serviceName(dir) {
  const name = path.basename(path.resolve(dir)).toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^[^a-z]+|-+$/g, '').slice(0, 32);
  return name.length >= 2 ? name.replace(/-+$/, '') : 'app';
}

async function up({ dir = '.', name, url, token, log = console.log, wait = 3000 }) {
  const base = panelBase(url);
  const root = path.resolve(dir);
  const service = name || serviceName(root);
  const call = async (method, route, body, type) => {
    const res = await fetch(`${base}/api${route}`, {
      method,
      headers: { Authorization: `Bearer ${token}`, ...(type ? { 'Content-Type': type } : {}) },
      body,
    });
    const text = await res.text();
    let data = null;
    try {
      data = text ? JSON.parse(text) : null;
    } catch {
      // not JSON: report the status below
    }
    if (!res.ok) throw new Error(data?.error || `the panel answered ${res.status}`);
    return data;
  };

  const archive = pack(root);
  let found = (await call('GET', '/services')).find((s) => s.name === service);
  if (found && found.source !== 'upload') throw new Error(`${service} deploys from ${found.source}; pick another name with --name`);
  if (!found) {
    found = await call('POST', '/services', JSON.stringify({ name: service, source: 'upload' }), 'application/json');
    log(`Created ${service}`);
  }
  log(`Sending ${archive.files} files (${(archive.data.length / 1024 / 1024).toFixed(1)} MB)`);
  const { deployment } = await call('POST', `/services/${found.id}/upload`, archive.data, 'application/gzip');

  let last = '';
  for (;;) {
    const d = (await call('GET', `/services/${found.id}/deployments`)).find((x) => x.id === deployment);
    if (!d) throw new Error('the deployment disappeared');
    if (d.status !== last) log(d.status);
    last = d.status;
    if (d.status === 'failed' || d.status === 'cancelled') throw new Error(d.message || `the deploy ${d.status}`);
    if (d.status === 'pending') return log('Waiting for an admin to approve it in the dashboard.');
    if (d.status === 'live' || d.status === 'replaced') break;
    await new Promise((resolve) => setTimeout(resolve, wait));
  }
  const live = await call('GET', `/services/${found.id}`);
  for (const link of live.urls || []) log(link);
}

module.exports = { up, pack, listFiles, splitName, panelBase, serviceName };
