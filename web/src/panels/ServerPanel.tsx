import { useState } from 'react'
import { ago, api, bytes, type External, type PanelInfo } from '../api'
import { go, usePoll } from '../hooks'
import { Icon } from '../components/ui'

export interface ServerInfo {
  ports: { port: number; address: string; process: string; pid: number; container: string; public: boolean }[]
  containers: { id: string; name: string; image: string; state: string; status: string; ports: string; project: string; service_id: number; cpu: number; mem: number; mem_limit: number; size: string }[]
  volumes: { name: string; size: string; links: string }[]
  host: { cpus: number; mem: number; mem_total: number; disk: number; disk_total: number }
  allocation: Allocation
}

interface Allocation {
  services: { id: number; name: string; cpu: number; memory: number; cpu_used: number; mem_used: number; disk: string }[]
  cpu_limited: number
  memory_limited: number
  unlimited: number
  cpus: number
  memory_total: number
  warnings: string[]
}

// One bar per resource: each service's limit as a segment, the rest is unallocated.
function SplitBar({ label, parts, total, format }: { label: string; parts: { name: string; value: number }[]; total: number; format: (n: number) => string }) {
  const used = parts.reduce((n, p) => n + p.value, 0)
  return (
    <div className="stack" style={{ gap: 6 }}>
      <div className="spread" style={{ fontSize: 13 }}>
        <span className="muted">{label}</span>
        <span>
          {format(used)} <span className="faint">of {format(total)} allocated</span>
        </span>
      </div>
      <div style={{ display: 'flex', height: 10, borderRadius: 5, background: 'var(--sunken)', overflow: 'hidden', gap: 2 }}>
        {parts
          .filter((p) => p.value > 0)
          .map((p, i) => (
            <div
              key={p.name}
              title={`${p.name}: ${format(p.value)}`}
              style={{ width: Math.min(100, (p.value / (total || 1)) * 100) + '%', background: 'var(--accent)', opacity: 1 - (i % 4) * 0.2 }}
            />
          ))}
      </div>
    </div>
  )
}

