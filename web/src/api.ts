export type Status = 'running' | 'stopped' | 'queued' | 'building' | 'deploying' | 'failed' | string

export interface Service {
  id: number
  name: string
  source: 'github' | 'git' | 'image' | 'upload' | 'postgres' | 'mysql' | 'redis' | 'mongo' | 'external'
  repo: string
  branch: string
  image: string
  root_dir: string
  port: number
  domain: string
  autodeploy: boolean
  cpu: number
  memory: number
  volume: string
  notify: '' | 'failures' | 'off'
  check_path: string
  previews: boolean
  parent_id: number // set on a pull request preview
  pr: number
  predeploy: string
  start_cmd: string
  build_cmd: string
  project_id: number
  x: number
  y: number
  created: number
  kind: 'app' | 'database'
  status: Status
  urls: string[]
  commit: string
  since: number
  uses: string[]
}

// A container that was on the server before OSS Railway, or was started outside it.
export interface External {
  name: string
  image: string
  state: string
  status: string
  ports: string
  project: string
  service_id: number
}

export interface Deployment {
  id: number
  status: Status
  commit: string
  message: string
  image: string
  created: number
  finished: number
}

export interface Point {
  ts: number
  cpu: number
  mem: number
  mem_limit: number
  net_rx: number
  net_tx: number
  disk: number
  disk_total: number
}

export interface Alert {
  id: number
  ts: number
  kind: string
  message: string
}

export interface Overview {
  host: Point & { t?: number }
  alerts: Alert[]
  github: boolean
  email: boolean
  panel_url: string
}

export interface Project {
  id: number
  name: string
}

export type Role = 'admin' | 'member' | 'viewer'

export interface Me {
  // token: the desktop app's API token scope ('full' or 'read'); empty in a browser
  user?: { email: string; role: Role; token?: '' | 'full' | 'read' }
  needs_setup: boolean
}

// Every non-GET request carries X-OSSR: the server rejects requests without it (CSRF guard).
export async function api<T = unknown>(path: string, opts: { method?: string; body?: unknown } = {}): Promise<T> {
  const { method = 'GET', body } = opts
  const headers: Record<string, string> = { 'X-OSSR': '1' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const res = await fetch('/api' + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: 'same-origin',
  })
  if (res.status === 204) return null as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.error || res.statusText)
  return data as T
}

export function bytes(n: number): string {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1)
  return (n / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i]
}

export function ago(ts: number): string {
  if (!ts) return ''
  const s = Math.floor(Date.now() / 1000 - ts)
  if (s < 60) return 'just now'
  if (s < 3600) return Math.floor(s / 60) + 'm ago'
  if (s < 86400) return Math.floor(s / 3600) + 'h ago'
  return Math.floor(s / 86400) + 'd ago'
}

export function duration(a: number, b: number): string {
  if (!a || !b) return ''
  const s = b - a
  return s < 60 ? s + 's' : Math.floor(s / 60) + 'm ' + (s % 60) + 's'
}

export const sourceLabel: Record<Service['source'], string> = {
  github: 'GitHub',
  git: 'Git',
  image: 'Image',
  upload: 'Folder',
  postgres: 'Postgres',
  mysql: 'MySQL',
  redis: 'Redis',
  mongo: 'MongoDB',
  external: 'Adopted',
}

// The variable an app gets when it is linked to a database.
export function urlKey(source: Service['source']): string {
  return source === 'redis' ? 'REDIS_URL' : source === 'mongo' ? 'MONGO_URL' : 'DATABASE_URL'
}

export function parseEnv(text: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const t = line.trim()
    if (!t || t.startsWith('#')) continue
    const i = t.indexOf('=')
    if (i < 1) throw new Error(`Line "${t.slice(0, 40)}" needs KEY=value`)
    let v = t.slice(i + 1)
    if (/^(['"]).*\1$/.test(v)) v = v.slice(1, -1)
    out[t.slice(0, i).trim().replace(/^export\s+/, '')] = v
  }
  return out
}

export function formatEnv(vars: Record<string, string>): string {
  return Object.entries(vars)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${v}`)
    .join('\n')
}

// linkServices gives the app a ${{db.URL}} variable pointing at the database. Returns the key used.
export async function linkServices(app: Service, db: Service): Promise<string> {
  const vars = await api<Record<string, string>>(`/services/${app.id}/env`)
  const ref = `\${{${db.name}.${urlKey(db.source)}}}`
  if (Object.values(vars).includes(ref)) return Object.keys(vars).find((k) => vars[k] === ref)!
  let key = urlKey(db.source)
  if (vars[key] !== undefined) key = db.name.toUpperCase().replace(/-/g, '_') + '_' + key
  await api(`/services/${app.id}/env`, { method: 'PUT', body: { ...vars, [key]: ref } })
  return key
}

export interface Uptime {
  path: string
  url: string
  up: boolean | null
  checked: number
  ms: number
  code: number
  error: string
  day: number | null
  week: number | null
  month: number | null
  days: number[] // the last 30 days, oldest first; -1 = no checks
}

export interface PanelInfo {
  version: string
  latest: string
  checked: number
  check_error: string
  update_available: boolean
  updating: boolean
  backups: { id: number; file: string; size: number; created: number; note: string; offsite: string }[]
}

// dayLabel names the day of a unix time: Today, Yesterday, or "Mon, Dec 7".
export function dayLabel(ts: number) {
  const d = new Date(ts * 1000)
  const today = new Date()
  const y = new Date(today)
  y.setDate(today.getDate() - 1)
  if (d.toDateString() === today.toDateString()) return 'Today'
  if (d.toDateString() === y.toDateString()) return 'Yesterday'
  return d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric', year: d.getFullYear() === today.getFullYear() ? undefined : 'numeric' })
}

export const clock = (ts: number) => new Date(ts * 1000).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })

// byDay groups rows (newest first) under their day.
export function byDay<T extends { ts: number }>(rows: T[]): [string, T[]][] {
  const out: [string, T[]][] = []
  for (const r of [...rows].sort((a, b) => b.ts - a.ts)) {
    const d = dayLabel(r.ts)
    if (out.length && out[out.length - 1][0] === d) out[out.length - 1][1].push(r)
    else out.push([d, [r]])
  }
  return out
}
