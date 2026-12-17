import { useCallback, useEffect, useState } from 'react'
import { ago, api, bytes, linkServices, type External, type Me, type Overview, type Point, type Project, type Role, type Service } from './api'
import { go, isTyping, useKey, usePoll, useRoute } from './hooks'
import { setPrefs } from './prefs'
import { passkeysSupported, signInWithPasskey } from './passkey'
import { Canvas } from './components/Canvas'
import { CommandList, matches, Modal, type Command } from './components/Command'
import { Icon, kindIcon, Logo, Sparkline } from './components/ui'
import { NewService } from './panels/NewService'
import { ServicePanel } from './panels/ServicePanel'
import { SettingsPanel } from './panels/SettingsPanel'
import { ServerPanel } from './panels/ServerPanel'
import { ServerStats } from './panels/ServerStats'
import { AdoptDialog } from './panels/Adopt'
import { ProjectSwitcher } from './panels/Projects'
import { openLink, setDesktop } from './desktop'

export function App() {
  const [me, setMe] = useState<Me | null>(null)
  const load = useCallback(() => {
    api<Me>('/me').then(setMe, () => setMe({ needs_setup: false }))
  }, [])
  useEffect(load, [load])

  if (!me) return null
  const joinToken = location.hash.match(/^#\/join\/([\w-]+)$/)?.[1]
  if (!me.user && joinToken) return <Join token={joinToken} onDone={() => (go('/'), load())} />
  if (!me.user) return <Auth setup={me.needs_setup} onDone={load} />
  // In the desktop app the dashboard runs on an API token: a read token only looks, and sign-in
  // security stays in the browser.
  const role = me.user.token === 'read' ? 'viewer' : me.user.role
  setDesktop(!!me.user.token)
  return <Shell role={role} browser={!me.user.token} onSignOut={() => api('/logout', { method: 'POST' }).then(load)} />
}

// Joining with an invite link: the role comes from the link, the account from this form.
function Join({ token, onDone }: { token: string; onDone: () => void }) {
  const [role, setRole] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    api<{ role: string }>('/join/' + token).then((r) => setRole(r.role), (e) => setError(e.message))
  }, [token])

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await api('/join', { method: 'POST', body: { token, email, password } })
      onDone()
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="auth">
      <form className="card stack" onSubmit={submit}>
        <div className="row">
          <Logo />
          <h1>Join OSS Railway</h1>
        </div>
        {role && <p className="muted">You are invited as {role === 'admin' ? 'an admin' : 'a ' + role}.</p>}
        <label>
          Email <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" required autoFocus disabled={!role} />
        </label>
        <label>
          Password
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" minLength={10} required disabled={!role} />
        </label>
        {error && <p className="error">{error}</p>}
        <button className="primary" style={{ height: 36 }} disabled={busy || !role}>
          Create account
        </button>
      </form>
    </div>
  )
}

