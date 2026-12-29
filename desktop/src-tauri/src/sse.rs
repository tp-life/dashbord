//! Rust-side activity stream subscriber and native notifications (docs/plans/desktop-app.md §6.2).
//!
//! The page keeps its own EventSource for the UI; this subscriber exists so reminders and alerts
//! reach the desktop while the window is hidden or not yet signed in. In the desktop the page no
//! longer raises Web Notifications (web/src/shell/desktop.ts), so this is the only system popup.

use std::collections::VecDeque;
use std::io::{BufRead, BufReader};
use std::sync::Arc;
use std::time::{Duration, Instant};

use serde::Deserialize;
use tauri::{AppHandle, Manager};

use crate::config;
use crate::state::Shared;
use crate::window;

#[derive(Debug, Deserialize)]
struct Message {
    #[serde(default)]
    seq: i64,
    #[serde(rename = "type")]
    kind: String,
    activity: Option<Activity>,
}

#[derive(Debug, Deserialize)]
struct Activity {
    #[serde(default)]
    seq: i64,
    #[serde(rename = "type", default)]
    kind: String,
    #[serde(default)]
    severity: String,
    #[serde(default)]
    title: String,
    #[serde(default)]
    detail: String,
    #[serde(default)]
    at: String,
    link: Option<Link>,
}

#[derive(Debug, Clone, Deserialize, serde::Serialize)]
pub struct Link {
    pub module: String,
    #[serde(default)]
    pub tab: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub r#ref: String,
}

/// Starts the subscriber thread (one per app run; it follows backend changes on its own).
pub fn spawn(app: AppHandle) {
    std::thread::spawn(move || run(app));
}

fn run(app: AppHandle) {
    let shared = app.state::<Arc<Shared>>().inner().clone();
    let mut last_id: i64 = 0;
    let mut last_addr = String::new();
    let mut seen: VecDeque<i64> = VecDeque::new();
    let mut backoff = Duration::from_secs(1);
    loop {
        if shared.is_quitting() {
            return;
        }
        let Some((addr, token)) = shared.events_endpoint() else {
            std::thread::sleep(Duration::from_millis(500));
            continue;
        };
        if addr != last_addr {
            // Another backend (takeover, key ring restart): its sequence numbers start over.
            last_id = 0;
            seen.clear();
            last_addr = addr.clone();
        }
        let agent = ureq::AgentBuilder::new()
            .timeout_connect(Duration::from_secs(3))
            // The server sends heartbeats well within this.
            .timeout_read(Duration::from_secs(90))
            .build();
        let mut req = agent
            .get(&format!("http://{addr}/api/events/stream"))
            .set("Accept", "text/event-stream");
        if let Some(t) = &token {
            req = req.set("Authorization", &format!("Bearer {t}"));
        }
        if last_id > 0 {
            req = req.set("Last-Event-ID", &last_id.to_string());
        }
        match req.call() {
            Ok(resp) => {
                set_state(&shared, |e| {
                    e.connected = true;
                    e.needs_auth = false;
                    e.down_since = None;
                });
                backoff = Duration::from_secs(1);
                let reader = BufReader::new(resp.into_reader());
                let mut data = String::new();
                for line in reader.lines() {
                    let Ok(line) = line else { break };
                    if shared.is_quitting() {
                        return;
                    }
                    if let Some(v) = line.strip_prefix("id:") {
                        if let Ok(id) = v.trim().parse() {
                            last_id = id;
                        }
                    } else if let Some(v) = line.strip_prefix("data:") {
                        data.push_str(v.trim_start());
                    } else if line.is_empty() && !data.is_empty() {
                        if let Ok(m) = serde_json::from_str::<Message>(&data) {
                            handle(&app, &shared, m, &mut seen);
                        }
                        data.clear();
                    }
                    if shared.events_endpoint().map(|(a, _)| a) != Some(addr.clone()) {
                        break;
                    }
                }
            }
            Err(ureq::Error::Status(401, _)) => {
                set_state(&shared, |e| {
                    e.connected = false;
                    e.needs_auth = true;
                    e.page_token = None;
                });
                std::thread::sleep(Duration::from_secs(3));
                continue;
            }
            Err(_) => {}
        }
        set_state(&shared, |e| {
            e.connected = false;
            if e.down_since.is_none() {
                e.down_since = Some(Instant::now());
            }
        });
        std::thread::sleep(backoff);
        backoff = (backoff * 2).min(Duration::from_secs(5));
    }
}

