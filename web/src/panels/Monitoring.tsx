import { useEffect, useMemo, useState } from "react";
import { api, byDay, clock, type Service, type Uptime } from "../api";
import { usePoll } from "../hooks";
import type { SettingsForm } from "./useServerSettings";

interface AlertRow {
  id: number;
  ts: number;
  kind: string;
  service_id: number;
  message: string;
}

// Alert kinds, grouped the way people look for them.
const alertGroups: { label: string; kinds: string[] }[] = [
  { label: "Deploys", kinds: ["deploy_failed"] },
  { label: "Crashes", kinds: ["crash", "crash_loop", "oom", "unhealthy"] },
  { label: "Uptime", kinds: ["down", "up"] },
  { label: "Resources", kinds: ["high_memory", "disk_full"] },
  { label: "Backups and cron", kinds: ["backup_failed", "cron_failed"] },
  { label: "Security", kinds: ["security"] },
];

const goodKinds = new Set(["up"]);

function Channels({ f }: { f: SettingsForm }) {
  const on = (k: string) => !!f.s?.[k];
  const channels = [
    { name: "Email", on: !!f.str("smtp_host") && !!f.str("alert_to") },
    {
      name: "Telegram",
      on: on("telegram_token_set") && !!f.str("telegram_chat"),
    },
    { name: "Slack", on: on("slack_webhook_set") },
    { name: "Discord", on: on("discord_webhook_set") },
    { name: "Webhook", on: on("webhook_url_set") },
  ];
  return (
    <div className="row wrap" style={{ gap: 6 }}>
      {channels.map((c) => (
        <span key={c.name} className={`chip${c.on ? " on" : ""}`}>
          <span className={`dot ${c.on ? "ok" : ""}`} />
          {c.name}
        </span>
      ))}
    </div>
  );
}

