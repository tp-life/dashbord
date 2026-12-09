//! New-version hint (docs/plans/desktop-app.md §9.2). Phase one has no signed auto-update: the shell
//! compares its version with the latest GitHub release and points the user at the release page.
//! Turned off in 「设置 › 桌面端」 (check_updates).

use std::sync::Arc;
use std::time::Duration;

use serde::Deserialize;
use tauri::{AppHandle, Manager};

use crate::config;
use crate::state::{Shared, UpdateInfo};

const LATEST: &str = "https://api.github.com/repos/tp-life/dashbord/releases/latest";

#[derive(Deserialize)]
struct Release {
    tag_name: String,
    html_url: String,
    #[serde(default)]
    draft: bool,
    #[serde(default)]
    prerelease: bool,
}

pub fn spawn(app: AppHandle) {
    std::thread::spawn(move || {
        std::thread::sleep(Duration::from_secs(30));
        loop {
            if config::load().settings.check_updates {
                check(&app);
            }
            std::thread::sleep(Duration::from_secs(24 * 3600));
        }
    });
}

fn check(app: &AppHandle) {
    let current = app.package_info().version.to_string();
    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(15))
        .build();
    let rel: Release = match agent
        .get(LATEST)
        .set("User-Agent", "dashbord-desktop")
        .set("Accept", "application/vnd.github+json")
        .call()
        .ok()
        .and_then(|r| r.into_json().ok())
    {
        Some(r) => r,
        None => return,
    };
    if rel.draft || rel.prerelease || !newer(&rel.tag_name, &current) {
        return;
    }
    let shared = app.state::<Arc<Shared>>();
    if let Ok(mut u) = shared.update.lock() {
        *u = Some(UpdateInfo {
            version: rel.tag_name.trim_start_matches('v').to_string(),
            url: rel.html_url,
        });
    }
    crate::refresh_tray(app);
}

fn parse(v: &str) -> Option<(u64, u64, u64)> {
    let v = v.trim().trim_start_matches('v');
    let core = v.split(['-', '+']).next()?;
    let mut it = core.split('.').map(|p| p.parse::<u64>().ok());
    Some((
        it.next()??,
        it.next().flatten().unwrap_or(0),
        it.next().flatten().unwrap_or(0),
    ))
}

/// Whether `latest` is a higher release than `current` (pre-release suffixes are ignored).
pub fn newer(latest: &str, current: &str) -> bool {
    match (parse(latest), parse(current)) {
        (Some(l), Some(c)) => l > c,
        _ => false,
    }
}

#[cfg(test)]
mod tests {
    use super::newer;

    #[test]
    fn compares_versions() {
        assert!(newer("v1.2.0", "1.1.9"));
        assert!(newer("v2.0.0", "1.10.3"));
        assert!(!newer("v1.2.0", "1.2.0"));
        assert!(!newer("v1.1.0", "1.2.0"));
        assert!(!newer("garbage", "1.0.0"));
    }
}
