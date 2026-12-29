# Dashbord 本地听书 · NeuTTS Mini 1

## 首次启用

在「面板设置 → AI 模型 → 朗读声音 → 本机 NeuTTS」中选择安装方式。首次部署默认不开启，也不会在后台下载模型。Dashbord 在运行宿主程序的机器上管理原生库和独立推理进程，无需另装 Python 或部署语音服务。

1. **在线下载**。先在 [Hugging Face 模型页](https://huggingface.co/neuphonic/neutts-mini-1)接受许可，用有读取权限的账号令牌点击「下载并启用」。也可使用宿主已有的 Hugging Face 凭据。面板提交的令牌只用于本次操作，不随设置保存。
2. **复用缓存**。宿主检测到完整权重后可选「一键导入并启用」。仍需联网从 PyPI 获取原生运行库。缓存与离线导入均须匹配固定提交 `0d00c58515ae2063ef41a9781a64005a0bab6ed0` 的内置摘要。
3. **完全离线**。在宿主机器准备好权重目录和可信的本机平台 `neutts 2.0.1` 安装包或解压目录。权重目录必须包含 `config.json` 和两份 GGUF 文件。运行库目录须包含动态库、`neutts-data`、`voices`。本地运行库会以宿主权限执行，仅导入可信来源。首次导入不填运行库路径时会联网下载。
4. **验证**。等待固定短句通过试读后，在面板选择音色并试听。进入书籍或文章点击「听书」。若当前浏览器之前选过其他声音，可在声音菜单切换到「本地 AI」。

## 使用与维护

- 当宿主采用服务器限制模式时，本地安装、启停、配置、试听和正文合成均受 `CapLocalInstall` 限制。`DASHBORD_ALLOW_EXEC` 影响宿主的执行权限，启用前需评估该机器允许执行的其他功能。
- 启用按需启动时，手动停止或空闲释放后，下次朗读可再次加载。若需持续停用，请关闭「启用为本机听书引擎」。本机合成失败会暂停在当前句，选择联网声音需要用户确认。
- 检查更新后可分别更新运行库和权重。在线新权重需要对应提交提供可用的 `SHA256SUMS`。下载和试读在新目录中完成，必须通过版本检查、试读及配置写入才会替换旧版。请为两套文件预留磁盘空间。
- 默认音色通过 `preferences` 的 `neutts_voice` 同步和备份。安装文件、设备路径、启停策略、日志、进程及可再生音频缓存属于本机，换机后需重新安装。卸载保留音色和书籍数据。
- 运行 `go test -race -count=1 ./internal/localmodels` 验证版本切换与进程状态。设置 `DASHBORD_NEUTTS_TEST_RUNTIME` 指向原生运行库目录并准备好模型缓存，可同时运行真实朗读测试。播放器回归用 `node --test modules/rss/web/tests/narrator.test.mjs`。

---

## 早期调研记录

以下是接入前的实验数据和桥接方案，保留用于对照。实际部署、音频格式、回退和同步行为以上文及当前实现为准。

2026-12-29。**建议先作为普通话听书的可选本地引擎，保留现有声音选择。** M1 Pro 的 CPU 已有充足的合成速度，现有 AI 接口也能接通。影响长听的主要问题是多音字、过长片段截断，以及预取与首句抢占同一个模型。当时的调研未更改 Dashbord 的服务、偏好或书库。

## 本机实测

环境为 Apple M1 Pro、Python 3.12、`neutts==2.0.1`，模型版本 [0d00c58](https://huggingface.co/neuphonic/neutts-mini-1/tree/0d00c58515ae2063ef41a9781a64005a0bab6ed0)。使用 CPU、默认线程数、固定种子 0，关闭匿名统计。权重下载后设 `HF_HUB_OFFLINE=1`。模型已预热。样本均为原创文本，没有使用书库内容。

| 测量范围 | 结果 | 解读 |
| --- | --- | --- |
| 三个音色分别朗读相同的五段中文，每段 40–49 字符，串行共 15 次 | 首个 PCM 块中位数 35.86 ms，整段合成中位数 332 ms，音频时长中位数 7.34 s，逐段实时系数中位数 0.0452 | 使用 `infer_stream_with_words`，未计 MP3 编码、网络和播放。单用户 2 倍速的合成吞吐有余量 |
| 项目锁定的 Workbench v0.6.0 的实际 Go 处理器，内存设置，回环 HTTP 调用 Python 服务，`mei` 逐段合成 | 5 次未命中缓存的请求均返回 200，MP3 可解码，262–400 ms，中位数 360 ms。复读第一段命中缓存且字节相同 | 含推理、MP3 编码和内核转发。未计阅读器抽取、浏览器网络、解码、扬声器起播 |
| 同时向单实例服务提交四段，模拟当前段和三段预取 | 一次测试按提交顺序分别耗时 821、349、1204、1673 ms | 第二段比第一段先返回。首句应优先派发，播放开始后再填充队列 |
| 两个 140 字符的边界样本，`mei` | 普通叙述 27.28 s，无截断告警。含订单号和日期的压力样本 29.56 s 就触发截断告警。服务内部拆短并拼接后得到 30.44 s 的 MP3 | 不能只凭字符数或音频是否满 30 s 判断完整性。拆短后未逐字听审 |

**发音证据。** 模型返回的拼音时间戳中，“重庆的银行行长”“音乐会”和“长江”在测试语境下标注正确，日期与小数也有展开。但三个音色均将“一行字”的“行”标成 `xing2`，将“得花不少时间”的“得”标成 `de2`，应分别为 `hang2`、`dei3`。换音色没有解决这两处问题。PDF、AI、API 在中文模式下转成近似拼音，技术书应重点试听。以上依据模型标注和音频文件检测，未做人工听审或整章盲测。

本机实验目录为 `.omx/audits/books-neutts-mini-1/`，由 Git 忽略。样音 `mei.mp3`、`wei.mp3`、`hao.mp3` 都按叙述、对白、多音字、日期与价格、中英混排的顺序合成，段间补 420 ms。原文见 `texts.json`，测量脚本和原始记录见 `evaluate.py`、`result.log`、`check.go`、`checked.log`。数据仅代表本机这组短样本。

## 复用现有听书接口

1. [阅读器](../../modules/rss/web/src/books/BookReader.tsx#L531)从 EPUB、PDF 取得可朗读文本和位置。[分句器](../../modules/rss/web/src/listen/text.ts#L91)中文目标 48、上限 140 字符。[播放控制器](../../modules/rss/web/src/listen/narrator.ts#L150)将 `{"text":"…"}` 发给宿主 `POST /api/ai/speech`。文章和书籍共用这套配置，设置后两者都会受影响。
2. [宿主](../../cmd/dashbord/host.go)装配 [Workbench v0.6.0](../../go.mod#L71)。其 `ai/tts.go` 的 `speakOpenAI` 在配置地址后追加 `/audio/speech`，发送 `model`、`input`、`voice`、`response_format="mp3"` 和可选的 `instructions`。实验服务将 `input` 送入常驻模型，显式指定 `language="zh"`、`speaker=voice`，编码为 MP3 后返回 `200 audio/mpeg`。单填 Hugging Face 模型名无法启动推理。
3. 内核 `postTTS` 会读完整个响应，前端也会等待 `res.blob()`。因此当前首播要看整段耗时。已有 [预取三段、倍速和请求失败后切浏览器语音](../../modules/rss/web/src/listen/narrator.ts#L523) 可复用。若后续需要真正的流式首播，需同时调整内核转发、浏览器音频缓冲和取消机制。严格离线时还应限制[浏览器声音](../../modules/rss/web/src/listen/narrator.ts#L97)回退到本地音色，当前也可能选中在线声音。

### 旧版桥接实验步骤（当前托管方案无需执行）

本次留下了仅适合单机验证的 `bridge.py`，服务已停止。权重在本机 Hugging Face 缓存中。以下命令从仓库根目录运行，需已安装 `uv`。首次在其他机器上使用需另取脚本并先按下方说明获取模型。

```sh
export LOCAL_TTS_KEY="$(openssl rand -hex 24)"
printf '%s' "$LOCAL_TTS_KEY" | pbcopy
uv run --no-project --python 3.12 --with neutts==2.0.1 --with soundfile==0.14.0 python .omx/audits/books-neutts-mini-1/bridge.py
```

以上 macOS 命令将随机的朗读专用密钥复制到剪贴板。启动后在「面板设置 → AI 模型 → 朗读声音 → 云端与自定义」填入下表。**试用会保存全局朗读配置**，建议先记录原配置并确认能恢复旧密钥。若只想比较声音，直接播放样音即可。

| 字段 | 试用值 |
| --- | --- |
| 接口地址 | `http://127.0.0.1:8877/v1`，指 Dashbord 后端所在机器。容器或远端部署需另配可达的受保护地址 |
| 模型 | `neuphonic/neutts-mini-1` |
| 声音 | `mei`、`wei`、`hao` 任选一个，先试听 `mei` |
| 朗读 API Key | 粘贴刚生成的专用密钥。内核 `ai/settings.go` 的 `TTSKey()` 在未配置专用密钥时会复用主模型密钥。不要填 Hugging Face 令牌 |
| 语气指令 | 留空。此验证服务只按普通话朗读，不执行语气提示 |

保存试听后从听书栏选择「真人感」即可调用本地服务。退出时按 Ctrl+C，恢复原朗读配置。命令每次都会生成新的密钥。实验脚本只绑定回环地址，错误密钥实测返回 401，空正文返回 400。它没有服务托管、排队取消和多用户隔离，不适合直接对外部署。

### 正式接入前的处理

- **防漏读。** 验证服务对超过 72 字符的片段优先按标点拆短，拦截 SDK 截断告警后再拆分，最后拼回一段交给原播放器，保留原文锚点。72 是本次试验值。正式实现还应处理生成前拒绝的超长输入，保护日期、价格、英文词和数字边界，拆分失败应显式报错，避免缓存残段。多音词纠错只修改送读文本，不修改正文和定位。
- **首句与跳读。** 先合成当前段，起播后再预取。跳段时取消排队任务，限制旧请求占用。服务应保留一个常驻实例，使用 [SDK 的串行与流式取消语义](https://github.com/neuphonic/neutts/blob/main/neutts/neutts_mini.py)。独立英文段可由服务判别后改为 `en` 并选择英语音色，当前宿主没有传入语言。
- **模块边界。** 语音合成放在宿主 AI 基础设施或独立进程，书库继续负责书籍、进度和批注。无需引入任何业务模块依赖。已有 [AI 设置直接导入 RSS 播放器做试听](../../web/src/modules/ai/AISettingsForm.tsx#L6) 属于存量耦合，后续应由设置页通过宿主公开能力获取试听能力。
- **同步与备份。** 沿用 `preferences` 既有 `ai` 实体，地址、模型和音色会同步，专用密钥受 [IncludeCredentials 门控](../../internal/syncer/adapters/asr_study_sync_test.go#L173)。同步到另一台机器后，回环地址指向另一台机器自身，若没有同端口服务会失败。正式方案可增加本机服务地址覆盖。权重、可再生音频缓存和进程状态明确排除同步与备份，书籍和进度继续由 `books` 管理，无新表。已通过 `TestSpeakOpenAICompatible` 和 `TestPreferencesSync_TTSKeyGated`。
- **是否默认启用。** 先以相同文本对照现用声音，包含至少一段 20 分钟连续叙述、多人对话和技术类 PDF。记录点击到实际发声、1× 和 2× 断流、错音与漏句，检查跨章、跳段、后台返回和服务中断。建议以无漏句、无持续卡顿且听者偏好明确作为切换默认值的条件。

## 官方效果与性能数据

- [Hugging Face 模型卡](https://huggingface.co/neuphonic/neutts-mini-1)确认同一模型支持中、英、法、德、西、葡、意、韩、日九种语言。[官方音色表](https://github.com/neuphonic/neutts/blob/main/neutts/voices/VOICES.md)列出 22 个音色，普通话有男声 `wei`、`hao` 和女声 `mei`，无需克隆。可在[官方演示](https://huggingface.co/spaces/neuphonic/neutts-mini-1)用公开文本初听。
- [Neuphonic 公布的 2026 年 12 月分语种成绩](https://www.neuphonic.com/models/neutts-mini-1)引自 [Hugging Face Open TTS 榜单](https://huggingface.co/spaces/hf-audio/open_tts_leaderboard)。中文字符错误率（CER，越低越好）为固定音色 **1.69%**、克隆音色 **2.18%**。九语平均排名不能代表中文排名。CER 衡量转写与原文的差异，无法评价停连、对白表现或长听疲劳。建议用同一章连续盲听三种音色，检查多音字、人名、数字、中英混排、漏读和段间音色漂移。
- [模型卡的性能测试](https://huggingface.co/neuphonic/neutts-mini-1#performance)在 43 台 Android 手机上各测 5 个英文短句，首次听到语音的耗时中位数为 47 ms，实时系数为 0.095（合成耗时除以音频时长），峰值内存为 206 MB。测试使用早期约 16M 参数解码器。[发布文章](https://www.neuphonic.com/blog/introducing-neutts-mini-1)中的 81 MB 也对应早期配置。按[发布版权重清单](https://huggingface.co/neuphonic/neutts-mini-1#files)，37M 主干与 10.7M 解码器的 Q8 GGUF 共 **78.6 MB**，另计运行库、音色和可选加速包。

## 可用接口与长文限制

- [官方 SDK](https://github.com/neuphonic/neutts#quick-start)支持 Python 3.10+，安装 `neutts` 后常驻一个 `NeuTTSMini()`，调用 `tts.infer_stream(text, language="zh", speaker="mei")` 得到 24 kHz 单声道 float32 音频块。`infer()` 返回整段音频。`infer_stream_with_words()` 另带时间戳，中文返回带声调数字的拼音，数字也会展开。建议先按句高亮，逐字高亮需要原文映射。
- [运行时 FAQ](https://github.com/neuphonic/neutts#faq)规定**每次最多合成 30 秒音频**。明显过长会被拒绝，达到上限会告警并截断。应按句切分、预合成下一句，超限时拆短重试，避免跳过句尾。[C 接口](https://github.com/neuphonic/neutts/blob/main/runtime/include/neutts.h)中同一模型串行执行，`neutts_synthesize_stream` 回调返回 0 可中止，保留输出对象可用 `neutts_audio_cut_short` 检查截断。
- [官方平台清单](https://github.com/neuphonic/neutts)还提供 CLI、Swift 和 Android 集成。CPU 即可运行，无需 PyTorch 或 GPU。Intel/AMD 需 AVX2，Python 版支持 Apple Silicon macOS 13+、Linux x86-64/ARM64 和 64 位 Windows。Hugging Face 模型页未列出已部署的推理服务，若需要 HTTP 接口，应自行封装本地运行时。

## 下载、离线与分发

- [首次下载](https://huggingface.co/neuphonic/neutts-mini-1#get-access)需本人在 Hugging Face 接受条款、同意分享账户信息，再通过 `hf auth login` 或只读 `HF_TOKEN` 认证。不要把令牌打包进客户端。文件就绪后可指定本地目录或设 `HF_HUB_OFFLINE=1` 跳过更新检查，另设 `NEUTTS_TELEMETRY=0` 关闭[匿名使用统计](https://github.com/neuphonic/neutts#faq)。
- [代码和 Mini 1 权重](https://github.com/neuphonic/neutts#licence)适用 [NeuTTS Open License 1.1 第 1、4、5 条](https://github.com/neuphonic/neutts/blob/main/LICENSE)。商用限制覆盖作品、衍生物及生成音频，年营收门槛为 **100 万美元**，需考虑受共同控制的实体。超过门槛的商用须另获授权，恰好达到门槛时建议向厂商确认。再分发需附许可、标明修改并保留适用声明及署名。
- [第三方声明](https://github.com/neuphonic/neutts/blob/main/THIRD_PARTY_NOTICES.md)和[音色来源](https://github.com/neuphonic/neutts/blob/main/neutts/voices/VOICES.md)需分别核对。中文音色源自 FLEURS（CC BY 4.0），对应转录来自 FLORES（CC BY-SA 4.0）。可选声音编码器为 Apache 2.0，日语词典为 BSD 3-Clause。若开放[声音克隆](https://huggingface.co/neuphonic/neutts-mini-1#clone-a-voice)，须获得说话人许可，官方建议使用 5–8 秒清晰录音并附准确转录。
