import { useCallback, useEffect, useState } from 'react'
import { ago, api, bytes, type Service } from '../api'
import { inDesktop, openLink } from '../desktop'
import { usePoll } from '../hooks'
import { LocalTunnel, PublicTunnel, useLocalPorts } from './Tunnels'

type Settings = Record<string, string | boolean>

const presets = [
  { label: 'Ollama on this computer', url: 'http://host.docker.internal:11434/v1', model: 'qwen2.5:7b' },
  { label: 'OpenAI', url: 'https://api.openai.com/v1', model: 'gpt-5-mini' },
]

// AI analysis: any OpenAI-compatible chat endpoint. Off until a URL and model are set.
export function AISettings() {
  const [s, setS] = useState<Settings | null>(null)
  const [key, setKey] = useState('')
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api<Settings>('/settings').then(setS, (e) => setError(e.message))
  }, [])
  if (!s) return null
  const str = (k: string) => String(s[k] ?? '')

  async function save(test: boolean) {
    setError('')
    setStatus('')
    setBusy(true)
    try {
      const body: Record<string, string> = { ai_url: str('ai_url'), ai_model: str('ai_model') }
      if (key) body.ai_key = key
      setS(await api<Settings>('/settings', { method: 'PUT', body }))
      setKey('')
      if (test) {
        const r = await api<{ reply: string; seconds: number }>('/ai/test', { method: 'POST' })
        setStatus(`Answered "${r.reply.slice(0, 40)}" in ${r.seconds.toFixed(1)} s`)
      } else setStatus('Saved')
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="card panel stack"
      onSubmit={(e) => {
        e.preventDefault()
        save(true)
      }}
    >
      <h2>AI analysis</h2>
      <p className="muted" style={{ fontSize: 13 }}>
        Adds "Explain" to failed deploys and logs. Use Ollama to keep logs on your own machines; a hosted API receives the logs you ask about.
      </p>
      <div className="row wrap">
        {presets.map((p) => (
          <button key={p.label} type="button" className="ghost" style={{ border: '1px solid var(--border)' }} onClick={() => setS({ ...s, ai_url: p.url, ai_model: p.model })}>
            {p.label}
          </button>
        ))}
      </div>
      <div className="two">
        <label>
          Endpoint <input value={str('ai_url')} onChange={(e) => setS({ ...s, ai_url: e.target.value })} placeholder="http://host.docker.internal:11434/v1" />
        </label>
        <label>
          Model <input value={str('ai_model')} onChange={(e) => setS({ ...s, ai_model: e.target.value })} placeholder="qwen2.5:7b" />
        </label>
      </div>
      <label>
        API key <input type="password" value={key} onChange={(e) => setKey(e.target.value)} placeholder={s.ai_key_set ? '••••••••' : 'Not needed for Ollama'} autoComplete="off" />
      </label>
      {error && <p className="error">{error}</p>}
      {status && <p style={{ color: 'var(--accent)', fontSize: 13 }}>{status}</p>}
      <div className="row">
        <button className="primary" disabled={busy}>
          {busy ? 'Testing…' : 'Save and test'}
        </button>
        <button type="button" disabled={busy} onClick={() => save(false)}>
          Save
        </button>
      </div>
    </form>
  )
}