fn set_state(shared: &Shared, f: impl FnOnce(&mut crate::state::EventsState)) {
    if let Ok(mut e) = shared.events.lock() {
        f(&mut e);
    }
}

/// 输入本机活动与流事件名称，返回通知偏好分类。不支持的活动返回空，避免其他业务的原始提醒和转发同时弹窗。
fn bucket(a: &Activity, stream_type: &str) -> Option<&'static str> {
    let kind = if a.kind.is_empty() {
        stream_type
    } else {
        a.kind.as_str()
    };
    match kind {
        // 只有带行情导航的策略裁决消息可替代原始行情事件。其他业务仍使用各自的原有入口。
        "push.desktop" if a.link.as_ref().is_some_and(|link| link.module == "market") => {
            Some("reminders")
        }
        "push.desktop" | "market.alert" => None,
        "schedule.reminder"
        | "rss.rule_matched"
        | "github.alert"
        | "hot.keyword_matched"
        | "weekly.generated" => Some("reminders"),
        "deploy.failed" => Some("errors"),
        "plugin.notify" => Some("plugins"),
        _ if a.severity == "error" => Some("errors"),
        _ => None,
    }
}

fn debug() -> bool {
    std::env::var_os("DASHBORD_DESKTOP_DEBUG").is_some()
}

fn handle(app: &AppHandle, shared: &Shared, m: Message, seen: &mut VecDeque<i64>) {
    if debug() {
        eprintln!(
            "[desktop] event {} seq={} activity={}",
            m.kind,
            m.seq,
            m.activity.is_some()
        );
    }
    let Some(a) = m.activity else { return };
    let seq = if a.seq > 0 { a.seq } else { m.seq };
    if seq > 0 {
        if seen.contains(&seq) {
            return;
        }
        seen.push_back(seq);
        if seen.len() > 256 {
            seen.pop_front();
        }
    }
    let Some(kind) = bucket(&a, &m.kind) else {
        return;
    };
    let prefs = config::load().settings.notifications;
    let on = prefs.enabled
        && match kind {
            "reminders" => prefs.reminders,
            "plugins" => prefs.plugins,
            _ => prefs.errors,
        };
    if !on || is_stale(&a.at) {
        if debug() {
            eprintln!(
                "[desktop] skip {kind}: enabled={on} stale={}",
                is_stale(&a.at)
            );
        }
        return;
    }
    if prefs.skip_when_focused && window::main_focused(app) {
        if debug() {
            let w = app.get_webview_window(window::MAIN);
            eprintln!(
                "[desktop] skip {kind}: main window focused (flag={}, visible={:?})",
                shared
                    .main_focused
                    .load(std::sync::atomic::Ordering::SeqCst),
                w.map(|w| w.is_visible())
            );
        }
        return;
    }
    let title = a
        .title
        .trim_start_matches("日程提醒：")
        .trim_start_matches("待办提醒：")
        .to_string();
    let title = if title.is_empty() {
        "Dashbord".to_string()
    } else {
        title
    };
    notify(app.clone(), &title, &a.detail, a.link, shared);
}

/// Replayed entries older than 15 minutes (after a long disconnect) are not worth a popup.
fn is_stale(at: &str) -> bool {
    let Ok(t) = time_from_rfc3339(at) else {
        return false;
    };
    t.elapsed()
        .map(|d| d > Duration::from_secs(15 * 60))
        .unwrap_or(false)
}