function AllocationView({ a }: { a: Allocation }) {
  const cores = (n: number) => (Math.round(n * 100) / 100).toString() + ' cores'
  return (
    <section className="card panel stack">
      <h2>Allocation</h2>
      <SplitBar label="CPU" parts={a.services.map((s) => ({ name: s.name, value: s.cpu }))} total={a.cpus} format={cores} />
      <SplitBar label="Memory" parts={a.services.map((s) => ({ name: s.name, value: s.memory * 1048576 }))} total={a.memory_total} format={bytes} />
      {a.warnings.map((w) => (
        <span key={w} style={{ color: 'var(--warn)', fontSize: 13 }}>
          {w}
        </span>
      ))}
      {a.unlimited > 0 && (
        <span className="muted" style={{ fontSize: 13 }}>
          {a.unlimited} {a.unlimited === 1 ? 'service has' : 'services have'} no CPU or memory limit and can use the whole server. Set limits in each service's Settings → Resources.
        </span>
      )}
      {a.services.length > 0 && (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Service</th>
                <th>CPU limit · now</th>
                <th>Memory limit · now</th>
                <th className="hide-sm">Disk</th>
              </tr>
            </thead>
            <tbody>
              {a.services.map((s) => (
                <tr key={s.id} className="clickable" onClick={() => go(`/s/${s.id}/settings`)}>
                  <td>{s.name}</td>
                  <td>
                    {s.cpu ? cores(s.cpu) : <span className="faint">none</span>} · {s.cpu_used.toFixed(2)}
                  </td>
                  <td>
                    {s.memory ? s.memory + ' MB' : <span className="faint">none</span>} · {bytes(s.mem_used)}
                  </td>
                  <td className="muted hide-sm">{s.disk?.split(' ')[0] || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

export function Meter({ label, used, total, format }: { label: string; used: number; total: number; format: (n: number) => string }) {
  const pct = total ? Math.min(100, (used / total) * 100) : 0
  return (
    <div className="stack" style={{ gap: 6 }}>
      <div className="spread" style={{ fontSize: 13 }}>
        <span className="muted">{label}</span>
        <span>
          {format(used)} <span className="faint">/ {format(total)}</span>
        </span>
      </div>
      <div style={{ height: 6, borderRadius: 3, background: 'var(--sunken)', overflow: 'hidden' }} role="meter" aria-label={label} aria-valuenow={Math.round(pct)}>
        <div style={{ width: pct + '%', height: '100%', background: pct > 85 ? 'var(--danger)' : 'var(--accent)' }} />
      </div>
    </div>
  )
}

export interface SystemInfo {
  hostname: string
  os: string
  kernel: string
  arch: string
  cpu_model: string
  cpus: number
  memory: number
  swap: number
  swap_used: number
  disk: number
  disk_used: number
  uptime: number
  load: [number, number, number]
  docker: string
  storage_driver: string
  containers: number
  images: number
  panel: string
  caddy: string
  railpack: string
  public_ip: string
  panel_domain: string
  base_domain: string
}

export function since(seconds: number): string {
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  return d ? `${d}d ${h}h` : h ? `${h}h ${m}m` : `${m}m`
}

// What the machine is and what runs on it. Empty values are left out rather than shown as blanks.
export function SystemView({ s }: { s: SystemInfo }) {
  const all: [string, string][] = [
    ['Host', s.hostname],
    ['OS', s.os],
    ['Kernel', s.kernel && `${s.kernel} · ${s.arch}`],
    ['CPU', s.cpus ? `${s.cpus} cores${s.cpu_model ? ' · ' + s.cpu_model : ''}` : ''],
    ['Memory', s.memory ? bytes(s.memory) : ''],
    ['Swap', s.swap ? `${bytes(s.swap_used)} / ${bytes(s.swap)}` : s.memory ? 'none' : ''], // 'none' only when memory was read
    ['Disk', s.disk ? `${bytes(s.disk_used)} / ${bytes(s.disk)}` : ''],
    ['Uptime', s.uptime ? since(s.uptime) : ''],
    ['Load', s.uptime ? s.load.map((n) => n.toFixed(2)).join('  ') : ''],
    ['Panel', s.panel && 'v' + s.panel.replace(/^v/, '')],
    ['Docker', s.docker && `${s.docker} · ${s.storage_driver}`],
    ['Containers', s.docker ? `${s.containers} · ${s.images} images` : ''],
    ['Caddy', s.caddy],
    ['Railpack', s.railpack],
    ['Public IP', s.public_ip],
    ['Panel domain', s.panel_domain],
    ['App domain', s.base_domain],
  ]
  const facts = all.filter(([, v]) => v)
  if (facts.length === 0) return null
  return (
    <section className="card panel stack">
      <h2>System</h2>
      <dl className="facts">
        {facts.map(([k, v]) => (
          <div key={k}>
            <dt>{k}</dt>
            <dd>{v}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

// Everything on the machine: listening ports, every container (deployed here or not), volumes.
export function ServerPanel({ admin, browser, onAdopt }: { admin: boolean; browser: boolean; onAdopt: (c: External) => void }) {
  const [info] = usePoll(() => api<ServerInfo>('/server'), 10000)
  const [system] = usePoll(() => api<SystemInfo>('/system'), 60000)

  return (
    <aside className="card drawer" aria-label="Server">
      <div className="drawer-head" style={{ paddingBottom: 16, borderBottom: '1px solid var(--border)' }}>
        <div className="spread">
          <h1>Server</h1>
          <button className="ghost icon" onClick={() => go('/')} aria-label="Close">
            <Icon name="x" />
          </button>
        </div>
      </div>
      <div className="drawer-body">
        {!info ? (
          <p className="muted">Reading the server…</p>
        ) : (
          <>
            <section className="card panel stack">
              <div className="spread">
                <h2>Resources</h2>
                <span className="muted" style={{ fontSize: 13 }}>
                  {info.host.cpus} CPU cores
                </span>
              </div>
              <Meter label="Memory" used={info.host.mem} total={info.host.mem_total} format={bytes} />
              <Meter label="Disk" used={info.host.disk} total={info.host.disk_total} format={bytes} />
            </section>

            {admin && <PanelView download={browser} />}

            {system && <SystemView s={system} />}

            {info.allocation && <AllocationView a={info.allocation} />}

            <section className="stack" style={{ gap: 8 }}>
              <h2>Listening ports</h2>
              <div className="card table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Port</th>
                      <th>Address</th>
                      <th>Process</th>
                      <th>Container</th>
                    </tr>
                  </thead>
                  <tbody>
                    {info.ports.length === 0 && (
                      <tr>
                        <td colSpan={4} className="muted">
                          No listening ports found
                        </td>
                      </tr>
                    )}
                    {info.ports.map((p) => (
                      <tr key={p.address + p.port}>
                        <td>
                          <b>{p.port}</b>
                        </td>
                        <td>
                          <span className="row" style={{ gap: 6 }}>
                            <code>{p.address}</code>
                            {p.public && <span className="tag">public</span>}
                          </span>
                        </td>
                        <td className="muted">{p.process ? `${p.process} (${p.pid})` : '—'}</td>
                        <td className="muted">{p.container || '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>

            <section className="stack" style={{ gap: 8 }}>
              <h2>Containers</h2>
              <div className="card table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>CPU</th>
                      <th>Memory</th>
                      <th className="hide-sm">Disk</th>
                    </tr>
                  </thead>
                  <tbody>
                    {info.containers.map((c) => (
                      <tr key={c.id} className={c.service_id ? 'clickable' : undefined} onClick={c.service_id ? () => go(`/s/${c.service_id}`) : undefined}>
                        <td>
                          <span className="row" style={{ gap: 8, minWidth: 0 }}>
                            <span className={`dot ${c.state === 'running' ? 'ok' : c.state === 'exited' ? 'failed' : ''}`} title={c.status} />
                            <span className="stack" style={{ gap: 0, minWidth: 0 }}>
                              <span className="ellipsis">{c.name}</span>
                              <span className="faint ellipsis" style={{ fontSize: 12 }}>
                                {c.image}
                              </span>
                            </span>
                            {!c.service_id && (c.name === 'ossr-panel' || c.name === 'ossr-caddy' || c.name === 'ossr-tunnel') && <span className="tag">system</span>}
                            {!c.service_id && !c.name.startsWith('ossr-') && (
                              <button
                                className="tag"
                                style={{ cursor: 'pointer', background: 'var(--accent-soft)' }}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  onAdopt({ name: c.name, image: c.image, state: c.state, status: c.status, ports: c.ports, project: c.project, service_id: 0 })
                                }}
                              >
                                Adopt
                              </button>
                            )}
                          </span>
                        </td>
                        <td>{c.state === 'running' ? c.cpu.toFixed(1) + '%' : '—'}</td>
                        <td>{c.state === 'running' ? bytes(c.mem) : '—'}</td>
                        <td className="muted hide-sm">{c.size?.split(' ')[0] || '—'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>

            {info.volumes.length > 0 && (
              <section className="stack" style={{ gap: 8 }}>
                <h2>Volumes</h2>
                <div className="card list">
                  {info.volumes.map((v) => (
                    <div key={v.name} className="spread item">
                      <code className="ellipsis">{v.name}</code>
                      <span className="faint">{v.size}</span>
                    </div>
                  ))}
                </div>
              </section>
            )}
          </>
        )}
      </div>
    </aside>
  )
}

// The panel itself: its version, one-click update, and backups of its own data.
// download: the panel's backup holds the key to every secret, so only a browser session gets it.
function PanelView({ download }: { download: boolean }) {
  const [p, reload] = usePoll(() => api<PanelInfo>('/panel'), 60000)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')

  async function check() {
    setBusy('check')
    setError('')
    try {
      const r = await api<PanelInfo>('/panel?check=1')
      if (r.check_error) setError(r.check_error)
      reload()
    } finally {
      setBusy('')
    }
  }

  async function backup() {
    setBusy('backup')
    setError('')
    try {
      await api('/panel/backups', { method: 'POST' })
      reload()
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy('')
    }
  }

  async function update(from: string, to: string) {
    if (!confirm(`Update OSS Railway from ${from} to ${to}? The dashboard restarts, which takes about a minute. Apps keep running.`)) return
    setBusy('update')
    setError('')
    try {
      await api('/panel/update', { method: 'POST' })
    } catch (e) {
      setError((e as Error).message)
      setBusy('')
      return
    }
    // The panel goes away while its container is replaced; wait until the new version answers.
    const started = Date.now()
    let wentAway = false
    while (Date.now() - started < 4 * 60000) {
      await new Promise((r) => setTimeout(r, 3000))
      try {
        const r = await api<PanelInfo>('/panel')
        if (r.version === to) return location.reload()
        if (wentAway && !r.updating) {
          setError(`${to} did not start, so the panel went back to ${r.version}. Your data is unchanged.`)
          break
        }
      } catch {
        wentAway = true
      }
    }
    if (Date.now() - started >= 4 * 60000) setError('The update is taking longer than expected. Reload this page in a minute.')
    setBusy('')
    reload()
  }

  if (!p) return null
  const status =
    busy === 'update'
      ? 'Updating…'
      : p.update_available
        ? `v${p.latest} is available`
        : !p.version
          ? p.latest && `Newest release v${p.latest}`
          : p.checked
            ? `Up to date · checked ${ago(p.checked)}`
            : ''
  return (
    <section className="card panel stack">
      <div className="spread" style={{ flexWrap: 'wrap', rowGap: 8 }}>
        <span className="stack" style={{ gap: 2 }}>
          <h2>OSS Railway{p.version && ' v' + p.version}</h2>
          {status && (
            <span className="muted" style={{ fontSize: 13 }}>
              {status}
            </span>
          )}
        </span>
        {p.update_available ? (
          <button className="primary" disabled={!!busy} onClick={() => update(p.version, p.latest)}>
            {busy === 'update' ? 'Updating…' : `Update to v${p.latest}`}
          </button>
        ) : (
          <button disabled={!!busy} onClick={check}>
            {busy === 'check' ? 'Checking…' : 'Check for updates'}
          </button>
        )}
      </div>
      {error && <p className="error">{error}</p>}
      <div className="spread">
        <span className="muted">Panel backups</span>
        <button disabled={!!busy} onClick={backup}>
          {busy === 'backup' ? 'Backing up…' : 'Back up now'}
        </button>
      </div>
      {p.backups.slice(0, 3).map((b) => (
        <div key={b.id} className="spread" style={{ flexWrap: 'wrap', rowGap: 8 }}>
          <span className="stack ellipsis" style={{ gap: 2, flex: '1 1 200px' }}>
            <span className="ellipsis">{new Date(b.created * 1000).toLocaleString()}</span>
            <span className="muted" style={{ fontSize: 13 }}>
              {[b.note, bytes(b.size), b.offsite === 'ok' ? 'copied off-site' : b.offsite ? 'off-site copy failed' : ''].filter(Boolean).join(' · ')}
            </span>
          </span>
          {download && (
            <a className="button" href={`/api/backups/${b.id}/download`}>
              Download
            </a>
          )}
        </div>
      ))}
    </section>
  )
}