export function AlertsPage({
  f,
  services,
}: {
  f: SettingsForm;
  services: Service[];
}) {
  const [rows] = usePoll(() => api<AlertRow[]>("/alerts"), 15000);
  const [group, setGroup] = useState("");
  const [service, setService] = useState(0);
  const names = useMemo(
    () => new Map(services.map((s) => [s.id, s.name])),
    [services],
  );
  const kinds = alertGroups.find((g) => g.label === group)?.kinds;
  const shown = (rows ?? []).filter(
    (r) =>
      (!kinds || kinds.includes(r.kind)) &&
      (!service || r.service_id === service),
  );
  const week = (rows ?? []).filter(
    (r) => r.ts > Date.now() / 1000 - 7 * 86400 && !goodKinds.has(r.kind),
  ).length;

  return (
    <>
      <form
        className="card panel stack"
        onSubmit={(e) => {
          e.preventDefault();
          f.save(
            "alerts",
            [
              "smtp_host",
              "smtp_port",
              "smtp_user",
              "alert_from",
              "alert_to",
              "telegram_chat",
            ],
            true,
          );
        }}
      >
        <div className="spread wrap">
          <h2>Where alerts go</h2>
          <Channels f={f} />
        </div>
        <label>
          Send alerts to{" "}
          <input
            type="email"
            multiple
            {...f.bind("alert_to")}
            placeholder="you@example.com"
          />
        </label>
        <div className="two">
          <label>
            SMTP host{" "}
            <input {...f.bind("smtp_host")} placeholder="smtp.resend.com" />
          </label>
          <label>
            Port{" "}
            <input
              {...f.bind("smtp_port")}
              placeholder="587"
              inputMode="numeric"
            />
          </label>
        </div>
        <div className="two">
          <label>
            SMTP user <input {...f.bind("smtp_user")} autoComplete="off" />
          </label>
          <label>
            SMTP password
            <input
              type="password"
              {...f.secretInput("smtp_pass")}
              autoComplete="new-password"
            />
          </label>
        </div>
        <label>
          From{" "}
          <input {...f.bind("alert_from")} placeholder="alerts@example.com" />
        </label>
        <div className="two">
          <label>
            Telegram bot token{" "}
            <input {...f.secretInput("telegram_token", "123456:ABC…")} />
          </label>
          <label>
            Telegram chat{" "}
            <input
              {...f.bind("telegram_chat")}
              placeholder="-100123… or @channel"
              autoComplete="off"
            />
          </label>
        </div>
        <label>
          Slack webhook{" "}
          <input
            {...f.secretInput(
              "slack_webhook",
              "https://hooks.slack.com/services/…",
            )}
          />
        </label>
        <label>
          Discord webhook{" "}
          <input
            {...f.secretInput(
              "discord_webhook",
              "https://discord.com/api/webhooks/…",
            )}
          />
        </label>
        <label>
          Other webhook <input {...f.secretInput("webhook_url", "https://…")} />
        </label>
        <div className="row">
          <button className="primary">
            {f.saved === "alerts" ? "Saved" : "Save"}
          </button>
          <button
            type="button"
            onClick={() =>
              api("/settings/test-alert", { method: "POST" }).then(
                () => f.flash("test"),
                (e) => f.setError(e.message),
              )
            }
          >
            {f.saved === "test" ? "Sent" : "Send test"}
          </button>
        </div>
      </form>

      <section className="stack" style={{ gap: 8 }}>
        <div className="spread wrap">
          <h2>
            History <span className="faint">· {week} in the last 7 days</span>
          </h2>
          <div className="row wrap">
            <select
              style={{ width: "auto" }}
              value={group}
              onChange={(e) => setGroup(e.target.value)}
              aria-label="Kind"
            >
              <option value="">All kinds</option>
              {alertGroups.map((g) => (
                <option key={g.label}>{g.label}</option>
              ))}
            </select>
            <select
              style={{ width: "auto" }}
              value={service}
              onChange={(e) => setService(Number(e.target.value))}
              aria-label="Service"
            >
              <option value={0}>All services</option>
              {services.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </div>
        </div>
        {rows && shown.length === 0 && (
          <p className="card panel muted">No alerts</p>
        )}
        {byDay(shown).map(([day, list]) => (
          <div key={day} className="stack" style={{ gap: 6 }}>
            <span className="day">{day}</span>
            <div className="card list">
              {list.map((r) => (
                <div key={r.id} className="item">
                  <div className="event">
                    <span
                      className={`dot ${goodKinds.has(r.kind) ? "ok" : "failed"}`}
                    />
                    <span className="event-main">
                      <span>{r.message}</span>
                      <span className="faint event-meta">
                        {r.kind.replace("_", " ")}
                        {r.service_id && names.get(r.service_id) ? (
                          <>
                            {" · "}
                            <a href={`#/s/${r.service_id}/logs`}>
                              {names.get(r.service_id)}
                            </a>
                          </>
                        ) : null}
                      </span>
                    </span>
                    <span
                      className="faint nowrap"
                      title={new Date(r.ts * 1000).toLocaleString()}
                    >
                      {clock(r.ts)}
                    </span>
                  </div>
                </div>
              ))}
            </div>
          </div>
        ))}
      </section>
    </>
  );
}

interface Report {
  subject: string;
  body: string;
  on: boolean;
  email: boolean;
  last_sent: string;
}

export function ReportPage({ f }: { f: SettingsForm }) {
  const [r, setR] = useState<Report | null>(null);
  const [sent, setSent] = useState(false);
  const load = () =>
    api<Report>("/report").then(setR, (e) => f.setError(e.message));
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => void load(), []);
  if (!r) return null;

  async function toggle(on: boolean) {
    f.setS({ ...f.s, daily_report: on ? "" : "off" });
    try {
      await api("/settings", {
        method: "PUT",
        body: { daily_report: on ? "" : "off" },
      });
      load();
    } catch (e) {
      f.setError((e as Error).message);
    }
  }

  return (
    <>
      <section className="card panel stack">
        <div className="spread">
          <h2>Every day at 09:00</h2>
          <div className="segmented">
            <button
              className={r.on ? "on" : undefined}
              onClick={() => toggle(true)}
            >
              On
            </button>
            <button
              className={!r.on ? "on" : undefined}
              onClick={() => toggle(false)}
            >
              Off
            </button>
          </div>
        </div>
        <dl className="facts">
          <div>
            <dt>Sent to</dt>
            <dd>
              {r.email ? (
                f.str("alert_to")
              ) : (
                <a href="#/settings/alerts" style={{ color: "var(--accent)" }}>
                  Set up email
                </a>
              )}
            </dd>
          </div>
          {r.email && (
            <div>
              <dt>Last sent</dt>
              <dd>{r.last_sent || "Not yet"}</dd>
            </div>
          )}
        </dl>
        {r.email && (
          <div>
            <button
              onClick={() =>
                api("/settings/test-report", { method: "POST" }).then(
                  () => setSent(true),
                  (e) => f.setError(e.message),
                )
              }
            >
              {sent ? "Sent" : "Send now"}
            </button>
          </div>
        )}
      </section>
      <section className="stack" style={{ gap: 8 }}>
        <h2>Today's report</h2>
        <div className="card report">
          <b>{r.subject}</b>
          <pre>{r.body}</pre>
        </div>
      </section>
    </>
  );
}

