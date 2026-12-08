// Auto-update from GitHub releases. Each release carries `latest.json` and installers signed with
// the project's updater key; the app installs only an update whose signature matches the public
// key built into it (`updater.pub`). Until that key exists the app skips update checks.
use serde::Serialize;
use tauri::AppHandle;
use tauri_plugin_updater::UpdaterExt;

const PUBKEY: &str = include_str!("../updater.pub");
const LATEST: &str = "https://github.com/KumarRoushan9234/OSS-Railway/releases/latest/download/latest.json";

#[derive(Serialize)]
pub struct Available {
    version: String,
}

fn updater(app: &AppHandle) -> Result<Option<tauri_plugin_updater::Updater>, String> {
    let key = PUBKEY.trim();
    if key.is_empty() {
        return Ok(None);
    }
    let url = LATEST.parse().map_err(|e: url::ParseError| e.to_string())?;
    app.updater_builder()
        .pubkey(key)
        .endpoints(vec![url])
        .and_then(|b| b.build())
        .map(Some)
        .map_err(|e| e.to_string())
}

/// The newer version on GitHub, if there is one.
#[tauri::command]
pub async fn check_update(app: AppHandle) -> Result<Option<Available>, String> {
    let Some(u) = updater(&app)? else { return Ok(None) };
    let found = u.check().await.map_err(|e| e.to_string())?;
    Ok(found.map(|f| Available { version: f.version }))
}

/// Downloads the update, checks its signature, installs it and restarts the app.
#[tauri::command]
pub async fn install_update(app: AppHandle) -> Result<(), String> {
    let Some(u) = updater(&app)? else { return Err("updates are not set up in this build".into()) };
    let Some(update) = u.check().await.map_err(|e| e.to_string())? else { return Err("already up to date".into()) };
    update.download_and_install(|_, _| {}, || {}).await.map_err(|e| e.to_string())?;
    app.restart()
}
