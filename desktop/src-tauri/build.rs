fn main() {
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "splash_status",
            "splash_retry",
            "splash_open_log",
        ]),
    ))
    .expect("tauri build script");
}
