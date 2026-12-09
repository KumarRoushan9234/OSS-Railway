import { useCallback, useEffect, useState } from 'react'
import { api, type Service } from '../api'
import { inDesktop, localPorts, openLink, type LocalPort } from '../desktop'

export interface AppTunnel {
  service_id: number
  name: string
  running: boolean
  url: string
  ready: boolean
}

const dbPorts: Record<string, number> = { postgres: 5432, mysql: 3306, redis: 6379, mongo: 27017 }

// The port a service listens on inside the server: what a local connection asks for first.
export function servicePort(s: Service) {
  return dbPorts[s.source] ?? s.port
}

// Public tunnel for one app: its own https://<words>.trycloudflare.com address.
export function PublicTunnel({ s, label = 'Public address', onError }: { s: Service; label?: string; onError: (e: string) => void }) {
  const [t, setT] = useState<AppTunnel | null>(null)
  const [busy, setBusy] = useState(false)
  const load = useCallback(() => {
    api<AppTunnel>(`/services/${s.id}/tunnel`).then(setT, (e) => onError(e.message))
  }, [s.id, onError])
  useEffect(load, [load])
  // A new address takes a minute or two to work; check until it does.
  const waiting = !!t?.running && !t.ready
  useEffect(() => {
    if (!waiting) return
    const id = setInterval(load, 5000)
    return () => clearInterval(id)
  }, [waiting, load])

  async function run(fn: () => Promise<unknown>) {
    setBusy(true)
    onError('')
    try {
      await fn()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  if (!t) return null
  return (
    <div className="spread tunnel-row">
      <div className="stack" style={{ gap: 2, minWidth: 0 }}>
        <span className="row" style={{ gap: 6 }}>
          <span className={`dot ${t.running ? (t.ready ? 'ok' : 'deploying') : ''}`} />
          <span className="ellipsis">{label}</span>
        </span>
        {t.running && (
          <span className="ellipsis faint mono" style={{ fontSize: 12 }}>
            {t.url && t.ready ? (
              <a href={t.url} target="_blank" rel="noreferrer" style={{ color: 'var(--accent)' }}>
                {t.url.replace('https://', '')}
              </a>
            ) : t.url ? (
              `Starting ${t.url.replace('https://', '')}…`
            ) : (
              'Connecting…'
            )}
          </span>
        )}
      </div>
      {t.running ? (
        <button disabled={busy} onClick={() => run(() => api(`/services/${s.id}/tunnel`, { method: 'DELETE' }).then(load))}>
          Stop
        </button>
      ) : (
        <button disabled={busy} onClick={() => run(async () => setT(await api<AppTunnel>(`/services/${s.id}/tunnel`, { method: 'POST' })))}>
          {busy ? 'Starting…' : 'Start'}
        </button>
      )}
    </div>
  )
}

// Local connection, desktop app only: a port on this computer that reaches the service.
export function LocalTunnel({ s, label = 'On this computer', open, onChange, onError }: { s: Service; label?: string; open?: LocalPort; onChange: () => void; onError: (e: string) => void }) {
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  async function run(fn: () => Promise<unknown>) {
    setBusy(true)
    onError('')
    try {
      await fn()
      onChange()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  const port = servicePort(s)
  return (
    <div className="spread tunnel-row">
      <div className="stack" style={{ gap: 2, minWidth: 0 }}>
        <span className="row" style={{ gap: 6 }}>
          <span className={`dot ${open ? 'ok' : ''}`} />
          <span className="ellipsis">{label}</span>
        </span>
        {open && (
          <button
            className="ghost mono ellipsis"
            style={{ height: 'auto', padding: 0, fontSize: 12, color: 'var(--accent)', justifyContent: 'flex-start' }}
            title="Copy"
            onClick={() => navigator.clipboard.writeText(open.address).then(() => (setCopied(true), setTimeout(() => setCopied(false), 1500)))}
          >
            {copied ? 'Copied' : open.address}
          </button>
        )}
      </div>
      {open ? (
        <div className="row">
          {s.kind === 'app' && <button onClick={() => openLink('http://' + open.address)}>Open</button>}
          <button disabled={busy} onClick={() => run(() => localPorts.close(s.id))}>
            Stop
          </button>
        </div>
      ) : (
        <button disabled={busy || !port} title={port ? undefined : 'Set the port first'} onClick={() => run(() => localPorts.open(s.id, port))}>
          {busy ? 'Connecting…' : 'Connect'}
        </button>
      )}
    </div>
  )
}

export function useLocalPorts(): [LocalPort[], () => void] {
  const [ports, setPorts] = useState<LocalPort[]>([])
  const load = useCallback(() => {
    if (inDesktop()) localPorts.list().then(setPorts, () => {})
  }, [])
  useEffect(load, [load])
  return [ports, load]
}

// The Tunnel card on a service's Settings tab.
export function ServiceTunnels({ s, admin, onError }: { s: Service; admin: boolean; onError: (e: string) => void }) {
  const [ports, reload] = useLocalPorts()
  if (!admin) return null
  const isDb = s.kind === 'database'
  if (isDb && !inDesktop()) return null
  return (
    <section className="card panel stack">
      <h2>Tunnel</h2>
      {!isDb && <PublicTunnel s={s} onError={onError} />}
      {inDesktop() && <LocalTunnel s={s} open={ports.find((p) => p.service === s.id)} onChange={reload} onError={onError} />}
    </section>
  )
}
