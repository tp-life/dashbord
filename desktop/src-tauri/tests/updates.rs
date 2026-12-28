//! 使用真实 Tauri 更新器和一次性签名样本验证版本绑定。测试只在回环地址提供清单，绝不安装文件。
use std::io::{Read, Write};
use std::net::TcpListener;
use std::time::Duration;
use tauri::test::{mock_builder, mock_context, noop_assets};
use tauri_plugin_updater::UpdaterExt;

// 样本由 tauri signer sign --app-version 1.2.3 签发。只保留测试公钥和签名，私钥已销毁。
const PUBLIC: &str = "dW50cnVzdGVkIGNvbW1lbnQ6IG1pbmlzaWduIHB1YmxpYyBrZXk6IENDN0Q4NzA3NzhFMjk4OUEKUldTYW1PSjRCNGQ5ekdXcmxUb051Y1FrSkNVQ29xcFFjQXdPYlE5Zm0reC9yRndUTnVaVjhEL2MK";
const SIGNATURE: &str = "dW50cnVzdGVkIGNvbW1lbnQ6IHNpZ25hdHVyZSBmcm9tIHRhdXJpIHNlY3JldCBrZXkKUlVTYW1PSjRCNGQ5ekoyNkNKb09Da3k4eDAzVjRQYmJpa0VEeGJlVUxyU3lQT1gxVVBUYkoxRmgvNkNQR0xMZlJRVlZaSG4yUWMxK0hqS1YzV2JjY1E2VkF2TTRNVTIyQlFZPQp0cnVzdGVkIGNvbW1lbnQ6IHRpbWVzdGFtcDoxNzk4NDYzNzAwCWZpbGU6RGFzaGJvcmQuYXBwLnRhci5negl2ZXJzaW9uOjEuMi4zCmxZZURrU3VnYUpxeWtUVmxJNklIczkxSXAyTmw4UkZJOWFoeFp3aVBDOExxQm5peUZGYmpZQTNxdkRLK0VXZlBad0N3ZXZ3eWl1eG5TUnBaQUFKa0FnPT0K";
const CONTENT: &[u8] = b"Dashbord updater fixture";

/// 由模拟宿主加载实际更新策略。public 为公钥文本，body 为清单 JSON，target 为平台名。
/// 返回已选中的更新对象。插件配置、回环请求、版本或平台不匹配时返回错误。
fn select_update(
    public: &str,
    body: String,
    target: &str,
) -> Result<tauri_plugin_updater::Update, Box<dyn std::error::Error>> {
    let config: serde_json::Value = serde_json::from_str(include_str!("../tauri.conf.json"))?;
    let mut context = mock_context(noop_assets());
    let mut settings = config["plugins"]["updater"].clone();
    assert_eq!(settings["requireSignedVersion"], true);
    // 仅模拟宿主允许回环 HTTP，正式构建仍由生产配置和固定 HTTPS 地址控制。
    settings["dangerousInsecureTransportProtocol"] = true.into();
    context
        .config_mut()
        .plugins
        .0
        .insert("updater".into(), settings);
    let app = mock_builder()
        .plugin(tauri_plugin_updater::Builder::new().pubkey(public).build())
        .build(context)?;

    let server = TcpListener::bind("127.0.0.1:0")?;
    let endpoint = format!("http://{}/latest.json", server.local_addr()?);
    // 独立线程只响应一次，避免阻塞更新器的异步请求。读取设置超时，防止异常连接拖住测试。
    let task = std::thread::spawn(move || -> std::io::Result<()> {
        let (mut stream, _) = server.accept()?;
        stream.set_read_timeout(Some(Duration::from_secs(5)))?;
        let mut request = [0u8; 4096];
        let _ = stream.read(&mut request)?;
        write!(stream, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}", body.len(), body)
    });
    let updater = app
        .updater_builder()
        .no_proxy()
        .target(target)
        .timeout(Duration::from_secs(5))
        .endpoints(vec![endpoint.parse()?])?
        .build()?;
    let update = tauri::async_runtime::block_on(updater.check())?.ok_or("未找到测试版本")?;
    task.join().expect("清单线程退出异常")?;
    Ok(update)
}

/// 使用固定样本验证成功、内容变化和版本不符三条路径。无参数，失败时断言或返回插件错误。
#[test]
fn verify_desktop_update() -> Result<(), Box<dyn std::error::Error>> {
    let body = serde_json::json!({
        "version": "1.2.3",
        "platforms": {"darwin-aarch64": {"signature":SIGNATURE,"url":"https://example.invalid/Dashbord.app.tar.gz"}}
    }).to_string();
    let mut update = select_update(PUBLIC, body, "darwin-aarch64")?;
    update.verify(CONTENT)?;
    assert!(update.verify(b"changed").is_err());
    update.version = "1.2.4".to_owned();
    assert!(matches!(
        update.verify(CONTENT),
        Err(tauri_plugin_updater::Error::SignedVersionMismatch { .. })
    ));
    Ok(())
}

/// 在发布任务中用编译公钥验证当前平台每个待上传包。无参数，未指定清单时由常规测试跳过。
/// 缺少公钥、产物、目标或签名不符时返回错误，禁止生成错误的公开更新清单。
#[test]
#[ignore = "发布任务显式提供本机构建的清单和公钥"]
fn verify_release_files() -> Result<(), Box<dyn std::error::Error>> {
    let path = std::path::PathBuf::from(std::env::var("DASHBORD_UPDATE_MANIFEST")?);
    let key = option_env!("DASHBORD_UPDATER_PUBKEY").ok_or("缺少更新公钥")?;
    let body = std::fs::read_to_string(&path)?;
    let manifest: serde_json::Value = serde_json::from_str(&body)?;
    let targets = manifest["platforms"].as_object().ok_or("缺少平台")?;
    assert!(!targets.is_empty());
    for target in targets.keys() {
        let update = select_update(key.trim(), body.clone(), target)?;
        let filename = update
            .download_url
            .path_segments()
            .and_then(|mut it| it.next_back())
            .ok_or("缺少文件名")?;
        let artifact = path.with_file_name(filename);
        update.verify(&std::fs::read(artifact)?)?;
    }
    Ok(())
}
