import { useEffect, useState } from 'react'
import { api, type Service } from '../api'
import { go } from '../hooks'
import { accents, setPrefs, usePrefs, type Density, type Theme } from '../prefs'
import { Icon } from '../components/ui'
import { openLink } from '../desktop'
import { Account, Activity, Passkeys, Tokens, TwoFactor } from './Security'
import { AISettings, BackupsPage, InBrowser, RemoteAccessPage } from './Integrations'
import { AlertsPage, ReportPage, StatusPage } from './Monitoring'
import { connectGitHub } from './NewService'
import { Team } from './Team'
import { FreezeSettings, Registries } from './Deploys'
import { useServerSettings, type SettingsForm } from './useServerSettings'

interface Page {
  id: string
  label: string
  group: string
  admin?: boolean
}

// Settings is a page of its own, one section per page: #/settings/alerts
const pages: Page[] = [
  { id: 'general', label: 'General', group: 'You' },
  { id: 'account', label: 'Account', group: 'You' },
  { id: 'security', label: 'Security', group: 'You' },
  { id: 'domains', label: 'Domains', group: 'Server', admin: true },
  { id: 'github', label: 'GitHub', group: 'Server', admin: true },
  { id: 'team', label: 'Team', group: 'Server', admin: true },
  { id: 'registries', label: 'Registries', group: 'Server', admin: true },
  { id: 'freeze', label: 'Deploy freeze', group: 'Server', admin: true },
  { id: 'access', label: 'Remote access', group: 'Server', admin: true },
  { id: 'backups', label: 'Off-site backups', group: 'Server', admin: true },
  { id: 'ai', label: 'AI analysis', group: 'Server', admin: true },
  { id: 'alerts', label: 'Alerts', group: 'Monitoring', admin: true },
  { id: 'report', label: 'Daily report', group: 'Monitoring', admin: true },
  { id: 'status', label: 'Status page', group: 'Monitoring', admin: true },
  { id: 'activity', label: 'Activity', group: 'Monitoring', admin: true },
]

