// Tray icon and alert watcher. Closing the window keeps the app in the tray, where it checks every
// server once a minute and shows a desktop notification for each new alert (crash, failed deploy,
// app down, full disk, ...). Quit from the tray menu.
use serde_json::Value;
use std::{collections::HashMap, time::Duration};
use tauri::{
    menu::{Menu, MenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    AppHandle, Manager, WindowEvent,
};
use tauri_plugin_notification::NotificationExt;

const CHECK_EVERY: Duration = Duration::from_secs(60);

pub fn show_main(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
    }
}

pub fn setup(app: &AppHandle) -> tauri::Result<()> {
    let open = MenuItem::with_id(app, "open", "Open OSS Railway", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&open, &quit])?;
    let mut tray = TrayIconBuilder::with_id("main")
        .tooltip("OSS Railway")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, e| match e.id.as_ref() {
            "open" => show_main(app),
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|tray, e| {
            if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. } = e {
                show_main(tray.app_handle());
            }
        });
    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    }
    tray.build(app)?;

    // The window's close button hides it; the app keeps watching from the tray.
    if let Some(w) = app.get_webview_window("main") {
        let win = w.clone();
        w.on_window_event(move |e| {
            if let WindowEvent::CloseRequested { api, .. } = e {
                api.prevent_close();
                let _ = win.hide();
            }
        });
    }

    let app = app.clone();
    tauri::async_runtime::spawn(async move { watch(app).await });
    Ok(())
}

/// Alerts newer than `seen`, oldest first, and the newest time among all of them. The panel lists
/// alerts newest first. With no `seen` yet (first check after start) nothing counts as new, so
/// starting the app doesn't replay old alerts.
pub fn new_alerts(seen: Option<i64>, alerts: &[Value]) -> (Vec<String>, Option<i64>) {
    let newest = alerts.iter().filter_map(|a| a["ts"].as_i64()).max().or(seen);
    let Some(seen) = seen else { return (vec![], newest) };
    let mut fresh: Vec<(i64, String)> = alerts
        .iter()
        .filter_map(|a| Some((a["ts"].as_i64()?, a["message"].as_str()?.to_string())))
        .filter(|(ts, _)| *ts > seen)
        .collect();
    fresh.sort_by_key(|(ts, _)| *ts);
    (fresh.into_iter().map(|(_, m)| m).collect(), newest)
}

async fn watch(app: AppHandle) {
    let mut seen: HashMap<String, i64> = HashMap::new();
    loop {
        for s in crate::servers(&app) {
            let Ok(token) = crate::token(&s.id) else { continue };
            // An unreachable server is shown in the window; the tray stays quiet about it.
            let Ok(overview) = crate::call(&s.url, &token, reqwest::Method::GET, "/api/overview", None).await else { continue };
            let alerts = overview["alerts"].as_array().cloned().unwrap_or_default();
            let (fresh, newest) = new_alerts(seen.get(&s.id).copied(), &alerts);
            if let Some(n) = newest {
                seen.insert(s.id.clone(), n);
            }
            for message in fresh {
                let _ = app.notification().builder().title(&s.name).body(&message).show();
            }
        }
        tokio::time::sleep(CHECK_EVERY).await;
    }
}

#[cfg(test)]
mod tests {
    use super::new_alerts;
    use serde_json::json;

    #[test]
    fn only_alerts_after_the_first_check_are_new() {
        let first = [json!({"ts": 20, "message": "web crashed"}), json!({"ts": 10, "message": "old"})];
        let (fresh, seen) = new_alerts(None, &first);
        assert!(fresh.is_empty(), "start-up must not replay old alerts");
        assert_eq!(seen, Some(20));

        let next = [json!({"ts": 40, "message": "db down"}), json!({"ts": 30, "message": "deploy failed"}), json!({"ts": 20, "message": "web crashed"})];
        let (fresh, seen) = new_alerts(seen, &next);
        assert_eq!(fresh, vec!["deploy failed", "db down"], "oldest first");
        assert_eq!(seen, Some(40));

        let (fresh, seen) = new_alerts(seen, &[]);
        assert!(fresh.is_empty());
        assert_eq!(seen, Some(40), "an empty list keeps what was seen");
    }
}