// Off-site copies: every backup is also uploaded to S3-compatible storage (R2, S3, B2, SeaweedFS).
export function OffsiteBackups() {
  const [s, setS] = useState<Settings | null>(null)
  const [secret, setSecret] = useState('')
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api<Settings>('/settings').then(setS, (e) => setError(e.message))
  }, [])
  if (!s) return null
  const str = (k: string) => String(s[k] ?? '')
  const bind = (k: string) => ({ value: str(k), onChange: (e: React.ChangeEvent<HTMLInputElement>) => setS({ ...s, [k]: e.target.value }) })

  async function save(test: boolean) {
    setError('')
    setStatus('')
    setBusy(true)
    try {
      const body: Record<string, string> = {}
      for (const k of ['s3_endpoint', 's3_region', 's3_bucket', 's3_prefix', 's3_access_key']) body[k] = str(k)
      if (secret) body.s3_secret = secret
      setS(await api<Settings>('/settings', { method: 'PUT', body }))
      setSecret('')
      if (test) {
        await api('/settings/test-s3', { method: 'POST' })
        setStatus('Connected: a test file was written and deleted')
      } else setStatus('Saved')
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="card panel stack"
      onSubmit={(e) => {
        e.preventDefault()
        save(true)
      }}
    >
      <div className="spread">
        <h2>Storage</h2>
        <span className="row muted" style={{ fontSize: 13 }}>
          <span className={`dot ${s.s3_secret_set && str('s3_bucket') ? 'ok' : ''}`} />
          {s.s3_secret_set && str('s3_bucket') ? 'On' : 'Off'}
        </span>
      </div>
      <label>
        Endpoint <input {...bind('s3_endpoint')} placeholder="https://<account>.r2.cloudflarestorage.com" />
      </label>
      <div className="two">
        <label>
          Bucket <input {...bind('s3_bucket')} placeholder="my-backups" />
        </label>
        <label>
          Folder <input {...bind('s3_prefix')} placeholder="oss-railway" />
        </label>
      </div>
      <div className="two">
        <label>
          Access key <input {...bind('s3_access_key')} autoComplete="off" />
        </label>
        <label>
          Secret key <input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder={s.s3_secret_set ? '••••••••' : ''} autoComplete="off" />
        </label>
      </div>
      <label>
        Region <input {...bind('s3_region')} placeholder="auto for R2, or us-east-1" />
      </label>
      {error && <p className="error">{error}</p>}
      {status && <p style={{ color: 'var(--accent)', fontSize: 13 }}>{status}</p>}
      <div className="row">
        <button className="primary" disabled={busy}>
          {busy ? 'Testing…' : 'Save and test'}
        </button>
        <button type="button" disabled={busy} onClick={() => save(false)}>
          Save
        </button>
      </div>
    </form>
  )
}

interface Tunnel {
  running: boolean
  mode: string
  url: string
  ready: boolean
}

// Remote access through a Cloudflare Tunnel: no public IP or open ports needed.
export function RemoteAccess() {
  const [t, setT] = useState<Tunnel | null>(null)
  const [token, setToken] = useState('')
  const [host, setHost] = useState('')
  const [own, setOwn] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const load = useCallback(() => {
    api<Tunnel>('/tunnel').then(setT, (e) => setError(e.message))
  }, [])
  useEffect(load, [load])
  // A new address takes a minute or two to work; check until it does.
  const waiting = !!t?.running && !t.ready
  useEffect(() => {
    if (!waiting) return
    const id = setInterval(load, 5000)
    return () => clearInterval(id)
  }, [waiting, load])

  async function start(body: object) {
    setBusy(true)
    setError('')
    try {
      setT(await api<Tunnel>('/tunnel', { method: 'POST', body }))
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  if (!t) return null
  return (
    <section className="card panel stack">
      <div className="spread">
        <h2>Dashboard tunnel</h2>
        <span className="row muted" style={{ fontSize: 13 }}>
          <span className={`dot ${t.running ? 'ok' : ''}`} />
          {t.running ? 'On' : 'Off'}
        </span>
      </div>
      <p className="muted" style={{ fontSize: 13 }}>
        Reach this dashboard from anywhere through a Cloudflare Tunnel, even with no public IP or open ports. Anyone can open the address, so keep 2FA or a passkey on.
      </p>
      {error && <p className="error">{error}</p>}
      {t.running ? (
        <>
          {t.url && t.ready ? (
            <a href={t.url} target="_blank" rel="noreferrer" style={{ color: 'var(--accent)', wordBreak: 'break-all' }}>
              {t.url}
            </a>
          ) : (
            <span className="muted" style={{ wordBreak: 'break-all' }}>
              {t.url ? `Starting ${t.url}…` : 'Connecting…'}
            </span>
          )}
          <div>
            <button className="danger" onClick={() => api('/tunnel', { method: 'DELETE' }).then(load, (e) => setError(e.message))}>
              Turn off
            </button>
          </div>
        </>
      ) : own ? (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault()
            start({ mode: 'token', token, host })
          }}
        >
          <label>
            Tunnel token <input type="password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="From Cloudflare → Zero Trust → Tunnels" autoComplete="off" required />
          </label>
          <label>
            Its public hostname <input value={host} onChange={(e) => setHost(e.target.value)} placeholder="panel.example.com" />
          </label>
          <div className="row">
            <button className="primary" disabled={busy}>
              Connect
            </button>
            <button type="button" className="ghost" onClick={() => setOwn(false)}>
              Back
            </button>
          </div>
        </form>
      ) : (
        <div className="row wrap">
          <button className="primary" disabled={busy} onClick={() => start({ mode: 'quick' })}>
            {busy ? 'Starting…' : 'Get a temporary address'}
          </button>
          <button onClick={() => setOwn(true)}>Use my Cloudflare tunnel</button>
        </div>
      )}
    </section>
  )
}

interface BackupRow {
  id: number
  service_id: number
  service: string
  size: number
  status: string
  created: number
  note: string
  offsite: string
}

