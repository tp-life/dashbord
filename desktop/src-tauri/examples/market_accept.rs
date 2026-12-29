//! 独立原生窗口验收。仅运行托盘和空白窗口，不启动个人实例、网络服务、快捷键或自动更新。
/// 无参数，启动隔离的 macOS 验收进程，成功返回空值，初始化或原生属性断言失败时退出非零。
#[cfg(all(target_os = "macos", debug_assertions))]
fn main() {
    let mut context = dashbord_desktop_lib::desktop_context();
    context.config_mut().app.windows.clear();
    context.config_mut().identifier = "local.market.acceptance".into();
    tauri::Builder::default()
        .plugin(tauri_plugin_autostart::init(
            tauri_plugin_autostart::MacosLauncher::LaunchAgent,
            None,
        ))
        .setup(dashbord_desktop_lib::verify_market_window)
        .run(context)
        .expect("原生行情窗口验收失败");
}

/// 无参数，在不支持原生检查的构建上明确报告跳过，避免把交叉编译视为通过。
#[cfg(not(all(target_os = "macos", debug_assertions)))]
fn main() {
    eprintln!("仅限 macOS 调试构建");
}
