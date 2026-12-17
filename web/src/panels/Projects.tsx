import { useState } from 'react'
import { api, type Project } from '../api'
import { Modal } from '../components/Command'

// The project switcher in the top bar. A project's services have a private network of their own.
export function ProjectSwitcher({ projects, current, empty, canEdit, onChange, onReload }: { projects: Project[]; current: number; empty: boolean; canEdit: boolean; onChange: (id: number) => void; onReload: () => void }) {
  const [dialog, setDialog] = useState<'new' | 'copy' | null>(null)
  const [name, setName] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function choose(value: string) {
    setName('')
    setError('')
    if (value === 'new' || value === 'copy') return setDialog(value)
    if (value === 'delete') {
      if (!confirm('Delete this empty project?')) return
      try {
        await api(`/projects/${current}`, { method: 'DELETE' })
        onChange(0)
        onReload()
      } catch (e) {
        alert((e as Error).message)
      }
      return
    }
    onChange(Number(value))
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      const path = dialog === 'new' ? '/projects' : `/projects/${current}/copy`
      const r = await api<{ id: number }>(path, { method: 'POST', body: { name } })
      onReload()
      onChange(r.id)
      setDialog(null)
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <select className="project" value={current} onChange={(e) => choose(e.target.value)} aria-label="Project">
        <option value={0}>Default</option>
        {projects.map((p) => (
          <option key={p.id} value={p.id}>
            {p.name}
          </option>
        ))}
        {canEdit && (
          <optgroup label="Project">
            <option value="new">New…</option>
            {!empty && <option value="copy">Copy as environment…</option>}
            {empty && current !== 0 && <option value="delete">Delete</option>}
          </optgroup>
        )}
      </select>
      {dialog && (
        <Modal onClose={() => setDialog(null)} label={dialog === 'new' ? 'New project' : 'Copy as environment'}>
          <form className="modal-form" onSubmit={submit}>
            <h2>{dialog === 'new' ? 'New project' : 'Copy as environment'}</h2>
            <label>
              Name
              <input autoFocus value={name} onChange={(e) => setName(e.target.value)} placeholder={dialog === 'new' ? 'shop' : 'staging'} required maxLength={20} />
            </label>
            {dialog === 'copy' && (
              <p className="muted" style={{ fontSize: 13 }}>
                Every service is copied and deployed. Databases start empty; domains are not copied.
              </p>
            )}
            {error && <p className="error">{error}</p>}
            <div>
              <button className="primary" disabled={busy}>
                {dialog === 'new' ? 'Create' : 'Copy'}
              </button>
            </div>
          </form>
        </Modal>
      )}
    </>
  )
}
