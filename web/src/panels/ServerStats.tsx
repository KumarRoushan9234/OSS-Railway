import { useState } from 'react'
import { api, bytes, type Point } from '../api'
import { go, usePoll } from '../hooks'
import { Modal } from '../components/Command'
import { Icon, Sparkline } from '../components/ui'
import { Meter, since, SystemView, type ServerInfo, type SystemInfo } from './ServerPanel'

// The whole machine at a glance: live usage over time, what uses it, and what the machine is.
// Opened from the stats box in the corner.
export function ServerStats({ onClose }: { onClose: () => void }) {
  const [range, setRange] = useState('1h')
  const [points] = usePoll(() => api<Point[]>(`/metrics/host?range=${range}`), 15000, [range])
  const [info] = usePoll(() => api<ServerInfo>('/server'), 10000)
  const [system] = usePoll(() => api<SystemInfo>('/system'), 60000)
  const last = points?.[points.length - 1]

  const charts: [string, (p: Point) => number, string, number][] = last
    ? [
        ['CPU', (p) => p.cpu, last.cpu.toFixed(1) + '%', 100],
        ['Memory', (p) => p.mem, `${bytes(last.mem)} / ${bytes(last.mem_limit)}`, last.mem_limit],
        ['Network in', (p) => p.net_rx, bytes(last.net_rx) + '/s', 0],
        ['Network out', (p) => p.net_tx, bytes(last.net_tx) + '/s', 0],
      ]
    : []
  const busiest = (info?.containers ?? []).filter((c) => c.state === 'running').sort((a, b) => b.cpu - a.cpu || b.mem - a.mem)

  return (
    <Modal onClose={onClose} label="Server stats" wide>
      <div className="modal-head spread">
        <div className="stack" style={{ gap: 2, minWidth: 0, flex: '1 1 240px' }}>
          <h1 className="ellipsis">{system?.hostname || 'Server'}</h1>
          {system?.uptime ? (
            <span className="muted" style={{ fontSize: 13 }}>
              Up {since(system.uptime)} · load {system.load.map((n) => n.toFixed(2)).join('  ')}
            </span>
          ) : null}
        </div>
        <div className="row">
          <div className="segmented">
            {['1h', '24h', '7d'].map((r) => (
              <button key={r} className={range === r ? 'on' : undefined} onClick={() => setRange(r)}>
                {r}
              </button>
            ))}
          </div>
          <button className="ghost icon" onClick={onClose} aria-label="Close">
            <Icon name="x" />
          </button>
        </div>
      </div>
      <div className="modal-body stack" style={{ padding: 'var(--s5)', gap: 'var(--s4)' }}>
        {!points || points.length < 2 ? (
          <p className="muted">Collecting data…</p>
        ) : (
          <div className="charts">
            {charts.map(([label, get, now, max]) => (
              <div key={label} className="card chart">
                <div className="spread">
                  <span className="muted">{label}</span>
                  <span>{now}</span>
                </div>
                <Sparkline values={points.map(get)} max={max} height={90} />
              </div>
            ))}
          </div>
        )}

        {info && (
          <section className="card panel stack">
            <div className="spread">
              <h2>Capacity</h2>
              <span className="muted" style={{ fontSize: 13 }}>
                {info.host.cpus} CPU cores
              </span>
            </div>
            <Meter label="Memory" used={info.host.mem} total={info.host.mem_total} format={bytes} />
            <Meter label="Disk" used={info.host.disk} total={info.host.disk_total} format={bytes} />
            {system?.swap ? <Meter label="Swap" used={system.swap_used} total={system.swap} format={bytes} /> : null}
          </section>
        )}

        {busiest.length > 0 && (
          <section className="stack" style={{ gap: 8 }}>
            <h2>Containers</h2>
            <div className="card table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>CPU</th>
                    <th>Memory</th>
                  </tr>
                </thead>
                <tbody>
                  {busiest.map((c) => (
                    <tr key={c.id}>
                      <td className="ellipsis" style={{ maxWidth: 320 }}>
                        {c.service_id ? (
                          <a href={`#/s/${c.service_id}/metrics`} onClick={onClose} style={{ color: 'var(--accent)' }}>
                            {c.name}
                          </a>
                        ) : (
                          c.name
                        )}
                      </td>
                      <td>{c.cpu.toFixed(1)}%</td>
                      <td>
                        {bytes(c.mem)}
                        {c.mem_limit && info && c.mem_limit < info.host.mem_total ? <span className="faint"> / {bytes(c.mem_limit)}</span> : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
        )}

        {system && <SystemView s={system} />}

        <div>
          <button onClick={() => (onClose(), go('/server'))}>
            Ports, volumes and panel <Icon name="arrow" size={14} />
          </button>
        </div>
      </div>
    </Modal>
  )
}
