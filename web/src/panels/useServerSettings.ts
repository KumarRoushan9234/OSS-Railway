import { useEffect, useState } from 'react'
import { api } from '../api'
import { useFlash } from '../hooks'

export type ServerSettings = Record<string, string | boolean>

// Server-wide settings for the admin's settings pages: load once, edit fields, save a page's fields.
// Secrets are never sent back: their inputs stay empty and show dots when one is saved.
export function useServerSettings(admin: boolean) {
  const [s, setS] = useState<ServerSettings | null>(null)
  const [secret, setSecret] = useState<Record<string, string>>({})
  const [error, setError] = useState('')
  const [saved, flash] = useFlash()

  useEffect(() => {
    if (admin) api<ServerSettings>('/settings').then(setS, (e) => setError(e.message))
  }, [admin])

  const str = (k: string) => String(s?.[k] ?? '')
  const bind = (k: string) => ({
    value: str(k),
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => setS({ ...s, [k]: e.target.value }),
  })
  const secretInput = (k: string, placeholder = '') => ({
    value: secret[k] ?? '',
    onChange: (e: React.ChangeEvent<HTMLInputElement>) => setSecret({ ...secret, [k]: e.target.value }),
    placeholder: s?.[k + '_set'] ? '••••••••' : placeholder,
    autoComplete: 'off',
    spellCheck: false,
  })

  // save sends the page's fields (and any secrets typed), then shows "Saved" on that page's button.
  async function save(page: string, fields: string[], withSecrets = false) {
    setError('')
    try {
      const body: Record<string, string> = withSecrets ? Object.fromEntries(Object.entries(secret).filter(([, v]) => v)) : {}
      for (const f of fields) body[f] = str(f)
      setS(await api<ServerSettings>('/settings', { method: 'PUT', body }))
      if (withSecrets) setSecret({})
      flash(page)
      return true
    } catch (e) {
      setError((e as Error).message)
      return false
    }
  }

  return { s, setS, str, bind, secretInput, save, saved, flash, error, setError }
}

export type SettingsForm = ReturnType<typeof useServerSettings>
