import { useEffect, useState } from 'react'
import { ago, api, bytes, duration, formatEnv, parseEnv, sourceLabel, urlKey, type Deployment, type Point, type Project, type Service, type Uptime } from '../api'
import { go, useFlash, usePoll } from '../hooks'
import { Icon, kindIcon, Logs, Sparkline } from '../components/ui'
import { Explain, LogSearch } from '../components/LogSearch'
import { ServiceTunnels } from './Tunnels'
import { Terminal } from './Terminal'

interface CronJob {
  id: number
  name: string
  schedule: string
  command: string
  enabled: boolean
  last_run: number
  last_status: string
  next: number
}

interface CronRun {
  id: number
  started: number
  finished: number
  status: string
  exit_code: number
  output: string
  trigger: string
}

function until(ts: number): string {
  const s = ts - Date.now() / 1000
  if (s < 60) return 'in under a minute'
  if (s < 3600) return `in ${Math.round(s / 60)}m`
  if (s < 86400) return `in ${Math.round(s / 3600)}h`
  return `in ${Math.round(s / 86400)}d`
}

interface Backup {
  id: number
  file: string
  size: number
  status: string
  created: number
  note: string
  offsite: string
  tested: number
  test_result: string
}

const active = ['queued', 'building', 'deploying']

// Side panel for one service, over the canvas. Tabs live in the URL: #/s/12/logs
export function ServicePanel({ service: s, services, projects, browser, tab, first, admin, onChange }: { service: Service; services: Service[]; projects: Project[]; browser: boolean; tab: string; first: boolean; admin: boolean; onChange: () => void }) {
  const [error, setError] = useState('')
  const [openLog, setOpenLog] = useState<number | null>(null)
  const [deployments, reloadDeployments] = usePoll(() => api<Deployment[]>(`/services/${s.id}/deployments`), 4000, [s.id])
  const isDb = s.kind === 'database'
  const isExt = s.source === 'external'
  const tabs = isExt ? ['logs', 'metrics', 'settings'] : ['deployments', 'logs', 'variables', 'metrics', ...(isDb ? [] : ['cron']), ...(isDb || s.volume ? ['backups'] : []), 'settings']
  // Only an admin may change an adopted container.
  const canRun = admin || !isExt
  // A shell is for an admin in a browser: a token can't open one.
  if (admin && browser && s.status === 'running') tabs.splice(tabs.length - 1, 0, 'terminal')
  // An adopted container has no deployments: open on its logs.
  if (isExt && (tab === 'deployments' || tab === 'variables' || tab === 'backups' || tab === 'cron')) tab = 'logs'

  // Open the log of a running deploy automatically.
  useEffect(() => {
    const running = deployments?.find((d) => active.includes(d.status) || d.status === 'pending')
    if (running && openLog === null) setOpenLog(running.id)
  }, [deployments, openLog])

  async function act(fn: () => Promise<unknown>) {
    setError('')
    try {
      await fn()
    } catch (e) {
      setError((e as Error).message)
    }
  }

  const deploy = () =>
    act(async () => {
      const { deployment } = await api<{ deployment: number }>(`/services/${s.id}/deploy`, { method: 'POST' })
      setOpenLog(deployment)
      go(`/s/${s.id}/deployments`)
      reloadDeployments()
      onChange()
    })

  return (
    <aside className="card drawer" aria-label={s.name}>
      <div className="drawer-head">
        <div className="spread" style={{ alignItems: 'flex-start' }}>
          <div className="stack" style={{ gap: 4, minWidth: 0 }}>
            <div className="row">
              <span className="faint">
                <Icon name={kindIcon(s.source)} />
              </span>
              <h1 className="ellipsis">{s.name}</h1>
              <span className={`dot ${s.status}`} title={s.status} />
            </div>
            {s.urls.map((u) => (
              <a key={u} className="row" style={{ color: 'var(--accent)', fontSize: 13, gap: 4, minWidth: 0 }} href={u} target="_blank" rel="noreferrer" title={u}>
                <span className="ellipsis">{u.replace(/^https?:\/\//, '')}</span> <Icon name="external" size={12} />
              </a>
            ))}
          </div>
          <div className="row">
            {canRun && s.status === 'running' && (
              <button className={isDb || isExt ? undefined : 'hide-sm'} onClick={() => act(() => api(`/services/${s.id}/restart`, { method: 'POST' }).then(onChange))}>
                Restart
              </button>
            )}
            {canRun && s.status === 'running' && (isExt || isDb) && (
              <button onClick={() => act(() => api(`/services/${s.id}/stop`, { method: 'POST' }).then(onChange))}>Stop</button>
            )}
            {canRun && isExt && s.status !== 'running' && (
              <button className="primary" onClick={() => act(() => api(`/services/${s.id}/start`, { method: 'POST' }).then(onChange))}>
                Start
              </button>
            )}
            {!isExt && !(isDb && s.status === 'running') && (
              <button className="primary" onClick={deploy}>
                {isDb ? 'Start' : 'Deploy'}
              </button>
            )}
            <button className="ghost icon" onClick={() => go('/')} aria-label="Close">
              <Icon name="x" />
            </button>
          </div>
        </div>
        <nav className="tabs">
          {tabs.map((t) => (
            <a key={t} href={`#/s/${s.id}/${t}`} className={tab === t ? 'active' : undefined}>
              {t[0].toUpperCase() + t.slice(1)}
            </a>
          ))}
        </nav>
      </div>
      <div className="drawer-body">
        {error && <p className="error">{error}</p>}
        {tab === 'deployments' && (
          <div className="card list">
            {deployments?.length === 0 && (
              <div style={{ padding: 32, display: 'grid', placeItems: 'center' }}>
                <button className="primary" onClick={deploy}>
                  Deploy now
                </button>
              </div>
            )}
            {deployments?.map((d) => (
              <div key={d.id} style={{ borderTop: d === deployments[0] ? 0 : '1px solid var(--border)' }}>
                <button className="ghost" style={{ width: '100%', height: 44, justifyContent: 'space-between', fontWeight: 400 }} onClick={() => setOpenLog(openLog === d.id ? -1 : d.id)}>
                  <span className="row" style={{ minWidth: 0, flex: 1 }}>
                    <span className={`dot ${d.status}`} />
                    <span style={{ minWidth: 72, textAlign: 'left' }}>{d.status}</span>
                    {d.commit && <code className="faint">{d.commit}</code>}
                    <span className="muted ellipsis hide-sm">{d.message}</span>
                  </span>
                  <span className="faint">
                    {duration(d.created, d.finished)} · {ago(d.created)}
                  </span>
                </button>
                {openLog === d.id && (
                  <div className="stack" style={{ padding: '0 12px 12px' }}>
                    {(active.includes(d.status) || d.status === 'pending') && (
                      <div className="row">
                        {d.status === 'pending' && admin && (
                          <button className="primary" onClick={() => act(() => api(`/deployments/${d.id}/approve`, { method: 'POST' }).then(reloadDeployments))}>
                            Approve
                          </button>
                        )}
                        <button onClick={() => act(() => api(`/deployments/${d.id}/cancel`, { method: 'POST' }).then(reloadDeployments))}>{d.status === 'pending' ? 'Reject' : 'Cancel'}</button>
                      </div>
                    )}
                    {d.status === 'pending' ? <p className="muted">{d.message}</p> : <Logs src={`/api/deployments/${d.id}/logs`} />}
                    {d.status === 'failed' && <Explain serviceId={s.id} deployment={d.id} />}
                    {d.image && d.status === 'replaced' && (
                      <div>
                        <button
                          onClick={() =>
                            act(async () => {
                              const { deployment } = await api<{ deployment: number }>(`/deployments/${d.id}/rollback`, { method: 'POST' })
                              setOpenLog(deployment)
                              reloadDeployments()
                            })
                          }
                        >
                          Redeploy this version
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
        {tab === 'logs' && <ServiceLogs s={s} />}
        {tab === 'variables' && <Variables s={s} services={services} first={first && deployments?.length === 0} onDeploy={deploy} onError={setError} onChange={onChange} />}
        {tab === 'metrics' && <Metrics s={s} onError={setError} onChange={onChange} />}
        {tab === 'backups' && <Backups s={s} onError={setError} />}
        {tab === 'cron' && <Cron s={s} onError={setError} />}
        {tab === 'terminal' && <Terminal key={s.id} serviceId={s.id} />}
        {tab === 'settings' && <Settings s={s} projects={projects} admin={admin} onError={setError} onChange={onChange} />}
      </div>
    </aside>
  )
}

function Variables({ s, services, first, onDeploy, onError, onChange }: { s: Service; services: Service[]; first: boolean; onDeploy: () => void; onError: (e: string) => void; onChange: () => void }) {
  const [raw, setRaw] = useState<string | null>(null)
  const [saved, flash] = useFlash()
  useEffect(() => {
    api<Record<string, string>>(`/services/${s.id}/env`).then((v) => setRaw(formatEnv(v)), (e) => onError(e.message))
  }, [s.id, onError])
  const refs = s.kind === 'database' ? [] : services.filter((x) => x.kind === 'database' && x.id !== s.id).map((x) => ({ key: urlKey(x.source), ref: `\${{${x.name}.${urlKey(x.source)}}}` }))

  async function save(andDeploy: boolean) {
    onError('')
    try {
      await api(`/services/${s.id}/env`, { method: 'PUT', body: parseEnv(raw ?? '') })
      flash('saved')
      onChange()
      if (andDeploy) onDeploy()
    } catch (e) {
      onError((e as Error).message)
    }
  }

  if (raw === null) return null
  return (
    <div className="stack">
      <textarea rows={14} value={raw} onChange={(e) => setRaw(e.target.value)} spellCheck={false} placeholder="KEY=value" aria-label="Variables" />
      {refs.length > 0 && (
        <div className="row wrap">
          {refs.map((r) => (
            <button key={r.ref} className="ghost" style={{ height: 28 }} onClick={() => setRaw((raw.trim() ? raw.trim() + '\n' : '') + `${r.key}=${r.ref}`)}>
              <code>{r.ref}</code>
            </button>
          ))}
        </div>
      )}
      <div className="row">
        {first ? (
          <button className="primary" onClick={() => save(true)}>
            Save and deploy
          </button>
        ) : (
          <>
            <button className="primary" onClick={() => save(false)}>
              {saved ? 'Saved' : 'Save'}
            </button>
            {s.kind !== 'database' && <button onClick={() => save(true)}>Save and redeploy</button>}
          </>
        )}
      </div>
    </div>
  )
}

// CPU and memory limits beside the usage they bound. Saving applies them to the running
// container at once; no redeploy.
function Resources({ s, onError, onChange }: { s: Service; onError: (e: string) => void; onChange: () => void }) {
  const [cpu, setCpu] = useState(s.cpu ? String(s.cpu) : '')
  const [memory, setMemory] = useState(s.memory ? String(s.memory) : '')
  const [saved, flash] = useFlash()
  async function save(e: React.FormEvent) {
    e.preventDefault()
    onError('')
    try {
      await api(`/services/${s.id}`, { method: 'PATCH', body: { cpu: Number(cpu) || 0, memory: Number(memory) || 0 } })
      flash('saved')
      onChange()
    } catch (err) {
      onError((err as Error).message)
    }
  }
  return (
    <form className="card panel stack" onSubmit={save}>
      <h2>Resources</h2>
      <div className="two">
        <label>
          CPU limit (cores) <input type="number" min={0} max={64} step={0.25} value={cpu} onChange={(e) => setCpu(e.target.value)} placeholder="No limit" />
        </label>
        <label>
          Memory limit (MB) <input type="number" min={0} step={64} value={memory} onChange={(e) => setMemory(e.target.value)} placeholder="No limit" />
        </label>
      </div>
      <Usage s={s} onApply={(c, m) => (setCpu(String(c)), setMemory(String(m)))} />
      <div>
        <button className="primary">{saved === 'saved' ? 'Saved' : 'Save'}</button>
      </div>
    </form>
  )
}

function Metrics({ s, onError, onChange }: { s: Service; onError: (e: string) => void; onChange: () => void }) {
  const [range, setRange] = useState('1h')
  const [points] = usePoll(() => api<Point[]>(`/services/${s.id}/metrics?range=${range}`), 15000, [s.id, range])
  const last = points?.[points.length - 1]
  const charts: [string, (p: Point) => number, (v: number) => string][] = [
    ['CPU', (p) => p.cpu, (v) => v.toFixed(1) + '%'],
    ['Memory', (p) => p.mem, bytes],
    ['Network in', (p) => p.net_rx, (v) => bytes(v) + '/s'],
    ['Network out', (p) => p.net_tx, (v) => bytes(v) + '/s'],
  ]
  return (
    <div className="stack">
      <Resources s={s} onError={onError} onChange={onChange} />
      {s.check_path && <UptimeCard s={s} />}
      <div className="segmented" style={{ justifySelf: 'start' }}>
        {['1h', '24h', '7d'].map((r) => (
          <button key={r} className={range === r ? 'on' : undefined} onClick={() => setRange(r)}>
            {r}
          </button>
        ))}
      </div>
      {!points || points.length < 2 || !last ? (
        <p className="muted">Collecting data…</p>
      ) : (
        <div className="charts">
          {charts.map(([label, get, fmt]) => (
            <div key={label} className="card chart">
              <div className="spread">
                <span className="muted">{label}</span>
                <span>{fmt(get(last))}</span>
              </div>
              <Sparkline values={points.map(get)} height={110} />
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

const pct = (v: number | null) => (v === null ? '–' : v === 100 ? '100%' : v.toFixed(2) + '%')

function UptimeCard({ s }: { s: Service }) {
  const [u] = usePoll(() => api<Uptime>(`/services/${s.id}/uptime`), 30000, [s.id, s.check_path])
  if (!u) return null
  const state = u.up === null ? 'Waiting for the first check' : u.up ? `Up · ${u.ms} ms` : `Down · ${u.error}`
  return (
    <div className="card chart stack" style={{ gap: 12 }}>
      <div className="spread" style={{ flexWrap: 'wrap', rowGap: 8 }}>
        <span className="row" style={{ minWidth: 0 }}>
          <span className={`dot ${u.up === null ? '' : u.up ? 'live' : 'failed'}`} />
          <span className="ellipsis">{state}</span>
        </span>
        <span className="muted mono" style={{ fontSize: 13 }}>
          24h {pct(u.day)} · 7d {pct(u.week)} · 30d {pct(u.month)}
        </span>
      </div>
      <div className="bars" role="img" aria-label={`Uptime over 30 days: ${pct(u.month)}`}>
        {u.days.map((d, i) => (
          <span key={i} className={d < 0 ? '' : d >= 99.5 ? 'up' : d >= 90 ? 'partial' : 'down'} title={`${daysAgo(u.days.length - 1 - i)}: ${d < 0 ? 'no data' : pct(d)}`} />
        ))}
      </div>
    </div>
  )
}

function daysAgo(n: number) {
  if (n === 0) return 'Today'
  return new Date(Date.now() - n * 86400000).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

function Backups({ s, onError }: { s: Service; onError: (e: string) => void }) {
  const [backups, reload] = usePoll(() => api<Backup[]>(`/services/${s.id}/backups`), 15000, [s.id])
  const [busy, setBusy] = useState('')
  const [done, flash] = useFlash()

  async function run(label: string, path: string) {
    setBusy(label)
    onError('')
    try {
      await api(path, { method: 'POST' })
      if (label.startsWith('restore')) flash('Restored. The data from before is kept as the newest backup.')
      reload()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="stack">
      <div className="row">
        <button className="primary" disabled={!!busy} onClick={() => run('backup', `/services/${s.id}/backups`)}>
          {busy === 'backup' ? 'Backing up…' : 'Back up now'}
        </button>
        {done && <span style={{ color: 'var(--accent)', fontSize: 13 }}>{done}</span>}
      </div>
      <div className="card list">
        {backups?.length === 0 && <p className="muted item">Daily backups run at 03:00.</p>}
        {backups?.map((b) => (
          <div key={b.id} className="spread item" style={{ flexWrap: 'wrap', rowGap: 8 }}>
            <span className="stack ellipsis" style={{ gap: 2, flex: '1 1 200px' }}>
              <span className="row ellipsis">
                <span className={`dot ${b.status === 'ok' ? 'ok' : 'failed'}`} />
                <code className="ellipsis">{b.file}</code>
              </span>
              <span className="faint" style={{ fontSize: 12 }}>
                {bytes(b.size)} · {ago(b.created)}
                {b.note && ` · ${b.note}`}
                {b.tested > 0 && b.test_result === 'ok' && ` · restore tested ${ago(b.tested)}`}
                {b.tested > 0 && b.test_result !== 'ok' && (
                  <span title={b.test_result} style={{ color: 'var(--danger)' }}>
                    {' '}
                    · restore test failed
                  </span>
                )}
                {b.offsite === 'ok' && ' · copied off-site'}
                {b.offsite && b.offsite !== 'ok' && (
                  <span title={b.offsite} style={{ color: 'var(--danger)' }}>
                    {' '}
                    · off-site copy failed
                  </span>
                )}
              </span>
            </span>
            {b.status === 'ok' && (
              <span className="row">
                <button disabled={!!busy} onClick={() => run('test-' + b.id, `/services/${s.id}/backups/${b.id}/test`)}>
                  {busy === 'test-' + b.id ? 'Testing…' : 'Test'}
                </button>
                <a className="button" href={`/api/backups/${b.id}/download`}>
                  Download
                </a>
                <button
                  disabled={!!busy}
                  onClick={() => {
                    if (confirm(`Replace the data of ${s.name} with ${b.file}? What is there now is backed up first.`)) run('restore-' + b.id, `/services/${s.id}/backups/${b.id}/restore`)
                  }}
                >
                  {busy === 'restore-' + b.id ? 'Restoring…' : 'Restore'}
                </button>
              </span>
            )}
          </div>
        ))}
      </div>
    </div>
  )
}

// Scheduled commands, each run in a fresh container of the app's live image.
function Cron({ s, onError }: { s: Service; onError: (e: string) => void }) {
  const [jobs, reload] = usePoll(() => api<CronJob[]>(`/services/${s.id}/cron`), 5000, [s.id])
  const [form, setForm] = useState({ name: '', schedule: '', command: '' })
  const [open, setOpen] = useState<number | null>(null)

  async function act(fn: () => Promise<unknown>) {
    onError('')
    try {
      await fn()
      reload()
    } catch (e) {
      onError((e as Error).message)
    }
  }

  return (
    <div className="stack">
      <form
        className="card panel stack"
        onSubmit={(e) => {
          e.preventDefault()
          act(async () => {
            await api(`/services/${s.id}/cron`, { method: 'POST', body: form })
            setForm({ name: '', schedule: '', command: '' })
          })
        }}
      >
        <div className="two">
          <label>
            Name <input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="nightly-cleanup" required />
          </label>
          <label>
            Schedule <input value={form.schedule} onChange={(e) => setForm({ ...form, schedule: e.target.value })} placeholder="0 3 * * *" required />
          </label>
        </div>
        <label>
          Command <input className="mono" value={form.command} onChange={(e) => setForm({ ...form, command: e.target.value })} placeholder="npm run cleanup" required />
        </label>
        <div>
          <button className="primary">Add cron job</button>
        </div>
      </form>
      <div className="card list">
        {jobs?.length === 0 && <p className="muted item">No cron jobs. Times are the server's.</p>}
        {jobs?.map((j) => (
          <div key={j.id} className="item stack" style={{ gap: 8 }}>
            <div className="spread" style={{ flexWrap: 'wrap', rowGap: 8 }}>
              <span className="stack ellipsis" style={{ gap: 2, flex: '1 1 200px' }}>
                <span className="row ellipsis">
                  <span className={`dot ${j.last_status === 'ok' ? 'ok' : j.last_status === 'failed' ? 'failed' : j.last_status === 'running' ? 'building' : ''}`} title={j.last_status || 'never run'} />
                  <b>{j.name}</b>
                  <code className="faint">{j.schedule}</code>
                </span>
                <span className="faint ellipsis" style={{ fontSize: 12 }}>
                  <code>{j.command}</code> · {j.enabled ? (j.next ? 'next ' + until(j.next) : 'never matches') : 'paused'}
                  {j.last_run ? ` · last ${ago(j.last_run)}` : ''}
                </span>
              </span>
              <span className="row">
                <button onClick={() => act(() => api(`/cron/${j.id}/run`, { method: 'POST' }).then(() => setOpen(j.id)))}>Run</button>
                <button onClick={() => act(() => api(`/cron/${j.id}`, { method: 'PATCH', body: { enabled: !j.enabled } }))}>{j.enabled ? 'Pause' : 'Resume'}</button>
                <button className="ghost" onClick={() => setOpen(open === j.id ? null : j.id)}>
                  Runs
                </button>
                <button className="ghost danger" onClick={() => confirm(`Delete the cron job ${j.name}?`) && act(() => api(`/cron/${j.id}`, { method: 'DELETE' }))}>
                  Delete
                </button>
              </span>
            </div>
            {open === j.id && <CronRuns id={j.id} />}
          </div>
        ))}
      </div>
    </div>
  )
}

function CronRuns({ id }: { id: number }) {
  const [runs] = usePoll(() => api<CronRun[]>(`/cron/${id}/runs`), 3000, [id])
  if (!runs) return null
  if (runs.length === 0) return <p className="muted">No runs yet.</p>
  return (
    <div className="stack" style={{ gap: 8 }}>
      {runs.map((r) => (
        <div key={r.id} className="stack" style={{ gap: 4 }}>
          <span className="row faint" style={{ fontSize: 12 }}>
            <span className={`dot ${r.status === 'ok' ? 'ok' : r.status === 'failed' ? 'failed' : 'building'}`} />
            {ago(r.started)} · {r.trigger}
            {r.finished ? ` · ${duration(r.started, r.finished)}` : ' · running'}
            {r.status === 'failed' && r.exit_code > 0 && ` · exit ${r.exit_code}`}
          </span>
          {r.output && <pre className="logs" style={{ maxHeight: 200, margin: 0 }}>{r.output}</pre>}
        </div>
      ))}
    </div>
  )
}

// Live tail, or search through the last 7 days of stored logs.
function ServiceLogs({ s }: { s: Service }) {
  const [q, setQ] = useState('')
  const [mode, setMode] = useState<'live' | 'search'>('live')
  return (
    <div className="stack" style={{ gap: 8 }}>
      <div className="row">
        <div className="segmented">
          <button className={mode === 'live' ? 'on' : undefined} onClick={() => setMode('live')}>
            Live
          </button>
          <button className={mode === 'search' ? 'on' : undefined} onClick={() => setMode('search')}>
            Search
          </button>
        </div>
        {mode === 'search' && <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="error timeout 500" aria-label="Search logs" autoFocus style={{ flex: 1 }} />}
      </div>
      {mode === 'live' ? <Logs src={`/api/services/${s.id}/logs`} /> : <LogSearch serviceId={s.id} query={q} />}
      <Explain serviceId={s.id} />
    </div>
  )
}

interface UsageReport {
  usage: { samples: number; cpu_avg: number; cpu_peak: number; mem_avg: number; mem_peak: number }
  disk: string
  suggestion: { cpu: number; memory: number; warnings: string[] }
}

// What the service actually used in the last 24 h, and limits sized from that.
function Usage({ s, onApply }: { s: Service; onApply: (cpu: number, memory: number) => void }) {
  const [r] = usePoll(() => api<UsageReport>(`/services/${s.id}/resources`), 60000, [s.id])
  if (!r) return null
  const { usage: u, suggestion: sug } = r
  return (
    <div className="stack" style={{ gap: 8, padding: 12, background: 'var(--sunken)', borderRadius: 8, fontSize: 13 }}>
      <div className="row wrap" style={{ gap: 16 }}>
        <span>
          <span className="muted">CPU </span>
          {(u.cpu_avg / 100).toFixed(2)} avg · {(u.cpu_peak / 100).toFixed(2)} peak cores
        </span>
        <span>
          <span className="muted">Memory </span>
          {bytes(u.mem_avg)} avg · {bytes(u.mem_peak)} peak
        </span>
        {r.disk && (
          <span>
            <span className="muted">Disk </span>
            {r.disk.split(' ')[0]}
          </span>
        )}
      </div>
      {sug.warnings.map((w) => (
        <span key={w} style={{ color: 'var(--warn)' }}>
          {w}
        </span>
      ))}
      {sug.memory ? (
        <div className="spread">
          <span>
            Suggested: <b>{sug.cpu} cores</b>, <b>{sug.memory} MB</b>
          </span>
          <button type="button" onClick={() => onApply(sug.cpu, sug.memory)}>
            Use
          </button>
        </div>
      ) : (
        <span className="faint">Suggestions appear after a few minutes of data.</span>
      )}
    </div>
  )
}

function Settings({ s, projects, admin, onError, onChange }: { s: Service; projects: Project[]; admin: boolean; onError: (e: string) => void; onChange: () => void }) {
  const [form, setForm] = useState(() => ({
    branch: s.branch,
    root_dir: s.root_dir,
    port: s.port ? String(s.port) : '',
    domain: s.domain,
    image: s.image,
    autodeploy: s.autodeploy,
    volume: s.volume,
    check_path: s.check_path,
    predeploy: s.predeploy,
    start_cmd: s.start_cmd,
    build_cmd: s.build_cmd,
    project_id: String(s.project_id),
    notify: s.notify as string,
    previews: s.previews,
  }))
  const [confirm, setConfirm] = useState('')
  const [saved, flash] = useFlash()
  const isDb = s.kind === 'database'
  const isExt = s.source === 'external'
  const isGit = s.source === 'github' || s.source === 'git'
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setForm({ ...form, [k]: e.target.type === 'checkbox' ? e.target.checked : e.target.value })

  async function save(e: React.FormEvent) {
    e.preventDefault()
    onError('')
    const body: Record<string, unknown> = { notify: form.notify }
    if (!isDb && !isExt) Object.assign(body, { port: Number(form.port) || 0, domain: form.domain, volume: form.volume.trim(), check_path: form.check_path.trim(), predeploy: form.predeploy, start_cmd: form.start_cmd })
    if (!isDb && !isExt && s.source !== 'image') body.build_cmd = form.build_cmd
    if (Number(form.project_id) !== s.project_id) body.project_id = Number(form.project_id)
    if (isGit) Object.assign(body, { branch: form.branch, root_dir: form.root_dir })
    if (s.source === 'github') body.autodeploy = form.autodeploy
    if (s.source === 'github' && !s.parent_id) body.previews = form.previews
    if (s.source === 'image') body.image = form.image
    try {
      await api(`/services/${s.id}`, { method: 'PATCH', body })
      flash(!isDb && !isExt && form.volume.trim() !== s.volume ? 'Saved · redeploy to apply' : 'saved')
      onChange()
    } catch (err) {
      onError((err as Error).message)
    }
  }

  return (
    <>
      <form className="card panel stack" onSubmit={save}>
        <h2>Source</h2>
        <p className="muted">
          {sourceLabel[s.source]}
          {s.repo ? ' · ' + s.repo : ''}
          {s.parent_id ? ` · preview of pull request #${s.pr}, removed when it closes` : ''}
          {isExt && <> container <code>{s.image}</code></>}
        </p>
        {isExt && (
          <p className="muted" style={{ fontSize: 13 }}>
            This container was created outside OSS Railway. Its image, variables, ports and volumes stay as they are; update it the way it was created (for example <code>docker compose up -d</code>).
          </p>
        )}
        {isGit && (
          <div className="two">
            <label>
              Branch <input value={form.branch} onChange={set('branch')} />
            </label>
            <label>
              Root directory <input value={form.root_dir} onChange={set('root_dir')} placeholder="/" />
            </label>
          </div>
        )}
        {s.source === 'image' && (
          <label>
            Image <input value={form.image} onChange={set('image')} />
          </label>
        )}
        {s.source === 'github' && !s.parent_id && (
          <>
            <label className="check">
              <input type="checkbox" checked={form.autodeploy} onChange={set('autodeploy')} /> Deploy on push
            </label>
            <label className="check">
              <input type="checkbox" checked={form.previews} onChange={set('previews')} /> Preview each pull request
            </label>
            {form.previews && (
              <p className="muted" style={{ fontSize: 13 }}>
                Previews get only variables named PREVIEW_…, without the prefix. Pull requests from forks are not built.
              </p>
            )}
          </>
        )}
        {!isDb && !isExt && (
          <>
            <h2>Networking</h2>
            <div className="two">
              <label>
                Port <input type="number" min={0} max={65535} value={form.port} onChange={set('port')} placeholder="auto" />
              </label>
              <label>
                Custom domain <input value={form.domain} onChange={set('domain')} placeholder="app.example.com" />
              </label>
            </div>
            <label>
              Health check path <input value={form.check_path} onChange={set('check_path')} placeholder="Off · e.g. /health" />
            </label>
            <h2>Deploy</h2>
            {s.source !== 'image' && (
              <label>
                Build command <input className="mono" value={form.build_cmd} onChange={set('build_cmd')} placeholder="auto" />
              </label>
            )}
            <label>
              Pre-deploy command <input className="mono" value={form.predeploy} onChange={set('predeploy')} placeholder="npm run migrate" />
            </label>
            <label>
              Start command <input className="mono" value={form.start_cmd} onChange={set('start_cmd')} placeholder="auto" />
            </label>
            <h2>Storage</h2>
            <label>
              Volume path <input value={form.volume} onChange={set('volume')} placeholder="/data" />
            </label>
          </>
        )}
        {!isExt && !s.parent_id && projects.length > 0 && (
          <div className="spread">
            <h2>Project</h2>
            <select style={{ width: 'auto' }} value={form.project_id} onChange={set('project_id')} aria-label="Project">
              <option value="0">Default</option>
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </div>
        )}
        <div className="spread">
          <h2>Alerts</h2>
          <select style={{ width: 'auto' }} value={form.notify} onChange={set('notify')} aria-label="Alerts">
            <option value="">All</option>
            <option value="failures">Failures only</option>
            <option value="off">Off</option>
          </select>
        </div>
        <div>
          <button className="primary">{saved === 'saved' ? 'Saved' : saved || 'Save'}</button>
        </div>
      </form>
      <ServiceTunnels s={s} admin={admin} onError={onError} />
      {isExt ? (
        <div className="card panel stack">
          <h2>Stop managing {s.name}</h2>
          <p className="muted" style={{ fontSize: 13 }}>
            OSS Railway forgets it. The container keeps running exactly as it is.
          </p>
          <div>
            <button
              onClick={async () => {
                await api(`/services/${s.id}`, { method: 'DELETE' })
                onChange()
                go('/')
              }}
            >
              Stop managing
            </button>
          </div>
        </div>
      ) : (
      <div className="card panel stack">
        <h2 style={{ color: 'var(--danger)' }}>Delete {s.name}</h2>
        <label>
          <span>
            Type <code>{s.name}</code> to confirm
          </span>
          <input value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="off" />
        </label>
        <div>
          <button
            className="danger"
            disabled={confirm !== s.name}
            onClick={async () => {
              await api(`/services/${s.id}`, { method: 'DELETE' })
              onChange()
              go('/')
            }}
          >
            Delete service{isDb ? ' and its data' : ''}
          </button>
        </div>
      </div>
      )}
    </>
  )
}
