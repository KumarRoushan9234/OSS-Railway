import { useState } from 'react'
import { ago, api, type Role } from '../api'
import { usePoll } from '../hooks'

interface TeamInfo {
  members: { id: number; email: string; role: Role; created: number; two_factor: boolean; you: boolean }[]
  invites: { id: number; role: Role; created: number; expires: number }[]
}

const roles: Role[] = ['admin', 'member', 'viewer']
const roleLabel: Record<Role, string> = { admin: 'Admin', member: 'Member', viewer: 'Viewer' }

// Admins invite people with a one-time link and change or remove their roles.
export function Team() {
  const [team, reload] = usePoll(() => api<TeamInfo>('/team'), 60000)
  const [role, setRole] = useState<Role>('member')
  const [link, setLink] = useState('')
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')

  async function run(fn: () => Promise<unknown>) {
    setError('')
    try {
      await fn()
      reload()
    } catch (e) {
      setError((e as Error).message)
    }
  }

  async function invite() {
    await run(async () => {
      const r = await api<{ link: string }>('/team/invites', { method: 'POST', body: { role } })
      setLink(r.link)
      setCopied(false)
    })
  }

  if (!team) return null
  return (
    <section className="card panel stack">
      <h2>Team</h2>
      {team.members.map((m) => (
        <div key={m.id} className="spread" style={{ flexWrap: 'wrap', rowGap: 8 }}>
          <span className="stack ellipsis" style={{ gap: 2, flex: '1 1 200px' }}>
            <span className="ellipsis">
              {m.email}
              {m.you && <span className="muted"> · you</span>}
            </span>
            <span className="muted" style={{ fontSize: 13 }}>
              {m.two_factor ? 'Two-factor on' : 'Two-factor off'} · joined {ago(m.created)}
            </span>
          </span>
          <span className="row">
            <select
              style={{ width: 'auto' }}
              value={m.role}
              aria-label={`Role of ${m.email}`}
              onChange={(e) => run(() => api(`/team/${m.id}`, { method: 'PATCH', body: { role: e.target.value } }))}
            >
              {roles.map((r) => (
                <option key={r} value={r}>
                  {roleLabel[r]}
                </option>
              ))}
            </select>
            {!m.you && (
              <button
                className="ghost danger"
                onClick={() => confirm(`Remove ${m.email}? Their sessions and tokens stop working.`) && run(() => api(`/team/${m.id}`, { method: 'DELETE' }))}
              >
                Remove
              </button>
            )}
          </span>
        </div>
      ))}
      <div className="row">
        <select style={{ width: 'auto' }} value={role} onChange={(e) => setRole(e.target.value as Role)} aria-label="Role for the invite">
          {roles.map((r) => (
            <option key={r} value={r}>
              {roleLabel[r]}
            </option>
          ))}
        </select>
        <button onClick={invite}>Create invite link</button>
      </div>
      {link && (
        <div className="row">
          <input readOnly value={link} onFocus={(e) => e.target.select()} aria-label="Invite link" className="mono" />
          <button onClick={() => navigator.clipboard.writeText(link).then(() => setCopied(true))}>{copied ? 'Copied' : 'Copy'}</button>
        </div>
      )}
      {team.invites.map((i) => (
        <div key={i.id} className="spread">
          <span className="muted" style={{ fontSize: 13 }}>
            {roleLabel[i.role]} invite · expires {new Date(i.expires * 1000).toLocaleDateString()}
          </span>
          <button className="ghost" onClick={() => run(() => api(`/team/invites/${i.id}`, { method: 'DELETE' }))}>
            Cancel
          </button>
        </div>
      ))}
      {error && <p className="error">{error}</p>}
    </section>
  )
}
