import { useEffect, useRef, useState } from 'react'
import { api } from '../api'

// Colour and cursor codes: the shell is told it has a dumb terminal, but some programs send them anyway.
const escapes = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*(\x07|\x1b\\)|\x1b[=>]|\r(?=\n)/g
const MAX_CHARS = 200_000

// A shell in the service's container: output above, one command line below.
export function Terminal({ serviceId }: { serviceId: number }) {
  const [out, setOut] = useState('')
  const [line, setLine] = useState('')
  const [session, setSession] = useState('')
  const [ended, setEnded] = useState(false)
  const [error, setError] = useState('')
  const [run, setRun] = useState(0)
  const history = useRef<string[]>([])
  const at = useRef(0)
  const box = useRef<HTMLPreElement>(null)

  useEffect(() => {
    let source: EventSource | null = null
    let id = ''
    let gone = false
    setOut('')
    setEnded(false)
    setError('')
    api<{ session: string }>(`/services/${serviceId}/terminal`, { method: 'POST' }).then(
      (r) => {
        id = r.session
        if (gone) return void api(`/terminal/${id}`, { method: 'DELETE' }).catch(() => {})
        setSession(id)
        source = new EventSource(`/api/terminal/${id}`)
        source.onmessage = (e) => setOut((o) => (o + (JSON.parse(e.data) as string).replace(escapes, '')).slice(-MAX_CHARS))
        const stop = () => {
          source?.close()
          setEnded(true)
        }
        source.addEventListener('done', stop)
        source.onerror = stop
      },
      (e) => setError(e.message),
    )
    return () => {
      gone = true
      source?.close()
      if (id) api(`/terminal/${id}`, { method: 'DELETE' }).catch(() => {})
    }
  }, [serviceId, run])

  useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight
  }, [out])

  const send = (input: string) => api(`/terminal/${session}`, { method: 'POST', body: { input } }).catch((e) => setError(e.message))

  function key(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'Enter') {
      if (line.trim()) history.current.push(line)
      at.current = history.current.length
      send(line + '\n')
      setLine('')
    } else if (e.ctrlKey && (e.key === 'c' || e.key === 'd') && !window.getSelection()?.toString()) {
      e.preventDefault()
      send(e.key === 'c' ? '\x03' : '\x04')
    } else if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      e.preventDefault()
      at.current = Math.max(0, Math.min(history.current.length, at.current + (e.key === 'ArrowUp' ? -1 : 1)))
      setLine(history.current[at.current] ?? '')
    } else if (e.key === 'Escape') {
      e.stopPropagation()
    }
  }

  return (
    <div className="stack" style={{ gap: 8 }}>
      {error && <p className="error">{error}</p>}
      <pre className="logs terminal" ref={box}>
        {out}
      </pre>
      {ended ? (
        <div>
          <button className="primary" onClick={() => setRun(run + 1)}>
            Reconnect
          </button>
        </div>
      ) : (
        <input className="mono" value={line} onChange={(e) => setLine(e.target.value)} onKeyDown={key} aria-label="Command" autoFocus spellCheck={false} autoCapitalize="off" autoComplete="off" />
      )}
    </div>
  )
}
