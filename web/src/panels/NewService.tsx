import { useEffect, useState } from 'react'
import { api, type Service } from '../api'
import { go } from '../hooks'
import { CommandList, matches, Modal, type Command } from '../components/Command'
import { Icon } from '../components/ui'
import { inDesktop, openLink } from '../desktop'

interface GitHub {
  connected: boolean
  app_slug: string
  installations: unknown[] | null
}
interface Repo {
  full_name: string
  default_branch: string
  private: boolean
}
type Step = null | 'git' | 'image' | 'postgres' | 'mysql' | 'redis' | 'mongo' | 'template' | 'compose' | 'folder'
interface ComposePlan {
  services: { name: string; image: string; port: number; volume: string; env: string[]; after: string[] | null; notes: string[] }[]
  skipped: { name: string; reason: string }[]
}
interface Template {
  id: string
  name: string
  description: string
  services: { suffix: string; source: string; image?: string }[]
}

const databases = [
  { id: 'postgres', label: 'Postgres' },
  { id: 'mysql', label: 'MySQL' },
  { id: 'redis', label: 'Redis' },
  { id: 'mongo', label: 'MongoDB' },
] as const

const imageLike = /^[a-z0-9][a-z0-9._\-/]*(:[\w.\-]+)?$/i

function slug(s: string) {
  return s.toLowerCase().replace(/^.*\//, '').replace(/\.git$/, '').replace(/:.*$/, '').replace(/[^a-z0-9-]+/g, '-').replace(/^[^a-z]+|-+$/g, '').slice(0, 32)
}

// Submits GitHub's App Manifest form: the user clicks "Create" on github.com, keys come back to the panel.
// A private app can only be installed by the account that creates it; a public one by any account or organization.
export async function connectGitHub(anyAccount: boolean) {
  const { action, manifest } = await api<{ action: string; manifest: string }>('/github/manifest' + (anyAccount ? '?public=1' : ''))
  const form = document.createElement('form')
  form.method = 'POST'
  form.action = action
  const input = document.createElement('input')
  input.type = 'hidden'
  input.name = 'manifest'
  input.value = manifest
  form.append(input)
  document.body.append(form)
  form.submit()
}

// One box: type to filter options and GitHub repos, or paste an image or Git URL to deploy it directly.
export function NewService({ project, panelUrl, onClose, onCreated }: { project: number; panelUrl: string; onClose: () => void; onCreated: () => void }) {
  const [gh, setGh] = useState<GitHub | null>(null)
  const [repos, setRepos] = useState<Repo[] | null>(null)
  const [query, setQuery] = useState('')
  const [step, setStep] = useState<Step>(null)
  const [value, setValue] = useState('')
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [templates, setTemplates] = useState<Template[]>([])
  const [tpl, setTpl] = useState<Template | null>(null)

  useEffect(() => {
    api<Template[]>('/templates').then(setTemplates, () => {})
  }, [])

  useEffect(() => {
    api<GitHub>('/github').then((g) => {
      setGh(g)
      if (g.connected && g.installations?.length) api<Repo[]>('/github/repos').then(setRepos, (e) => setError(e.message))
    }, () => {})
  }, [])

  async function create(body: Partial<Service>) {
    setBusy(true)
    setError('')
    try {
      const s = await api<Service>('/services', { method: 'POST', body: { ...body, project_id: project } })
      onCreated()
      go(body.source === 'github' || body.source === 'git' ? `/s/${s.id}/variables?first=1` : `/s/${s.id}`)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function createTemplate(t: Template, n: string) {
    setBusy(true)
    setError('')
    try {
      const created = await api<Service[]>(`/templates/${t.id}`, { method: 'POST', body: { name: n, project_id: project } })
      onCreated()
      const app = created.find((c) => c.kind === 'app') ?? created[0]
      go(`/s/${app.id}`)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  function open(next: Step, prefill = '') {
    setStep(next)
    setValue(prefill)
    setName('')
    setError('')
  }

  const q = query.trim()
  const commands: Command[] = []
  if (q.startsWith('https://')) commands.push({ id: 'paste-git', label: `Deploy ${q}`, icon: 'git', hint: 'Git URL', run: () => create({ name: slug(q), source: 'git', repo: q }) })
  else if (q && !q.includes(' ') && (q.includes(':') || q.includes('/')) && imageLike.test(q))
    commands.push({ id: 'paste-image', label: `Deploy ${q}`, icon: 'box', hint: 'Docker image', run: () => create({ name: slug(q.split('/').pop()!), source: 'image', image: q }) })

  // Like every other entry these follow the search, so Enter never starts GitHub by surprise.
  // GitHub sends the new app's keys back to a signed-in browser, so the desktop app connects there.
  if (gh && !gh.connected && inDesktop()) {
    if (matches('Connect GitHub', q)) commands.push({ id: 'gh', label: 'Connect GitHub', icon: 'github', group: 'Deploy', hint: 'in your browser', run: () => openLink('/#/settings/github').catch((e) => setError(e.message)) })
  } else if (gh && !gh.connected) {
    if (matches('Connect GitHub', q)) commands.push({ id: 'gh', label: 'Connect GitHub', icon: 'github', group: 'Deploy', hint: 'your account', run: () => connectGitHub(false).catch((e) => setError(e.message)) })
    if (matches('Connect GitHub for other accounts', q))
      commands.push({ id: 'gh-any', label: 'Connect GitHub for other accounts', icon: 'github', group: 'Deploy', hint: 'any account or org', run: () => connectGitHub(true).catch((e) => setError(e.message)) })
  } else if (gh && !gh.installations?.length && matches('Choose GitHub repositories', q))
    commands.push({ id: 'gh', label: 'Choose GitHub repositories', icon: 'github', group: 'Deploy', hint: 'as the app owner', run: () => openLink(`https://github.com/apps/${gh.app_slug}/installations/new`) })
  for (const c of [
    { id: 'git', label: 'Public Git URL', icon: 'git' },
    { id: 'image', label: 'Docker image', icon: 'box' },
    { id: 'compose', label: 'Docker Compose file', icon: 'box' },
    { id: 'folder', label: 'Folder on my computer', icon: 'box' },
  ] as const)
    if (matches(c.label, q)) commands.push({ ...c, group: 'Deploy', run: () => open(c.id) })
  for (const d of databases) if (matches(d.label, q) || matches('database', q)) commands.push({ id: d.id, label: d.label, icon: 'database', group: 'Database', run: () => open(d.id, d.id) })
  for (const t of templates)
    if (matches(t.name, q) || matches(t.description, q) || matches('template', q))
      commands.push({
        id: 'tpl-' + t.id,
        label: t.name,
        icon: 'box',
        group: 'Templates',
        hint: t.description + (t.services.some((x) => x.suffix === 'db') ? ' · with database' : ''),
        run: () => (setTpl(t), open('template')),
      })
  for (const r of (repos ?? []).filter((r) => matches(r.full_name, q)).slice(0, 50))
    commands.push({
      id: 'repo-' + r.full_name,
      label: r.full_name,
      icon: 'github',
      hint: (r.private ? 'private · ' : '') + r.default_branch,
      group: 'GitHub repositories',
      run: () => create({ name: slug(r.full_name), source: 'github', repo: r.full_name, branch: r.default_branch }),
    })
  if (gh?.installations?.length)
    commands.push({ id: 'gh-add', label: 'Add more repositories on GitHub', icon: 'external', group: 'GitHub repositories', run: () => openLink(`https://github.com/apps/${gh.app_slug}/installations/new`) })

  if (gh?.connected && matches('Disconnect GitHub', q))
    commands.push({
      id: 'gh-off',
      label: 'Disconnect GitHub',
      icon: 'github',
      group: 'GitHub repositories',
      hint: 'then connect again',
      run: async () => {
        if (!confirm("Disconnect GitHub? Running services keep running, but GitHub services can't be redeployed until you connect again.")) return
        try {
          await api('/github', { method: 'DELETE' })
          setRepos(null)
          setGh(await api<GitHub>('/github'))
        } catch (e) {
          setError((e as Error).message)
        }
      },
    })

  const isDb = step === 'postgres' || step === 'mysql' || step === 'redis' || step === 'mongo'
  const fallback = isDb ? step : step === 'template' ? tpl?.id ?? '' : slug(step === 'image' ? value.split('/').pop() || '' : value)

  return (
    <Modal onClose={onClose} label="New service">
      {step === 'folder' ? (
        <div className="modal-form">
          <div className="row">
            <button type="button" className="ghost icon" onClick={() => open(null)} aria-label="Back">
              <Icon name="arrow" />
            </button>
            <h2>Folder on my computer</h2>
          </div>
          <p className="muted" style={{ fontSize: 13 }}>
            Run this in the folder, with a full-access token from Settings.
          </p>
          <code style={{ wordBreak: 'break-all' }}>{`npx oss-railway up --url ${panelUrl} --token <token>`}</code>
        </div>
      ) : step === 'compose' ? (
        <ComposeImport project={project} onBack={() => open(null)} onCreated={onCreated} />
      ) : step === null ? (
        <>
          <CommandList commands={commands} query={query} onQuery={setQuery} placeholder="Repo, image or database…" />
          {error && <p className="error item">{error}</p>}
        </>
      ) : (
        <form
          className="modal-form"
          onSubmit={(e) => {
            e.preventDefault()
            const n = name || fallback
            if (step === 'template' && tpl) createTemplate(tpl, n)
            else if (step === 'git') create({ name: n, source: 'git', repo: value })
            else if (step === 'image') create({ name: n, source: 'image', image: value })
            else if (isDb) create({ name: n, source: step })
          }}
        >
          <div className="row">
            <button type="button" className="ghost icon" onClick={() => open(null)} aria-label="Back">
              <Icon name="arrow" />
            </button>
            <h2>{step === 'template' ? tpl?.name : step === 'git' ? 'Git URL' : step === 'image' ? 'Docker image' : databases.find((d) => d.id === step)!.label}</h2>
          </div>
          {step === 'template' && tpl && (
            <p className="muted" style={{ fontSize: 13 }}>
              {tpl.services.map((x) => (x.suffix ? `${name || fallback}-${x.suffix} (${x.source})` : `${name || fallback} (${x.image})`)).join(' + ')}
            </p>
          )}
          {step === 'git' && (
            <label>
              Public repository URL
              <input autoFocus value={value} onChange={(e) => setValue(e.target.value)} placeholder="https://github.com/owner/repo" required />
            </label>
          )}
          {step === 'image' && (
            <label>
              Image
              <input autoFocus value={value} onChange={(e) => setValue(e.target.value)} placeholder="nginx:alpine" required />
            </label>
          )}
          <label>
            Name
            <input autoFocus={isDb || step === 'template'} value={name} onChange={(e) => setName(e.target.value)} placeholder={fallback || 'my-app'} />
          </label>
          {error && <p className="error">{error}</p>}
          <div>
            <button className="primary" disabled={busy}>
              {isDb ? 'Create database' : step === 'image' || step === 'template' ? 'Deploy' : 'Create'}
            </button>
          </div>
        </form>
      )}
    </Modal>
  )
}

// Paste a docker-compose.yml: the first press shows what will be created, the second creates it.
function ComposeImport({ project, onBack, onCreated }: { project: number; onBack: () => void; onCreated: () => void }) {
  const [yaml, setYaml] = useState('')
  const [plan, setPlan] = useState<ComposePlan | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      if (!plan) setPlan(await api<ComposePlan>('/compose', { method: 'POST', body: { yaml } }))
      else {
        const r = await api<{ services: Service[] }>('/compose', { method: 'POST', body: { yaml, create: true, project_id: project } })
        onCreated()
        go(`/s/${r.services[r.services.length - 1].id}`)
      }
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const n = plan?.services.length ?? 0
  return (
    <form className="modal-form" onSubmit={submit}>
      <div className="row">
        <button type="button" className="ghost icon" onClick={onBack} aria-label="Back">
          <Icon name="arrow" />
        </button>
        <h2>Docker Compose</h2>
      </div>
      <textarea
        autoFocus
        rows={plan ? 6 : 14}
        value={yaml}
        onChange={(e) => (setYaml(e.target.value), setPlan(null))}
        placeholder={`services:
  web:
    image: nginx:alpine
    ports: ["8080:80"]`}
        spellCheck={false}
        aria-label="docker-compose.yml"
        required
      />
      {plan && (
        <ul className="plan">
          {plan.services.map((s) => (
            <li key={s.name}>
              <div className="spread" style={{ gap: 8 }}>
                <strong className="ellipsis">{s.name}</strong>
                <span className="muted mono ellipsis">{s.image}</span>
              </div>
              <span className="muted" style={{ fontSize: 13 }}>
                {[s.port ? 'port ' + s.port : '', s.volume ? 'volume ' + s.volume : '', s.env.length ? s.env.length + ' variables' : '', s.after?.length ? 'after ' + s.after.join(', ') : ''].filter(Boolean).join(' · ')}
              </span>
              {s.notes.map((note) => (
                <span key={note} className="warn-text" style={{ fontSize: 13 }}>
                  {note}
                </span>
              ))}
            </li>
          ))}
          {plan.skipped.map((s) => (
            <li key={s.name} className="muted">
              <span>
                <s>{s.name}</s> · {s.reason}
              </span>
            </li>
          ))}
        </ul>
      )}
      {error && <p className="error">{error}</p>}
      <div>
        <button className="primary" disabled={busy || (!!plan && n === 0)}>
          {!plan ? 'Preview' : n === 1 ? 'Create 1 service' : `Create ${n} services`}
        </button>
      </div>
    </form>
  )
}
