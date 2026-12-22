// OSS Railway site. No libraries, no tracking. Everything degrades to readable static HTML.
const $ = (s, r = document) => r.querySelector(s)
const $$ = (s, r = document) => [...r.querySelectorAll(s)]
const reduced = matchMedia('(prefers-reduced-motion: reduce)').matches
const esc = (s) => s.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[c])

// ---- scroll reveal ----
const seen = 'IntersectionObserver' in window && new IntersectionObserver((entries) => {
  for (const e of entries) if (e.isIntersecting) { e.target.classList.add('in'); seen.unobserve(e.target) }
}, { rootMargin: '0px 0px -8% 0px' })
$$('.reveal').forEach((el) => (seen ? seen.observe(el) : el.classList.add('in')))

// ---- mobile menu ----
const menu = $('.menu')
menu?.addEventListener('click', () => menu.setAttribute('aria-expanded', $('.links').classList.toggle('open')))
$$('.links a').forEach((a) => a.addEventListener('click', () => { $('.links').classList.remove('open'); menu?.setAttribute('aria-expanded', 'false') }))

// ---- demo video: phones get the portrait cut (see <source media>), so its poster must match ----
const demo = $('.demo video')
if (demo && matchMedia('(max-width: 720px)').matches) demo.poster = 'demo-phone.jpg'

// ---- copy buttons ----
document.addEventListener('click', async (e) => {
  const btn = e.target.closest('[data-copy]')
  if (!btn) return
  const label = btn.textContent
  try { await navigator.clipboard.writeText(btn.dataset.copy); btn.textContent = 'Copied' } catch { btn.textContent = 'Press Ctrl+C' }
  setTimeout(() => (btn.textContent = label), 1500)
})

// ---- hero departure board: one service goes queued, building, checking, live, then the next one takes its place ----
const row = $('#next-row')
if (row && !reduced) {
  const next = [['worker', 'ghcr.io/you/worker'], ['api', 'github · you/api'], ['docs', 'nginx:alpine']]
  const stages = [['queued', 'QUEUED'], ['building', 'BUILDING'], ['checking', 'CHECKING'], ['live', 'LIVE']]
  const set = (s) => { const el = $('.st', row); el.dataset.s = s[0]; el.textContent = s[1] }
  let i = 0, step = 0
  const tick = () => {
    if (step === 0) { const [n, s] = next[i++ % next.length]; $('.name', row).textContent = n; $('.src', row).textContent = s }
    set(stages[step])
    step = (step + 1) % stages.length
    setTimeout(tick, step === 0 ? 3200 : 1400)
  }
  tick()
}

// ---- route map ----
const stages = [
  { t: 'You push', d: 'GitHub tells the panel about the push. Nothing runs in CI and no pipeline file is needed.', log: ['<span class="d">$</span> git push origin main', '<span class="g">→</span> webhook received', '  repo  you/shop', '  ref   main · a1b2c3d'] },
  { t: 'It builds', d: 'Railpack detects the language and builds an image. A Dockerfile in the repo is used instead if there is one.', log: ['<span class="a">==></span> detected node 22', '<span class="a">==></span> installing packages', '<span class="a">==></span> building image', '<span class="g">✓</span> image ready'] },
  { t: 'It checks', d: 'The new version must answer on its port before anything changes. A failed start is reported with the app\'s own output.', log: ['<span class="a">==></span> starting container', '<span class="a">==></span> waiting for PORT 3000', '<span class="g">✓</span> healthy after 4 s'] },
  { t: 'It switches', d: 'Caddy points the address at the new container. The old one keeps serving until that moment, and the last 3 builds stay for rollback.', log: ['<span class="a">==></span> route shop.203-0-113-7.sslip.io', '    <span class="d">v11 →</span> v12', '<span class="g">✓</span> old container stopped'] },
  { t: 'It\'s live', d: 'A real HTTPS certificate on the first request. Logs, metrics and crash alerts start straight away.', log: ['<span class="g">✓</span> https 200', '<span class="g">✓</span> certificate issued', '  logs     searchable for 7 days', '  alerts   crash, memory, deploy'] },
]
const line = $('#line')
if (line) {
  const stops = $$('.stop', line)
  let at = 0, timer
  const show = (n) => {
    at = n
    stops.forEach((s, k) => { s.setAttribute('aria-selected', k === n); s.classList.toggle('done', k < n) })
    line.style.setProperty('--p', n / (stops.length - 1))
    $('#stage-title').textContent = stages[n].t
    $('#stage-text').textContent = stages[n].d
    $('#stage-log').innerHTML = stages[n].log.join('\n')
  }
  const play = () => { clearInterval(timer); if (!reduced) timer = setInterval(() => show((at + 1) % stops.length), 4200) }
  stops.forEach((s, k) => s.addEventListener('click', () => { show(k); play() }))
  show(0)
  if ('IntersectionObserver' in window) new IntersectionObserver((es) => (es[0].isIntersecting ? play() : clearInterval(timer))).observe($('#route-app'))
}

