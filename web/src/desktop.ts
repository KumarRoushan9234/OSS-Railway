// In the desktop app the dashboard runs on a private local address, on an API token. Links to other
// sites, and the pages a token can't use (sign-in security, the team, GitHub setup), open in the
// system browser through the app; local connections to services are opened by the app too.

let desktop = false

export function setDesktop(on: boolean) {
  desktop = on
}

export function inDesktop() {
  return desktop
}

async function call<T>(path: string, method: string, body?: unknown): Promise<T> {
  const res = await fetch(path, { method, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body ? JSON.stringify(body) : undefined })
  if (!res.ok) throw new Error(((await res.json().catch(() => ({}))) as { error?: string }).error || res.statusText)
  return (res.status === 204 ? null : await res.json()) as T
}

// openLink opens a URL, or a path on this server ("/#/settings/security"), in a browser.
export function openLink(url: string) {
  if (!desktop) {
    window.open(url, '_blank', 'noopener')
    return Promise.resolve()
  }
  return call('/__ossr/browser', 'POST', { url })
}

export interface LocalPort {
  service: number
  address: string
}

export const localPorts = {
  list: () => call<LocalPort[]>('/__ossr/ports', 'GET'),
  open: (service: number, port: number) => call<LocalPort>('/__ossr/ports', 'POST', { service, port }),
  close: (service: number) => call<null>('/__ossr/ports?service=' + service, 'DELETE'),
}