function Auth({ setup, onDone }: { setup: boolean; onDone: () => void }) {
  const [code, setCode] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState(() => (location.hash.includes('recover=expired') ? 'That sign-in link has expired or was already used.' : ''))
  const [busy, setBusy] = useState(false)
  const [second, setSecond] = useState<null | { emailRecovery: boolean }>(null)

  async function run(fn: () => Promise<void>) {
    setBusy(true)
    setError('')
    try {
      await fn()
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  function submit(e: React.FormEvent) {
    e.preventDefault()
    run(async () => {
      if (setup) {
        await api('/setup', { method: 'POST', body: { code, email, password } })
        return onDone()
      }
      const res = await api<{ needs_2fa?: boolean; email_recovery?: boolean }>('/login', { method: 'POST', body: { email, password } })
      if (res.needs_2fa) setSecond({ emailRecovery: !!res.email_recovery })
      else onDone()
    })
  }

  if (second) return <SecondFactor emailRecovery={second.emailRecovery} onDone={onDone} onRestart={() => (setSecond(null), setPassword(''))} />

  return (
    <div className="auth">
      <form className="card stack" onSubmit={submit}>
        <div className="row">
          <Logo />
          <h1>{setup ? 'Set up OSS Railway' : 'Sign in'}</h1>
        </div>
        {setup && (
          <label>
            Setup code <input value={code} onChange={(e) => setCode(e.target.value)} placeholder="XXXX-XXXX" autoComplete="off" required autoFocus />
          </label>
        )}
        <label>
          Email <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="username" required autoFocus={!setup} />
        </label>
        <label>
          Password
          <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete={setup ? 'new-password' : 'current-password'} minLength={setup ? 10 : undefined} required />
        </label>
        {error && <p className="error">{error}</p>}
        <button className="primary" style={{ height: 36 }} disabled={busy}>
          {setup ? 'Create account' : 'Sign in'}
        </button>
        {!setup && passkeysSupported() && (
          <button type="button" style={{ height: 36 }} disabled={busy} onClick={() => run(async () => (await signInWithPasskey(), onDone()))}>
            Sign in with a passkey
          </button>
        )}
      </form>
    </div>
  )
}

// Second sign-in step: a code from the authenticator app, or a recovery code, or an emailed link.
function SecondFactor({ emailRecovery, onDone, onRestart }: { emailRecovery: boolean; onDone: () => void; onRestart: () => void }) {
  const [code, setCode] = useState('')
  const [recovery, setRecovery] = useState(false)
  const [error, setError] = useState('')
  const [sentTo, setSentTo] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await api('/login/2fa', { method: 'POST', body: { code } })
      onDone()
    } catch (err) {
      const msg = (err as Error).message
      if (msg.includes('sign in again')) onRestart()
      setError(msg)
    } finally {
      setBusy(false)
    }
  }

  async function emailLink() {
    setError('')
    try {
      const r = await api<{ sent_to: string }>('/login/recover', { method: 'POST' })
      setSentTo(r.sent_to)
    } catch (err) {
      setError((err as Error).message)
    }
  }

  return (
    <div className="auth">
      <form className="card stack" onSubmit={submit}>
        <div className="row">
          <Logo />
          <h1>{sentTo ? 'Check your email' : recovery ? 'Recovery code' : 'Authenticator code'}</h1>
        </div>
        {sentTo ? (
          <p className="muted">Sign-in link sent to {sentTo}. It works once, for 15 minutes.</p>
        ) : (
          <>
            <input
              key={String(recovery)}
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder={recovery ? 'xxxxx-xxxxx' : '123 456'}
              inputMode={recovery ? 'text' : 'numeric'}
              autoComplete="one-time-code"
              aria-label={recovery ? 'Recovery code' : 'Authenticator code'}
              style={{ fontFamily: 'var(--mono)', fontSize: 18, height: 44, letterSpacing: 2 }}
              required
              autoFocus
            />
            {error && <p className="error">{error}</p>}
            <button className="primary" style={{ height: 36 }} disabled={busy}>
              Verify
            </button>
            <div className="stack" style={{ gap: 4, justifyItems: 'start' }}>
              <button type="button" className="ghost" style={{ paddingLeft: 0 }} onClick={() => (setRecovery(!recovery), setCode(''), setError(''))}>
                {recovery ? 'Use the authenticator app' : 'Use a recovery code'}
              </button>
              {emailRecovery && (
                <button type="button" className="ghost" style={{ paddingLeft: 0 }} onClick={emailLink}>
                  Lost your phone? Email me a sign-in link
                </button>
              )}
            </div>
          </>
        )}
      </form>
    </div>
  )
}