export function SettingsPanel({ admin, browser, section, services, highlight = false }: { admin: boolean; browser: boolean; section?: string; services: Service[]; highlight?: boolean }) {
  const f = useServerSettings(admin)
  const visible = pages.filter((p) => admin || !p.admin)
  const page = visible.find((p) => p.id === section) ?? visible[0]

  useEffect(() => {
    document.querySelector('.page-body')?.scrollTo(0, 0)
    // On a phone the sections are a row of tabs: keep the open one in view.
    document.querySelector('.page-nav a.active')?.scrollIntoView({ block: 'nearest', inline: 'center' })
    f.setError('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page.id])

  return (
    <div className="page" role="region" aria-label="Settings">
      <nav className="page-nav" aria-label="Settings sections">
        {visible.map((p, i) => (
          <span key={p.id} style={{ display: 'contents' }}>
            {(i === 0 || visible[i - 1].group !== p.group) && <span className="group">{p.group}</span>}
            <a href={`#/settings/${p.id}`} className={p.id === page.id ? 'active' : undefined} aria-current={p.id === page.id ? 'page' : undefined}>
              {p.label}
            </a>
          </span>
        ))}
      </nav>
      <div className="page-body">
        <div className="page-inner">
          <div className="spread">
            <h1>{page.label}</h1>
            <button className="ghost icon" onClick={() => go('/')} aria-label="Close settings">
              <Icon name="x" />
            </button>
          </div>
          {f.error && <p className="error">{f.error}</p>}
          <PageBody id={page.id} f={f} browser={browser} services={services} highlight={highlight} />
        </div>
      </div>
    </div>
  )
}

function PageBody({ id, f, browser, services, highlight }: { id: string; f: SettingsForm; browser: boolean; services: Service[]; highlight: boolean }) {
  switch (id) {
    case 'general':
      return <Appearance />
    case 'account':
      return browser ? <Account /> : <InBrowser title="Email and password" path="/#/settings/account" />
    case 'security':
      return browser ? (
        <>
          <TwoFactor highlight={highlight} />
          <Passkeys />
          <Tokens />
        </>
      ) : (
        <InBrowser title="Two-factor, passkeys and API tokens" path="/#/settings/security" />
      )
    case 'team':
      return browser ? <Team /> : <InBrowser title="Members and invites" path="/#/settings/team" />
    case 'access':
      return <RemoteAccessPage browser={browser} services={services} />
    case 'backups':
      return <BackupsPage />
    case 'ai':
      return <AISettings />
    case 'activity':
      return <Activity />
    case 'registries':
      return <Registries />
  }
  if (!f.s) return null
  switch (id) {
    case 'domains':
      return <Domains f={f} />
    case 'freeze':
      return <FreezeSettings f={f} />
    case 'github':
      return <GitHub browser={browser} />
    case 'alerts':
      return <AlertsPage f={f} services={services} />
    case 'report':
      return <ReportPage f={f} />
    case 'status':
      return <StatusPage f={f} services={services} />
  }
  return null
}

function Appearance() {
  const prefs = usePrefs()
  return (
    <section className="card panel stack">
      <h2>Appearance</h2>
      <div className="spread">
        <span className="muted">Theme</span>
        <div className="segmented">
          {(['system', 'light', 'dark'] as Theme[]).map((t) => (
            <button key={t} className={prefs.theme === t ? 'on' : undefined} onClick={() => setPrefs({ theme: t })}>
              {t[0].toUpperCase() + t.slice(1)}
            </button>
          ))}
        </div>
      </div>
      <div className="spread">
        <span className="muted">Accent</span>
        <div className="row">
          {Object.entries(accents).map(([name, c]) => (
            <button
              key={name}
              className={`swatch${prefs.accent === name ? ' on' : ''}`}
              style={{ background: document.documentElement.dataset.theme === 'dark' ? c.dark : c.light, color: c.light }}
              onClick={() => setPrefs({ accent: name })}
              aria-label={name}
              aria-pressed={prefs.accent === name}
            />
          ))}
        </div>
      </div>
      <div className="spread">
        <span className="muted">Cards</span>
        <div className="segmented">
          {(['comfortable', 'compact'] as Density[]).map((d) => (
            <button key={d} className={prefs.density === d ? 'on' : undefined} onClick={() => setPrefs({ density: d })}>
              {d[0].toUpperCase() + d.slice(1)}
            </button>
          ))}
        </div>
      </div>
      <label className="check">
        <input type="checkbox" checked={prefs.grid} onChange={(e) => setPrefs({ grid: e.target.checked })} /> Dot grid on canvas
      </label>
    </section>
  )
}

function Domains({ f }: { f: SettingsForm }) {
  const dashed = f.str('public_ip') ? f.str('public_ip').replaceAll('.', '-') + '.sslip.io' : ''
  return (
    <form
      className="card panel stack"
      onSubmit={(e) => {
        e.preventDefault()
        f.save('domains', ['base_domain', 'panel_domain', 'acme_email'])
      }}
    >
      <label>
        Apps domain <input {...f.bind('base_domain')} placeholder={dashed || 'example.com'} />
      </label>
      {f.str('base_domain') && (
        <p className="muted" style={{ fontSize: 13 }}>
          DNS:{' '}
          <code>
            A *.{f.str('base_domain')} → {f.str('public_ip') || 'server IP'}
          </code>
        </p>
      )}
      <label>
        Dashboard domain <input {...f.bind('panel_domain')} placeholder={dashed || 'panel.example.com'} />
      </label>
      <label>
        Email for HTTPS certificates <input type="email" {...f.bind('acme_email')} placeholder="you@example.com" />
      </label>
      <div>
        <button className="primary">{f.saved === 'domains' ? 'Saved' : 'Save'}</button>
      </div>
    </form>
  )
}

interface GitHubStatus {
  connected: boolean
  app_slug: string
  installations: number[]
}

// Connecting the GitHub App needs a signed-in browser (GitHub sends its keys back to it). In the
// desktop app the button opens this page in the browser, and this page notices when it's done.
function GitHub({ browser }: { browser: boolean }) {
  const [gh, setGh] = useState<GitHubStatus | null>(null)
  const [error, setError] = useState('')
  const [repos, setRepos] = useState<string[] | null>(null)
  useEffect(() => {
    if (gh?.installations.length) api<{ full_name: string }[]>('/github/repos').then((r) => setRepos(r.map((x) => x.full_name)), () => {})
  }, [gh?.installations.length])
  useEffect(() => {
    const load = () => api<GitHubStatus>('/github').then(setGh, (e) => setError(e.message))
    load()
    if (browser) return
    const id = setInterval(load, 5000)
    return () => clearInterval(id)
  }, [browser])
  if (!gh) return error ? <p className="error">{error}</p> : null
  const link = (url: string) => openLink(url).catch((e) => setError(e.message))
  return (
    <section className="card panel stack">
      {error && <p className="error">{error}</p>}
      {gh.connected ? (
        <>
          <div className="spread">
            <span className="row">
              <span className="dot ok" />
              {gh.app_slug}
            </span>
            <button onClick={() => link(`https://github.com/settings/apps/${gh.app_slug}`)}>Manage on GitHub</button>
          </div>
          <div className="spread">
            <span className="muted">{!gh.installations.length ? 'No repositories chosen yet' : repos ? `${repos.length} ${repos.length === 1 ? 'repository' : 'repositories'}` : ''}</span>
            <button onClick={() => link(`https://github.com/apps/${gh.app_slug}/installations/new`)}>Choose repositories</button>
          </div>
        </>
      ) : browser ? (
        <div className="row wrap">
          <button className="primary" onClick={() => connectGitHub(false).catch((e) => setError(e.message))}>
            Connect GitHub
          </button>
          <button onClick={() => connectGitHub(true).catch((e) => setError(e.message))}>For other accounts or organizations</button>
        </div>
      ) : (
        <div className="spread">
          <span className="muted">Not connected</span>
          <button className="primary" onClick={() => link('/#/settings/github')}>
            Connect in browser
          </button>
        </div>
      )}
    </section>
  )
}