fn time_from_rfc3339(s: &str) -> Result<std::time::SystemTime, ()> {
    // Minimal RFC 3339 parse (YYYY-MM-DDTHH:MM:SS[.frac](Z|±HH:MM)), enough for the backend's timestamps.
    let b = s.as_bytes();
    if b.len() < 20 {
        return Err(());
    }
    let num = |r: std::ops::Range<usize>| s.get(r).and_then(|v| v.parse::<i64>().ok()).ok_or(());
    let (y, mo, d, h, mi, se) = (
        num(0..4)?,
        num(5..7)?,
        num(8..10)?,
        num(11..13)?,
        num(14..16)?,
        num(17..19)?,
    );
    let mut i = 19;
    while i < b.len() && (b[i] == b'.' || b[i].is_ascii_digit()) {
        i += 1;
    }
    let offset = match b.get(i) {
        Some(b'Z') | Some(b'z') => 0,
        Some(sign @ (b'+' | b'-')) => {
            let oh = num(i + 1..i + 3)?;
            let om = num(i + 4..i + 6)?;
            let o = oh * 3600 + om * 60;
            if *sign == b'+' {
                o
            } else {
                -o
            }
        }
        _ => return Err(()),
    };
    // Days from civil (Howard Hinnant).
    let y2 = if mo <= 2 { y - 1 } else { y };
    let era = y2.div_euclid(400);
    let yoe = y2 - era * 400;
    let mp = (mo + 9) % 12;
    let doy = (153 * mp + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    let days = era * 146097 + doe - 719468;
    let secs = days * 86400 + h * 3600 + mi * 60 + se - offset;
    if secs < 0 {
        return Err(());
    }
    Ok(std::time::UNIX_EPOCH + Duration::from_secs(secs as u64))
}

/// "schedule/agenda" style hash route for a link (the page's openLink does the rest).
#[allow(dead_code)]
pub fn route_of(l: &Link) -> String {
    let mut r = l.module.clone();
    if !l.tab.is_empty() {
        r.push('/');
        r.push_str(&l.tab);
    }
    r
}

fn notify(app: AppHandle, title: &str, body: &str, link: Option<Link>, shared: &Shared) {
    let mut n = notify_rust::Notification::new();
    n.summary(title).body(body).appname("Dashbord");
    #[cfg(target_os = "linux")]
    {
        n.action("default", "打开").icon("dashbord-desktop");
        let link2 = link.clone();
        let res = n.show();
        match res {
            Ok(handle) => {
                // Blocks until the notification is clicked or closed: one short-lived thread each.
                std::thread::spawn(move || {
                    handle.wait_for_action(|action| {
                        if action == "default" {
                            match &link2 {
                                Some(l) => {
                                    let s = app.state::<Arc<Shared>>();
                                    let v = serde_json::to_value(l).unwrap_or_default();
                                    window::open_link(&app, &s, &v);
                                }
                                None => window::show_main(&app),
                            }
                        }
                    });
                });
            }
            Err(e) => eprintln!("[desktop] notification: {e}"),
        }
        let _ = shared;
    }
    #[cfg(not(target_os = "linux"))]
    {
        // macOS notifications cannot report clicks here: clicking activates the app, so keep the
        // full link (including `ref`) briefly and expire it so unrelated later window activations
        // are never hijacked by an old notification.
        if let Some(ref l) = link {
            if let Ok(v) = serde_json::to_value(l) {
                if let Ok(mut p) = shared.pending_nav.lock() {
                    *p = Some(crate::state::PendingNav {
                        link: v,
                        expires_at: Some(std::time::Instant::now() + Duration::from_secs(15)),
                    });
                }
            }
        }
        if let Err(e) = n.show() {
            eprintln!("[desktop] notification: {e}");
        }
        let _ = app;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_backend_timestamps() {
        let t = time_from_rfc3339("2026-12-09T10:00:00Z").unwrap();
        let u = time_from_rfc3339("2026-12-09T18:00:00.123456+08:00").unwrap();
        assert_eq!(t, u);
        assert_eq!(
            t.duration_since(std::time::UNIX_EPOCH).unwrap().as_secs(),
            1_796_810_400
        );
    }

    #[test]
    fn buckets() {
        let a = |kind: &str, sev: &str| Activity {
            seq: 1,
            kind: kind.into(),
            severity: sev.into(),
            title: String::new(),
            detail: String::new(),
            at: String::new(),
            link: None,
        };
        assert_eq!(
            bucket(&a("schedule.reminder", "info"), ""),
            Some("reminders")
        );
        assert_eq!(bucket(&a("task.finished", "error"), ""), Some("errors"));
        assert_eq!(bucket(&a("plugin.notify", "info"), ""), Some("plugins"));
        assert_eq!(bucket(&a("notes.changed", "info"), ""), None);
    }
}
