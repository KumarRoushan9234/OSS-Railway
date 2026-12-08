import { useEffect, useState } from "react";
import { api } from "../api";
import { go, useFlash } from "../hooks";
import {
  accents,
  setPrefs,
  usePrefs,
  type Density,
  type Theme,
} from "../prefs";
import { Icon } from "../components/ui";
import { Account, Activity, Passkeys, Tokens, TwoFactor } from "./Security";
import { AISettings, OffsiteBackups, RemoteAccess } from "./Integrations";
import { Team } from "./Team";

type ServerSettings = Record<string, string | boolean>;

export function SettingsPanel({
  admin,
  browser,
  security = false,
}: {
  admin: boolean;
  browser: boolean;
  security?: boolean;
}) {
  const prefs = usePrefs();
  const [s, setS] = useState<ServerSettings | null>(null);
  const [gh, setGh] = useState<{ connected: boolean; app_slug: string } | null>(
    null,
  );
  const [secret, setSecret] = useState<Record<string, string>>({});
  const [error, setError] = useState("");
  const [saved, flash] = useFlash();
  const [report, setReport] = useState<{
    subject: string;
    body: string;
  } | null>(null);

  useEffect(() => {
    if (!admin) return; // server-wide settings are an admin's
    Promise.all([
      api<ServerSettings>("/settings"),
      api<{ connected: boolean; app_slug: string }>("/github"),
    ]).then(
      ([a, b]) => {
        setS(a);
        setGh(b);
      },
      (e) => setError(e.message),
    );
  }, [admin]);

  const str = (k: string) => String(s?.[k] ?? "");
  const bind = (k: string) => ({
    value: str(k),
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
      setS({ ...s, [k]: e.target.value }),
  });

  async function save(
    section: string,
    fields: string[],
    extra: Record<string, string> = {},
  ) {
    setError("");
    try {
      const body: Record<string, string> = { ...extra };
      for (const f of fields) body[f] = str(f);
      setS(await api<ServerSettings>("/settings", { method: "PUT", body }));
      setSecret({});
      flash(section);
    } catch (e) {
      setError((e as Error).message);
    }
  }

  // A secret is never sent back: its field stays empty, showing dots when one is saved.
  const secretInput = (k: string, placeholder = "") => ({
    value: secret[k] ?? "",
    onChange: (e: React.ChangeEvent<HTMLInputElement>) =>
      setSecret({ ...secret, [k]: e.target.value }),
    placeholder: s?.[k + "_set"] ? "••••••••" : placeholder,
    autoComplete: "off",
    spellCheck: false,
  });
  const filledSecrets = () =>
    Object.fromEntries(Object.entries(secret).filter(([, v]) => v));

  const dashed = s?.public_ip
    ? String(s.public_ip).replaceAll(".", "-") + ".sslip.io"
    : "";

  return (
    <aside className="card drawer" aria-label="Settings">
      <div
        className="drawer-head"
        style={{ paddingBottom: 16, borderBottom: "1px solid var(--border)" }}
      >
        <div className="spread">
          <h1>Settings</h1>
          <button
            className="ghost icon"
            onClick={() => go("/")}
            aria-label="Close"
          >
            <Icon name="x" />
          </button>
        </div>
      </div>
      <div className="drawer-body">
        {error && <p className="error">{error}</p>}

        <section className="card panel stack">
          <h2>Appearance</h2>
          <div className="spread">
            <span className="muted">Theme</span>
            <div className="segmented">
              {(["system", "light", "dark"] as Theme[]).map((t) => (
                <button
                  key={t}
                  className={prefs.theme === t ? "on" : undefined}
                  onClick={() => setPrefs({ theme: t })}
                >
                  {t[0].toUpperCase() + t.slice(1)}
                </button>
              ))}
            </div>
          </div>
          <div className="spread">
            <span className="muted">Accent</span>
            <div className="row">
              {Object.entries(accents).map(([name, c]) => (
                <button
                  key={name}
                  className={`swatch${prefs.accent === name ? " on" : ""}`}
                  style={{
                    background:
                      document.documentElement.dataset.theme === "dark"
                        ? c.dark
                        : c.light,
                    color: c.light,
                  }}
                  onClick={() => setPrefs({ accent: name })}
                  aria-label={name}
                  aria-pressed={prefs.accent === name}
                />
              ))}
            </div>
          </div>
          <div className="spread">
            <span className="muted">Cards</span>
            <div className="segmented">
              {(["comfortable", "compact"] as Density[]).map((d) => (
                <button
                  key={d}
                  className={prefs.density === d ? "on" : undefined}
                  onClick={() => setPrefs({ density: d })}
                >
                  {d[0].toUpperCase() + d.slice(1)}
                </button>
              ))}
            </div>
          </div>
          <label className="check">
            <input
              type="checkbox"
              checked={prefs.grid}
              onChange={(e) => setPrefs({ grid: e.target.checked })}
            />{" "}
            Dot grid on canvas
          </label>
        </section>

        {browser && (
          <>
            <Account />
            <TwoFactor highlight={security} />
            <Passkeys />
            <Tokens />
          </>
        )}
        {admin && (
          <>
            {browser && <Team />}
            <AISettings />
            <OffsiteBackups />
            {browser && <RemoteAccess />}
          </>
        )}

        {admin && s && (
          <>
            <form
              className="card panel stack"
              onSubmit={(e) => {
                e.preventDefault();
                save("domains", ["base_domain", "panel_domain", "acme_email"]);
              }}
            >
              <h2>Domains</h2>
              <label>
                Apps domain{" "}
                <input
                  {...bind("base_domain")}
                  placeholder={dashed || "example.com"}
                />
              </label>
              {str("base_domain") && (
                <p className="muted" style={{ fontSize: 13 }}>
                  DNS:{" "}
                  <code>
                    A *.{str("base_domain")} → {str("public_ip") || "server IP"}
                  </code>
                </p>
              )}
              <label>
                Dashboard domain{" "}
                <input
                  {...bind("panel_domain")}
                  placeholder={dashed || "panel.example.com"}
                />
              </label>
              <label>
                Email for HTTPS certificates{" "}
                <input
                  type="email"
                  {...bind("acme_email")}
                  placeholder="you@example.com"
                />
              </label>
              <div>
                <button className="primary">
                  {saved === "domains" ? "Saved" : "Save"}
                </button>
              </div>
            </form>

            <form
              className="card panel stack"
              onSubmit={(e) => {
                e.preventDefault();
                save(
                  "alerts",
                  [
                    "smtp_host",
                    "smtp_port",
                    "smtp_user",
                    "alert_from",
                    "alert_to",
                    "telegram_chat",
                  ],
                  filledSecrets(),
                );
              }}
            >
              <h2>Alerts</h2>
              <label>
                Send alerts to{" "}
                <input
                  type="email"
                  multiple
                  {...bind("alert_to")}
                  placeholder="you@example.com"
                />
              </label>
              <div className="two">
                <label>
                  SMTP host{" "}
                  <input {...bind("smtp_host")} placeholder="smtp.resend.com" />
                </label>
                <label>
                  Port{" "}
                  <input
                    {...bind("smtp_port")}
                    placeholder="587"
                    inputMode="numeric"
                  />
                </label>
              </div>
              <div className="two">
                <label>
                  SMTP user <input {...bind("smtp_user")} autoComplete="off" />
                </label>
                <label>
                  SMTP password
                  <input
                    type="password"
                    {...secretInput("smtp_pass")}
                    autoComplete="new-password"
                  />
                </label>
              </div>
              <label>
                From{" "}
                <input
                  {...bind("alert_from")}
                  placeholder="alerts@example.com"
                />
              </label>
              <div className="two">
                <label>
                  Telegram bot token{" "}
                  <input {...secretInput("telegram_token", "123456:ABC…")} />
                </label>
                <label>
                  Telegram chat{" "}
                  <input
                    {...bind("telegram_chat")}
                    placeholder="-100123… or @channel"
                    autoComplete="off"
                  />
                </label>
              </div>
              <label>
                Slack webhook{" "}
                <input
                  {...secretInput(
                    "slack_webhook",
                    "https://hooks.slack.com/services/…",
                  )}
                />
              </label>
              <label>
                Discord webhook{" "}
                <input
                  {...secretInput(
                    "discord_webhook",
                    "https://discord.com/api/webhooks/…",
                  )}
                />
              </label>
              <label>
                Other webhook{" "}
                <input {...secretInput("webhook_url", "https://…")} />
              </label>
              <div className="row">
                <button className="primary">
                  {saved === "alerts" ? "Saved" : "Save"}
                </button>
                <button
                  type="button"
                  onClick={() =>
                    api("/settings/test-alert", { method: "POST" }).then(
                      () => flash("test"),
                      (e) => setError(e.message),
                    )
                  }
                >
                  {saved === "test" ? "Sent" : "Send test"}
                </button>
              </div>
            </form>

            <section className="card panel stack">
              <div className="spread">
                <h2>Daily report</h2>
                <select
                  style={{ width: "auto" }}
                  {...bind("daily_report")}
                  onChange={(e) => {
                    setS({ ...s, daily_report: e.target.value });
                    api<ServerSettings>("/settings", {
                      method: "PUT",
                      body: { daily_report: e.target.value },
                    }).then(setS, (err) => setError(err.message));
                  }}
                >
                  <option value="">On, 09:00</option>
                  <option value="off">Off</option>
                </select>
              </div>
              <div>
                <button
                  onClick={() =>
                    api<{ subject: string; body: string }>(
                      "/settings/test-report",
                      { method: "POST" },
                    ).then(setReport, (e) => setError(e.message))
                  }
                >
                  Preview
                </button>
              </div>
              {report && (
                <pre
                  style={{
                    background: "var(--sunken)",
                    padding: 12,
                    borderRadius: 6,
                    overflow: "auto",
                    margin: 0,
                  }}
                >
                  {report.subject}
                  {"\n\n"}
                  {report.body}
                </pre>
              )}
            </section>

            <form
              className="card panel stack"
              onSubmit={(e) => {
                e.preventDefault();
                save("status", ["status_page", "status_title"]);
              }}
            >
              <div className="spread">
                <h2>Status page</h2>
                <select style={{ width: "auto" }} {...bind("status_page")}>
                  <option value="">Off</option>
                  <option value="on">Public</option>
                </select>
              </div>
              {str("status_page") === "on" && (
                <>
                  <label>
                    Title{" "}
                    <input
                      {...bind("status_title")}
                      placeholder="Status"
                      maxLength={80}
                    />
                  </label>
                  {(str("panel_domain") || dashed) && (
                    <a
                      href={`https://${str("panel_domain") || dashed}/status`}
                      target="_blank"
                      rel="noreferrer"
                      className="ellipsis"
                    >
                      {(str("panel_domain") || dashed) + "/status"}
                    </a>
                  )}
                </>
              )}
              <div>
                <button className="primary">
                  {saved === "status" ? "Saved" : "Save"}
                </button>
              </div>
            </form>

            {/* Connecting the GitHub App is a browser flow; the desktop app shows the section once connected. */}
            {(browser || gh?.connected) && (
              <section className="card panel stack">
                <h2>GitHub</h2>
                {gh?.connected ? (
                  <div className="spread">
                    <span className="row">
                      <span className="dot live" />
                      {gh.app_slug}
                    </span>
                    <a
                      className="button"
                      href={`https://github.com/settings/apps/${gh.app_slug}`}
                      target="_blank"
                      rel="noreferrer"
                    >
                      Manage on GitHub
                    </a>
                  </div>
                ) : (
                  <div>
                    <a className="button primary" href="#/new">
                      Connect GitHub
                    </a>
                  </div>
                )}
              </section>
            )}
          </>
        )}
        {admin && <Activity />}
      </div>
    </aside>
  );
}