function UptimeRow({ s }: { s: Service }) {
  const [u] = usePoll(() => api<Uptime>(`/services/${s.id}/uptime`), 30000, [
    s.id,
  ]);
  if (!u) return null;
  const pct = (n: number | null) =>
    n === null ? "–" : n.toFixed(n === 100 ? 0 : 2) + "%";
  return (
    <div className="item stack" style={{ gap: 8 }}>
      <div className="spread">
        <span className="row" style={{ minWidth: 0 }}>
          <span
            className={`dot ${u.up === null ? "" : u.up ? "ok" : "failed"}`}
          />
          <a href={`#/s/${s.id}/metrics`} className="ellipsis">
            {s.name}
          </a>
          <span className="faint hide-sm">
            {u.up === null
              ? "not checked yet"
              : u.up
                ? `${u.ms} ms`
                : u.error || `HTTP ${u.code}`}
          </span>
        </span>
        <span className="row faint nowrap" style={{ fontSize: 12 }}>
          <span title="24 hours">{pct(u.day)}</span>
          <span title="7 days">{pct(u.week)}</span>
          <b style={{ color: "var(--text)" }} title="30 days">
            {pct(u.month)}
          </b>
        </span>
      </div>
      <div className="bars" aria-label="Last 30 days">
        {u.days.map((d, i) => (
          <span
            key={i}
            className={d < 0 ? "" : d >= 99.9 ? "ok" : d >= 95 ? "warn" : "bad"}
            title={d < 0 ? "No checks" : d.toFixed(2) + "%"}
          />
        ))}
      </div>
    </div>
  );
}

export function StatusPage({
  f,
  services,
}: {
  f: SettingsForm;
  services: Service[];
}) {
  const checked = services.filter((s) => s.check_path && s.kind === "app");
  const host =
    f.str("panel_domain") ||
    (f.str("public_ip")
      ? f.str("public_ip").replaceAll(".", "-") + ".sslip.io"
      : "");
  const on = f.str("status_page") === "on";
  return (
    <>
      <form
        className="card panel stack"
        onSubmit={(e) => {
          e.preventDefault();
          f.save("status", ["status_page", "status_title"]);
        }}
      >
        <div className="spread">
          <h2>Public page</h2>
          <select
            style={{ width: "auto" }}
            {...f.bind("status_page")}
            aria-label="Status page"
          >
            <option value="">Off</option>
            <option value="on">On</option>
          </select>
        </div>
        <label>
          Title{" "}
          <input
            {...f.bind("status_title")}
            placeholder="Status"
            maxLength={80}
          />
        </label>
        {on && host && (
          <a
            href={`https://${host}/status`}
            target="_blank"
            rel="noreferrer"
            className="ellipsis"
            style={{ color: "var(--accent)" }}
          >
            {host}/status
          </a>
        )}
        <div>
          <button className="primary">
            {f.saved === "status" ? "Saved" : "Save"}
          </button>
        </div>
      </form>
      <section className="stack" style={{ gap: 8 }}>
        <div className="spread">
          <h2>On the page</h2>
          <span className="faint" style={{ fontSize: 12 }}>
            24h · 7d · 30d
          </span>
        </div>
        <div className="card list">
          {checked.length === 0 && (
            <p className="item muted">
              Apps with an uptime check (Settings → Uptime check) show here.
            </p>
          )}
          {checked.map((s) => (
            <UptimeRow key={s.id} s={s} />
          ))}
        </div>
      </section>
    </>
  );
}
