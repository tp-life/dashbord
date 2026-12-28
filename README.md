<p align="center"><img src="docs/assets/logo.svg" alt="Dashbord" height="64"></p>

# Dashbord 个人工作台

Dashbord 把笔记、日程、阅读、研发与运维放进一个本机工作台。你可以从浏览器剪藏一篇文章，在每日笔记里记录想法，把待办关联到项目，再从项目页查看代码、服务与部署。Web 界面随 Go 程序打包，也可以使用桌面应用或将面板部署到自己的服务器。

## 运行

已下载对应平台二进制时，运行 `./dashbord`，打开 [本机工作台](http://127.0.0.1:9527)。从源码构建需要 Go 1.26、Node.js 22 或更新版本、pnpm 12 和 Make。

```bash
make build
./bin/dashbord
```

初次使用可在设置中启用所需模块。macOS 使用 `make install-launchd` 注册后台服务，使用 `make uninstall-launchd` 取消。桌面应用的依赖、打包和排错见[桌面指南](desktop/README.md)。面向其他设备开放前，请阅读[服务器部署指南](docs/server-deploy.md)。

## 从一条记录开始

| 你想做的事 | 入口 |
| --- | --- |
| 留下想法 | 按 ⌘K 或 Ctrl+K 搜索「快速捕手」，选择闪记、待办或收藏。闪记按采集日期写入每日笔记。收藏需先启用对应模块。 |
| 用手机速记 | 将工作台安装为 PWA，使用「快速捕手」快捷方式或打开 `/?capture=1`。支持语音识别的浏览器可先转写，再确认保存。语音可能由浏览器联网处理。 |
| 阅读与整理 | 从收藏设置下载浏览器扩展，配置面板地址与专用令牌。剪藏、摘抄和划线可以在伴读侧栏重新找到。阅读、书架与练习模块承接后续学习。 |
| 查找资料 | 用命令面板搜索多个模块，按模块或标签缩小结果。打开实体详情查看显式引用与关联。 |
| 研发与运维 | 从 GitHub 星标导入源码研读，在打开的源文件中提取静态路由。项目页管理本机服务、主机、产物和部署。详见[运维与工具接入](docs/operations.md)。 |
| 扩展工作台 | 进入「扩展中心 → 前端插件 → 官方精选」下载活动轨迹或番茄专注，预览权限后安装。开发者可查阅[插件指南](docs/plugins.md)与[连接器协议](docs/connectors.md)。 |

## 数据、同步与隐私

- 默认监听 `127.0.0.1:9527`。可用 `DASHBORD_ADDR` 和 `DASHBORD_DATA_DIR` 更改地址及数据目录。服务器模式使用 `DASHBORD_PROFILE=server`，默认限制本机执行。反向代理需配置可信代理和 `DASHBORD_ALLOWED_HOSTS`。
- 默认目录为 `~/.dashbord`。主库为 `dashbord.db`，可再生缓存使用 `cache.db`。文件模式下妥善保管 `master.key`，桌面端也支持系统钥匙串。部署产物在 `artifacts/<project_id>/`，受托管进程的日志及 PID 文件分别位于 `local/logs/` 和 `local/run/`。
- 在「同步与备份」选择业务模块和凭据策略。恢复前核对附件、密钥与目标设备上的本机路径。备份应包含所需的业务数据和附件，单独复制主库无法覆盖全部文件。
- Web 待发队列存于当前站点的 IndexedDB，扩展剪藏暂存于浏览器本机存储。清除站点数据或移除扩展可能丢失待发记录。服务端确认后，记录随相应业务模块参与同步与备份。
- 需要模型或语音服务的功能使用已配置的服务。连接外部模型前请检查发送内容和服务商设置。MCP 接入使用单独的令牌与本机开关。

## 开发和验证

分别在两个终端运行 `make dev-api` 和 `make dev-web`，访问 [开发页面](http://localhost:5173)。路线图和各专项边界见 [v4 功能规划](docs/plans/v4-feature-roadmap.md)。

```bash
go test ./...
node --experimental-strip-types --test web/tests/capture.test.mjs
make build
make test-desktop
```

桌面测试需要 Rust 工具链和相应平台的后端程序，可先执行 `make desktop-backend`。发布构建和标签操作见 [Makefile](Makefile) 与[发布工作流](.github/workflows/release.yml)。`make release VERSION=v1.2.3` 在 `dist/` 生成 macOS、Linux 的 amd64 和 arm64 压缩包与校验清单。
