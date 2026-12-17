import { useCallback, useEffect, useState } from 'react'
import { api } from '../api'
import type { SettingsForm } from './useServerSettings'

// Weekly windows in which a deploy waits for an admin.
export function FreezeSettings({ f }: { f: SettingsForm }) {
  return (
    <form
      className="card panel stack"
      onSubmit={(e) => {
        e.preventDefault()
        f.save('freeze', ['freeze'])
      }}
    >
      <label>
        Freeze windows <input {...f.bind('freeze')} placeholder="Fri 18:00 - Mon 09:00" />
      </label>
      <p className="muted" style={{ fontSize: 13 }}>
        Server time. Pushes and tokens wait for approval; an admin's own Deploy click goes through.
      </p>
      <div>
        <button className="primary">{f.saved === 'freeze' ? 'Saved' : 'Save'}</button>
      </div>
    </form>
  )
}

interface Registry {
  host: string
  username: string
}

// Logins for private image registries.
export function Registries() {
  const [list, setList] = useState<Registry[]>([])
  const [form, setForm] = useState({ host: '', username: '', password: '' })
  const [error, setError] = useState('')
  const load = useCallback(() => {
    api<Registry[]>('/registries').then(setList, (e) => setError(e.message))
  }, [])
  useEffect(load, [load])
  const bind = (k: keyof typeof form) => ({ value: form[k], onChange: (e: React.ChangeEvent<HTMLInputElement>) => setForm({ ...form, [k]: e.target.value }) })

  async function add(e: React.FormEvent) {
    e.preventDefault()
    setError('')
    try {
      setList(await api<Registry[]>('/registries', { method: 'POST', body: form }))
      setForm({ host: '', username: '', password: '' })
    } catch (err) {
      setError((err as Error).message)
    }
  }

  return (
    <>
      <form className="card panel stack" onSubmit={add}>
        <label>
          Registry <input {...bind('host')} placeholder="docker.io" />
        </label>
        <div className="two">
          <label>
            Username <input {...bind('username')} autoComplete="off" required />
          </label>
          <label>
            Password or token <input {...bind('password')} type="password" autoComplete="new-password" required />
          </label>
        </div>
        {error && <p className="error">{error}</p>}
        <div>
          <button className="primary">Save login</button>
        </div>
      </form>
      {list.length > 0 && (
        <div className="card list">
          {list.map((r) => (
            <div key={r.host} className="spread item">
              <span className="ellipsis">
                {r.host} <span className="faint">{r.username}</span>
              </span>
              <button className="ghost danger" onClick={() => confirm(`Remove the login for ${r.host}?`) && api(`/registries/${encodeURIComponent(r.host)}`, { method: 'DELETE' }).then(load, (e) => setError(e.message))}>
                Remove
              </button>
            </div>
          ))}
        </div>
      )}
    </>
  )
}