function Shell({ role, browser, onSignOut }: { role: Role; browser: boolean; onSignOut: () => void }) {
  const { parts, query } = useRoute()
  const [services, reloadServices] = usePoll(() => api<Service[]>('/services'), 5000)
  const [projects, reloadProjects] = usePoll(() => api<Project[]>('/projects'), 15000)
  const [project, setProject] = useState(() => Number(localStorage.getItem('project')) || 0)
  const chooseProject = useCallback((id: number) => {
    localStorage.setItem('project', String(id))
    setProject(id)
  }, [])
  const [externals, reloadExternals] = usePoll(() => api<External[]>('/external'), 20000)
  const [adoptPick, setAdoptPick] = useState<External | null>(null)
  const afterAdopt = () => {
    reloadServices()
    reloadExternals()
  }
  const [overview] = usePoll(() => api<Overview>('/overview'), 15000)
  const [series] = usePoll(() => api<Point[]>('/metrics/host?range=1h'), 15000)
  const [palette, setPalette] = useState(false)
  const [alertsOpen, setAlertsOpen] = useState(false)
  const [statsOpen, setStatsOpen] = useState(false)
  const [toast, setToast] = useState<{ text: string; action?: { label: string; run: () => void } } | null>(null)

  // In the desktop app, links to other sites open in the system browser, not in the app's window.
  useEffect(() => {
    if (browser) return
    const onClick = (e: MouseEvent) => {
      const a = (e.target as HTMLElement).closest?.('a[target="_blank"]') as HTMLAnchorElement | null
      if (!a?.href) return
      e.preventDefault()
      openLink(a.href).catch((err) => setToast({ text: (err as Error).message }))
    }
    document.addEventListener('click', onClick)
    return () => document.removeEventListener('click', onClick)
  }, [browser])

  useEffect(() => {
    if (!toast) return
    const t = setTimeout(() => setToast(null), 6000)
    return () => clearTimeout(t)
  }, [toast])

  useKey((e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault()
      setPalette((p) => !p)
    } else if (isTyping(e) || palette || statsOpen || parts[0] === 'new') {
      return
    } else if (e.key === 'n') {
      e.preventDefault()
      go('/new')
    } else if (e.key === 'Escape' && parts.length) {
      go('/')
    }
  })

  const selectedId = parts[0] === 's' ? Number(parts[1]) : null
  const selected = services?.find((s) => s.id === selectedId) ?? null
  // Opening a service from search shows the project it lives in.
  const selectedProject = selected?.project_id
  useEffect(() => {
    if (selectedProject !== undefined) chooseProject(selectedProject)
  }, [selectedId, selectedProject, chooseProject])
  const current = project && projects && !projects.some((p) => p.id === project) ? 0 : project
  const shown = services?.filter((s) => s.project_id === current)

  async function move(id: number, at: { x: number; y: number }) {
    try {
      await api(`/services/${id}`, { method: 'PATCH', body: at })
      reloadServices()
    } catch (e) {
      setToast({ text: (e as Error).message })
    }
  }

  async function link(fromId: number, toId: number) {
    const a = services?.find((s) => s.id === fromId)
    const b = services?.find((s) => s.id === toId)
    if (!a || !b) return
    const [app, db] = a.kind === 'database' ? [b, a] : [a, b]
    if (app.kind !== 'app' || db.kind !== 'database') {
      setToast({ text: 'Link an app to a database' })
      return
    }
    try {
      const key = await linkServices(app, db)
      reloadServices()
      setToast({
        text: `${app.name} uses ${db.name} as ${key}`,
        action: {
          label: 'Redeploy',
          run: () => api(`/services/${app.id}/deploy`, { method: 'POST' }).then(() => go(`/s/${app.id}/deployments`)),
        },
      })
    } catch (e) {
      setToast({ text: (e as Error).message })
    }
  }

  const close = () => setPalette(false)
  const commands: Command[] = [
    { id: 'new', label: 'New service', icon: 'plus', hint: 'N', group: 'Actions', run: () => (close(), go('/new')) },
    { id: 'settings', label: 'Settings', icon: 'settings', group: 'Actions', run: () => (close(), go('/settings')) },
    ...(role === 'admin'
      ? [
          ['alerts', 'Alerts'],
          ['activity', 'Activity'],
          ['report', 'Daily report'],
          ['status', 'Status page'],
          ['backups', 'Off-site backups'],
          ['access', 'Remote access and tunnels'],
          ['github', 'GitHub'],
        ].map(([id, label]) => ({ id: 'settings-' + id, label, icon: 'settings', group: 'Settings', run: () => (close(), go('/settings/' + id)) }))
      : []),
    { id: 'server', label: 'Server: ports and containers', icon: 'server', group: 'Actions', run: () => (close(), go('/server')) },
    { id: 'security', label: 'Two-factor sign-in and API tokens', icon: 'shield', group: 'Actions', run: () => (close(), go('/settings/security')) },
    ...(['light', 'dark', 'system'] as const).map((t) => ({ id: 'theme-' + t, label: `Theme: ${t}`, icon: 'sun', group: 'Actions', run: () => (setPrefs({ theme: t }), close()) })),
    ...(browser ? [{ id: 'signout', label: 'Sign out', icon: 'logout', group: 'Actions', run: onSignOut }] : []),
    ...(services ?? []).map((s) => ({ id: 's' + s.id, label: s.name, icon: kindIcon(s.source), hint: s.status, group: 'Services', run: () => (close(), go(`/s/${s.id}`)) })),
  ]
  const [paletteQuery, setPaletteQuery] = useState('')

  const h = overview?.host
  const alerts = overview?.alerts ?? []

  return (
    <>
      <header className="topbar">
        {/* In the desktop app the dashboard runs on a token; this goes back to its list of servers. */}
        <div className="row">
          {!browser && (
            <button className="ghost icon" onClick={() => fetch('/__ossr/back', { method: 'POST' })} aria-label="All servers" title="All servers">
              <Icon name="back" />
            </button>
          )}
          <a href="#/" className="brand">
            <Logo />
            <span className="hide-sm">OSS Railway</span>
          </a>
          {shown && (
            <ProjectSwitcher
              projects={projects ?? []}
              current={current}
              empty={shown.length === 0}
              canEdit={role !== 'viewer'}
              onChange={(id) => (chooseProject(id), go('/'), reloadServices())}
              onReload={() => (reloadProjects(), reloadServices())}
            />
          )}
        </div>
        <div className="row">
          <button className="ghost hide-sm" onClick={() => setPalette(true)} style={{ color: 'var(--muted)' }}>
            <Icon name="search" /> Search <span className="kbd">Ctrl K</span>
          </button>
          <div style={{ position: 'relative' }}>
            <button className="ghost icon" onClick={() => setAlertsOpen((o) => !o)} aria-label={`Alerts (${alerts.length})`} aria-expanded={alertsOpen}>
              <Icon name="bell" />
              {alerts.length > 0 && <span className="dot failed" style={{ position: 'absolute', top: 6, right: 6, width: 6, height: 6 }} />}
            </button>
            {alertsOpen && (
              <div className="card" style={{ position: 'absolute', right: 0, top: 40, width: 'min(360px, calc(100vw - 32px))', maxHeight: 400, overflow: 'auto', boxShadow: 'var(--shadow-lg)' }}>
                {alerts.length === 0 && <p className="muted item">No alerts</p>}
                {alerts.map((a) => (
                  <div key={a.id} className="item stack" style={{ gap: 2 }}>
                    <span>{a.message}</span>
                    <span className="faint" style={{ fontSize: 12 }}>
                      {ago(a.ts)}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
          <a className="button ghost icon" href="#/server" aria-label="Server: ports and containers" title="Server">
            <Icon name="server" />
          </a>
          <a className={`button ghost icon${parts[0] === 'settings' ? ' active' : ''}`} href="#/settings" aria-label="Settings">
            <Icon name="settings" />
          </a>
          {role !== 'viewer' && (
            <button className="primary" onClick={() => go('/new')}>
              <Icon name="plus" /> New
            </button>
          )}
        </div>
      </header>

      {shown && (
        <Canvas
          key={current}
          services={shown}
          selected={selectedId}
          onOpen={(id) => go(`/s/${id}`)}
          onBackground={() => {
            setAlertsOpen(false)
            if (parts.length) go('/')
          }}
          onMove={move}
          onLink={link}
          onNew={() => go('/new')}
          externals={current === 0 ? (externals ?? []) : []}
          onAdoptPick={setAdoptPick}
        />
      )}

      {h?.t ? (
        <button className="card stats" aria-label="Server stats" onClick={() => setStatsOpen(true)}>
          {[
            { label: 'CPU', value: h.cpu.toFixed(0) + '%', values: (series ?? []).map((p) => p.cpu), max: 100 },
            { label: 'Memory', value: bytes(h.mem), values: (series ?? []).map((p) => p.mem), max: h.mem_limit },
            { label: 'Disk', value: bytes(h.disk), values: (series ?? []).map((p) => p.disk), max: h.disk_total },
          ].map((t) => (
            <div key={t.label} className="stat">
              <span className="muted">{t.label}</span>
              <b>{t.value}</b>
              <Sparkline values={t.values} max={t.max} height={18} />
            </div>
          ))}
        </button>
      ) : null}
      {statsOpen && <ServerStats onClose={() => setStatsOpen(false)} />}

      {selected && <ServicePanel key={selected.id} service={selected} services={(services ?? []).filter((s) => s.project_id === selected.project_id)} projects={projects ?? []} browser={browser} tab={parts[2] || 'deployments'} first={query.has('first')} admin={role === 'admin'} onChange={reloadServices} />}
      {parts[0] === 'server' && <ServerPanel admin={role === 'admin'} browser={browser} onAdopt={setAdoptPick} />}
      {parts[0] === 'settings' && <SettingsPanel admin={role === 'admin'} browser={browser} section={parts[1]} services={services ?? []} highlight={query.has('security')} />}
      {parts[0] === 'new' && role !== 'viewer' && <NewService project={current} panelUrl={overview?.panel_url || location.origin} onClose={() => go('/')} onCreated={reloadServices} />}
      {adoptPick && <AdoptDialog container={adoptPick} all={externals ?? []} onClose={() => setAdoptPick(null)} onDone={afterAdopt} />}
      {palette && (
        <Modal onClose={close} label="Search">
          <CommandList
            commands={commands.filter((c) => matches(c.label, paletteQuery))}
            query={paletteQuery}
            onQuery={setPaletteQuery}
            placeholder="Search services and actions…"
          />
        </Modal>
      )}
      {toast && (
        <div className="card toast row" role="status">
          <span>{toast.text}</span>
          {toast.action && (
            <button
              className="primary"
              onClick={() => {
                toast.action!.run()
                setToast(null)
              }}
            >
              {toast.action.label}
            </button>
          )}
          <button className="ghost icon" onClick={() => setToast(null)} aria-label="Dismiss">
            <Icon name="x" />
          </button>
        </div>
      )}
    </>
  )
}