// Off-site backups: where copies go, and every recent backup with whether its copy made it.
export function BackupsPage() {
  const [rows] = usePoll(() => api<BackupRow[]>('/backups'), 30000)
  const done = (rows ?? []).filter((b) => b.status === 'ok')
  const copied = done.filter((b) => b.offsite === 'ok').length
  const failed = done.filter((b) => b.offsite && b.offsite !== 'ok').length
  const total = done.reduce((n, b) => n + b.size, 0)
  return (
    <>
      <OffsiteBackups />
      <section className="stack" style={{ gap: 8 }}>
        <h2>Recent backups</h2>
        <div className="tiles">
          <div className="card tile">
            <span className="muted">Backups</span>
            <b>{done.length}</b>
          </div>
          <div className="card tile">
            <span className="muted">Copied off-site</span>
            <b>
              {copied}
              {failed > 0 && <span style={{ color: 'var(--danger)', fontSize: 14 }}> · {failed} failed</span>}
            </b>
          </div>
          <div className="card tile">
            <span className="muted">Size</span>
            <b>{bytes(total)}</b>
          </div>
        </div>
        <div className="card table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Service</th>
                <th>When</th>
                <th className="hide-sm">Size</th>
                <th>Off-site</th>
              </tr>
            </thead>
            <tbody>
              {rows?.length === 0 && (
                <tr>
                  <td colSpan={4} className="muted">
                    No backups yet. Databases and apps with a volume have a Backups tab.
                  </td>
                </tr>
              )}
              {rows?.map((b) => (
                <tr key={b.id} className="clickable" onClick={() => (location.hash = `/s/${b.service_id}/backups`)}>
                  <td>
                    <span className="row" style={{ gap: 6 }}>
                      <span className={`dot ${b.status === 'ok' ? 'ok' : b.status === 'failed' ? 'failed' : 'deploying'}`} />
                      <span className="ellipsis">{b.service || 'deleted service'}</span>
                    </span>
                  </td>
                  <td className="nowrap" title={new Date(b.created * 1000).toLocaleString()}>
                    {ago(b.created)}
                    {b.note && <span className="faint hide-sm"> · {b.note}</span>}
                  </td>
                  <td className="hide-sm faint">{b.size ? bytes(b.size) : '–'}</td>
                  <td>
                    {b.offsite === 'ok' ? (
                      <span style={{ color: 'var(--accent)' }}>Copied</span>
                    ) : b.offsite ? (
                      <span className="ellipsis" style={{ color: 'var(--danger)', display: 'block' }} title={b.offsite}>
                        {b.offsite}
                      </span>
                    ) : (
                      <span className="faint">Not copied</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </>
  )
}

// A page a token can't use: in the desktop app it opens in the browser, signed in as you.
export function InBrowser({ title, path }: { title: string; path: string }) {
  const [error, setError] = useState('')
  return (
    <section className="card panel stack">
      <div className="spread">
        <h2>{title}</h2>
        <button className="primary" onClick={() => openLink(path).catch((e) => setError(e.message))}>
          Open in browser
        </button>
      </div>
      {error && <p className="error">{error}</p>}
    </section>
  )
}

// Remote access: the dashboard through a Cloudflare tunnel, each app's own public tunnel, and (in
// the desktop app) ports on this computer that reach services on the server.
export function RemoteAccessPage({ browser, services }: { browser: boolean; services: Service[] }) {
  const [error, setError] = useState('')
  const [ports, reload] = useLocalPorts()
  const apps = services.filter((s) => s.kind === 'app' && !s.parent_id)
  return (
    <>
      {error && <p className="error">{error}</p>}
      {browser ? <RemoteAccess /> : <InBrowser title="Dashboard tunnel" path="/#/settings/access" />}
      <section className="stack" style={{ gap: 8 }}>
        <h2>App tunnels</h2>
        <div className="card list">
          {apps.length === 0 && <p className="item muted">No apps yet</p>}
          {apps.map((s) => (
            <div key={s.id} className="item">
              <PublicTunnel s={s} label={s.name} onError={setError} />
            </div>
          ))}
        </div>
      </section>
      {inDesktop() && (
        <section className="stack" style={{ gap: 8 }}>
          <h2>Connect from this computer</h2>
          <div className="card list">
            {services.length === 0 && <p className="item muted">No services yet</p>}
            {services.map((s) => (
              <div key={s.id} className="item">
                <LocalTunnel s={s} label={s.name} open={ports.find((p) => p.service === s.id)} onChange={reload} onError={setError} />
              </div>
            ))}
          </div>
        </section>
      )}
    </>
  )
}
