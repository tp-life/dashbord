fn main() {
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "splash_status",
            "splash_retry",
            "splash_open_log",
            "desktop_get_info",
            "desktop_bridge_ready",
            "desktop_read_drop",
            "desktop_pick_path",
            "desktop_open_external",
            "desktop_open_proxyd_console",
            "desktop_open_log",
            "desktop_get_settings",
            "desktop_save_settings",
            "desktop_set_auth_token",
            "desktop_takeover",
            "desktop_keychain_status",
            "desktop_keychain_migrate",
            "desktop_keychain_revert",
        ]),
    ))
    .expect("tauri build script");
}
