//! 桌面端版本检查与签名更新，遵循本机更新检查偏好。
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

/// 构建时嵌入的发布公钥。未配置时沿用手动下载，不允许从网络动态指定信任根。
pub const PUBLIC_KEY: Option<&str> = option_env!("DASHBORD_UPDATER_PUBKEY");

/// 用户在托盘选择更新后请求确认。app 为桌面句柄，version 为已提示版本；无返回值，错误通过原生对话框报告。
pub fn install(app: AppHandle, version: String) {
    use std::sync::atomic::{AtomicBool, Ordering};
    use tauri_plugin_dialog::{DialogExt, MessageDialogButtons};
    use tauri_plugin_updater::UpdaterExt;
    static RUNNING: AtomicBool = AtomicBool::new(false);
    if RUNNING.swap(true, Ordering::SeqCst) {
        return;
    }
    // 阻塞式确认不能占用界面线程，取消时也要释放更新互斥标记。
    std::thread::spawn(move || {
        let approved = app
            .dialog()
            .message(format!(
                "下载并验证 Dashbord v{version}？安装前请先保存正在编辑的内容。"
            ))
            .buttons(MessageDialogButtons::OkCancel)
            .blocking_show();
        if approved {
            let result: Result<(), String> = tauri::async_runtime::block_on(async {
                let endpoint = tauri::Url::parse(
                    "https://github.com/tp-life/dashbord/releases/latest/download/latest.json",
                )
                .map_err(|e| e.to_string())?;
                let updater = app
                    .updater_builder()
                    .endpoints(vec![endpoint])
                    .map_err(|e| e.to_string())?
                    .timeout(Duration::from_secs(120))
                    .build()
                    .map_err(|e| e.to_string())?;
                let update = updater
                    .check()
                    .await
                    .map_err(|e| e.to_string())?
                    .ok_or("当前平台没有可安装的更新")?;
                // 列表和安装之间可能发布了新版本，只安装用户刚才确认的版本。
                if update.version != version {
                    return Err("发布版本已变化，请重新检查更新".into());
                }
                update
                    .download_and_install(|_, _| {}, || {})
                    .await
                    .map_err(|e| e.to_string())
            });
            let message = match result {
                Ok(()) => "更新已安装，请在保存工作后重新启动 Dashbord。".to_string(),
                Err(e) => format!("更新未完成：{e}"),
            };
            app.dialog().message(message).show(|_| {});
        }
        RUNNING.store(false, Ordering::SeqCst);
    });
}