// ---- install terminal: tabs + typing ----
const installs = {
  laptop: {
    cmd: 'npx oss-railway setup root@203.0.113.7',
    out: ['==> Connecting over SSH', '==> Running the installer on 203.0.113.7', '==> Pulling ghcr.io/kumarroushan9234/oss-railway:latest', '==> Starting panel', '', 'OSS Railway is running.', '  Open:        https://203-0-113-7.sslip.io', '  Setup code:  XXXX-XXXX'],
  },
  vps: {
    cmd: 'curl -fsSL https://raw.githubusercontent.com/KumarRoushan9234/OSS-Railway/main/install.sh | sh',
    out: ['==> Checking system', '==> System: ubuntu amd64', '==> Docker already installed', '==> Pulling ghcr.io/kumarroushan9234/oss-railway:latest', '==> Starting panel', '', 'OSS Railway is running.', '  Open:        https://203-0-113-7.sslip.io', '  Setup code:  XXXX-XXXX'],
  },
  docker: {
    cmd: 'docker network create ossr && docker run -d --name ossr-panel --network ossr --restart unless-stopped -v /var/run/docker.sock:/var/run/docker.sock -v ossr-data:/data -v /proc:/host/proc:ro -v /:/host/root:ro --cap-add SYS_PTRACE --add-host host.docker.internal:host-gateway -e OSSR_PUBLIC_IP=203.0.113.7 ghcr.io/kumarroushan9234/oss-railway',
    out: ['==> Panel started; it starts Caddy on ports 80 and 443 itself', '', '$ docker exec ossr-panel cat /data/setup-code', 'XXXX-XXXX', '', 'Open: https://203-0-113-7.sslip.io  (http://localhost on your own computer; leave out OSSR_PUBLIC_IP there)'],
  },
}
const termEl = $('#term-out')
let typing = 0
function typeInstall(key) {
  if (!termEl) return
  const { cmd, out } = installs[key]
  const run = ++typing
  const paint = (typed, lines) =>
    (termEl.innerHTML = `<span class="p">$</span> ${esc(typed)}${typed.length < cmd.length ? '<span class="caret"></span>' : ''}\n` +
      lines.map((l) => (l.startsWith('==>') ? `<span class="c">${esc(l)}</span>` : /running|Open|Setup/.test(l) ? `<span class="ok">${esc(l)}</span>` : esc(l))).join('\n'))
  $('#copy-install')?.setAttribute('data-copy', cmd)
  if (reduced) return paint(cmd, out)
  let n = 0
  const type = () => {
    if (run !== typing) return
    n = Math.min(cmd.length, n + 3)
    paint(cmd.slice(0, n), [])
    if (n < cmd.length) return setTimeout(type, 14)
    let k = 0
    const lines = () => {
      if (run !== typing) return
      paint(cmd, out.slice(0, ++k))
      if (k < out.length) setTimeout(lines, 260)
    }
    setTimeout(lines, 300)
  }
  type()
}
$$('[data-install]').forEach((t) => t.addEventListener('click', () => {
  $$('[data-install]').forEach((o) => o.setAttribute('aria-selected', o === t))
  typeInstall(t.dataset.install)
}))
if (termEl && 'IntersectionObserver' in window) {
  const io = new IntersectionObserver((es) => { if (es[0].isIntersecting) { io.disconnect(); typeInstall('laptop') } })
  io.observe(termEl)
} else typeInstall('laptop')

// ---- feature filter ----
$$('.filters .chip').forEach((c) => c.addEventListener('click', () => {
  $$('.filters .chip').forEach((o) => o.setAttribute('aria-pressed', o === c))
  $$('.dir tbody tr').forEach((r) => (r.hidden = c.dataset.cat !== 'all' && r.dataset.cat !== c.dataset.cat))
}))

// ---- docs table of contents: highlight the section being read ----
const toc = $$('.toc a')
if (toc.length && 'IntersectionObserver' in window) {
  const io = new IntersectionObserver((es) => {
    for (const e of es) if (e.isIntersecting) toc.forEach((a) => a.classList.toggle('on', a.getAttribute('href') === '#' + e.target.id))
  }, { rootMargin: '-80px 0px -70% 0px' })
  $$('.doc article').forEach((a) => io.observe(a))
}
