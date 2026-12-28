//! 托管后端的本机崩溃恢复。进程及重试计数属于运行态，不同步、也不写入备份。
use crate::{start_backend, state::Shared};
use std::{
    sync::{atomic::Ordering, Arc},
    time::{Duration, Instant},
};
use tauri::{AppHandle, Manager};
use tauri_plugin_dialog::DialogExt;

/// 根据最近一分钟内的崩溃次数 failures 计算退避时间。返回可选时长，超过三次则停止自动拉起，无错误。
fn delay(failures: usize) -> Option<Duration> {
    [1, 2, 4]
        .get(failures.checked_sub(1)?)
        .copied()
        .map(Duration::from_secs)
}

/// 启动守护线程。app 为桌面宿主，方法无返回值。查询进程失败时跳过本轮，启动失败由既有启动流程提示。
pub fn spawn(app: AppHandle) {
    std::thread::spawn(move || {
        let shared = app.state::<Arc<Shared>>().inner().clone();
        let mut crashes = Vec::<Instant>::new();
        while !shared.is_quitting() {
            std::thread::sleep(Duration::from_secs(2));
            // 接管服务、密钥迁移和主动退出都有自己的生命周期，不能与它们竞争子进程。
            if shared.is_quitting()
                || shared.starting.load(Ordering::SeqCst)
                || shared.busy.load(Ordering::SeqCst)
            {
                continue;
            }
            if !shared.take_crashed_backend() {
                continue;
            }
            crate::refresh_tray(&app);
            crashes.retain(|t| t.elapsed() < Duration::from_secs(60));
            crashes.push(Instant::now());
            let Some(wait) = delay(crashes.len()) else {
                app.dialog()
                    .message(
                        "托管后端在一分钟内连续退出，已暂停自动重启。请检查后端日志后重启桌面端。",
                    )
                    .show(|_| {});
                continue;
            };
            // 不持有后端锁等待。期间若已人工恢复或正在退出，则取消这次重启。
            std::thread::sleep(wait);
            if !shared.is_quitting()
                && !shared.busy.load(Ordering::SeqCst)
                && shared.mode().is_none()
            {
                start_backend(app.clone());
            }
        }
    });
}

#[cfg(test)]
mod tests {
    /// 验证重试上限与退避间隔。无参数和返回值，策略不符时断言失败。
    #[test]
    fn bounded_restarts() {
        assert_eq!(super::delay(1), Some(super::Duration::from_secs(1)));
        assert_eq!(super::delay(3), Some(super::Duration::from_secs(4)));
        assert_eq!(super::delay(4), None);
    }
}
