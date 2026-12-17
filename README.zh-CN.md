<img src="assets/icon.svg" width="64" height="64" alt="">

# goodlna

[English](README.md) | 中文

在 Windows 上运行的轻量 DLNA/UPnP 工具，无运行时依赖：

- **投屏接收**：手机上的视频 App、相册点"投屏"，选这台电脑，就用 mpv 在电脑上播放。
- **媒体服务器**：指定几个文件夹，局域网里的电视、手机、VLC、Kodi 就能浏览和播放。不建库、不转码。

界面支持中文和英文，默认跟随 Windows 显示语言；可以在设置页“其他 → 界面语言”里切换，或在配置文件里写 `language = \"en\"`。

有两个程序：

| 程序 | 用途 |
|---|---|
| `goodlna.exe` | 托盘版。常驻任务栏通知区域，设置在浏览器里打开，适合日常使用 |
| `goodlna-cli.exe` | 命令行版。参数或配置文件启动，另有 `discover`、`cast` 等调试工具。只在便携版 zip 里，商店版只有托盘版 |

## 托盘版

双击 `goodlna.exe`：

- 任务栏通知区域出现 goodlna 图标。**左键**打开设置页，**右键**是菜单：打开设置、媒体库共享、投屏接收、开机时启动、退出。
- 第一次运行会自动打开设置页，并默认开启投屏接收。在设置页里添加共享文件夹、改名字、调音量、看运行日志。
- 再次双击 `goodlna.exe` 不会启动第二份，而是打开已有的设置页。

设置页只监听 `127.0.0.1` 的随机端口，访问需要托盘每次启动时生成的令牌，局域网里的其他设备和其他网页都打不开它。

| 文件 | 位置 |
|---|---|
| 配置 | `%APPDATA%\goodlna\goodlna.toml` |
| 设备 UUID / BOOTID | `%APPDATA%\goodlna\state.json` |
| 日志 | `%LOCALAPPDATA%\goodlna\goodlna.log`（超过 5 MB 时轮换） |

托盘版找不到 mpv 时只关闭投屏接收并在设置页提示，媒体库照常运行。

## 手机投屏到电脑

安卓手机有三种投屏，走的是不同的技术：

| 手机上的操作 | 技术 | 怎么接收 |
|---|---|---|
| 视频 App 里的"投屏 / TV"按钮（B 站、腾讯视频、爱奇艺等） | DLNA 推送 | goodlna 投屏接收 |
| 相册、文件管理器里的视频点"投屏" | 多数是 DLNA 推送 | goodlna 投屏接收 |
| 华为/荣耀手机的"无线投屏"（整个屏幕镜像） | 华为 Cast+ | goodlna 屏幕镜像（实验性，见下文） |
| 其他手机的整个屏幕镜像（"无线投屏 / 多屏互动"） | Miracast | Windows 自带"投影到此电脑"，或 scrcpy（见下文） |

### 开启投屏接收

1. 下载 mpv（Windows 版，如 shinchiro 的构建，需要 0.38 或更新），把 `mpv.exe` 放在 `goodlna.exe` 同目录或同目录的 `mpv\` 子目录，或加入 PATH，或在设置页里填 mpv 路径。
2. 在设置页（或托盘菜单）开启"投屏接收"。命令行版用 `-renderer` 或配置文件里的 `[renderer] enabled = true`。
3. **在桌面上启动 goodlna**：双击、托盘菜单里的"开机时启动"，或"只在用户登录时运行"的计划任务。
   不要通过 SSH、Windows 服务、或"不管用户是否登录都运行"的计划任务启动：这些都运行在会话 0，mpv 窗口不会出现在桌面上。goodlna 检测到这种情况会给出警告。
4. 手机和电脑连同一个局域网，在手机的投屏列表里选设置的名字。

播放时可以直接在 mpv 窗口里操作（空格暂停、方向键快进、滚轮音量），手机上的状态会跟着变。关掉 mpv 窗口等于停止投屏。

已知限制：
- 视频 App 的投屏能否投到通用 DLNA 接收端，取决于 App 本身。部分 App 只认自家电视端或"乐播"等私有协议，部分 VIP 内容会限制投屏。
- iPhone 用的是 AirPlay，goodlna 不支持。

### 屏幕镜像

**华为/荣耀手机（实验性）**：goodlna 可以直接接收华为 Cast+ 的屏幕镜像，画面和声音都用 mpv 播放。

1. 开启投屏接收后，在设置页"投屏接收"里打开"接收华为/荣耀手机的屏幕镜像（实验性）"。配置文件里是 `[renderer] mirror = true`。
2. 在手机上下拉控制中心，点"无线投屏"，选设置的名字。
3. 连接时电脑上会弹出一个配对码，在手机上输入即可。
4. 手机切到横屏或"电脑模式"时，画面会跟着变成横屏。关掉 mpv 窗口或在手机上断开都会结束镜像。

"屏幕镜像缓冲"（默认 400 毫秒，可调 0–2000）用来吸收 Wi-Fi 的偶发抖动：调大更流畅，延迟也更大；网络很好时可以调小。会用到 UDP 5684、TCP 62110 和若干 UDP 媒体端口，防火墙询问时请选"允许"。

其他手机可以用：

- **Windows "投影到此电脑"**：设置 → 系统 → 可选功能，添加"无线显示器"；然后在 设置 → 系统 → 投影到此电脑 里开启。需要电脑有支持 Miracast 的 Wi-Fi 网卡。
- **scrcpy**（开源）：通过 USB 或无线调试镜像安卓屏幕，延迟很低，Android 11 以上还能传声音。需要在手机上开启 USB 调试/无线调试。

## 命令行版

```powershell
goodlna-cli.exe -dir D:\Videos -dir E:\Music   # 共享目录
goodlna-cli.exe -renderer                      # 只开投屏接收
goodlna-cli.exe                                # 用配置文件（exe 同目录的 goodlna.toml，参考 goodlna.example.toml）
goodlna-cli.exe -v                             # 调试：打印每个 SSDP / HTTP / SOAP 请求
```

| 参数 | 说明 |
|---|---|
| `-config` | 配置文件，默认 exe 同目录的 `goodlna.toml` |
| `-dir` | 共享目录，可重复；指定后忽略配置文件里的 `[[share]]` |
| `-renderer` | 开启投屏接收 |
| `-mpv` | mpv 路径 |
| `-name` | 媒体服务器在电视上显示的名字 |
| `-port` | HTTP 端口，默认 8200 |
| `-state` | 状态文件，默认 `%APPDATA%\goodlna\state.json` |
| `-v` | 调试日志 |

命令行版比托盘版严格：共享目录不存在、找不到 mpv 都会直接报错退出。

### 不用手机测试：`cast` 子命令

一个最简单的投屏控制端，可以代替手机测试，也能遥控任何 DLNA 接收端（电视、Kodi）：

```powershell
goodlna-cli.exe cast list                                   # 列出局域网里的投屏接收端
goodlna-cli.exe cast play -to 书房 http://.../video.mp4     # 推送 URL 并播放
goodlna-cli.exe cast play -to 书房 D:\Videos\a.mkv          # 推送本地文件（临时开 HTTP 服务，Ctrl+C 结束）
goodlna-cli.exe cast pause -to 书房                         # pause / resume / stop
goodlna-cli.exe cast seek -to 书房 0:01:30
goodlna-cli.exe cast volume -to 书房 40
goodlna-cli.exe cast status -to 书房
```

`-to` 按名字子串匹配；局域网里只有一个接收端时可以省略。选项要写在参数前面。

## 排查

```powershell
goodlna-cli.exe discover                     # 搜索局域网里所有 UPnP 设备
goodlna-cli.exe discover -st urn:schemas-upnp-org:device:MediaRenderer:1
goodlna-cli.exe discover -all-ifaces         # 连被判定为虚拟网卡的也搜
```

电视或手机看不到本机时：

1. 确认在同一个局域网，Windows 把这个网络设成了"专用网络"。
2. 第一次运行时 Windows 防火墙会询问是否允许访问，选"允许"。如果错过了，以管理员身份运行：

   ```powershell
   netsh advfirewall firewall add rule name="goodlna HTTP" dir=in action=allow protocol=TCP localport=8200
   netsh advfirewall firewall add rule name="goodlna SSDP" dir=in action=allow protocol=UDP localport=1900
   ```

3. 开着 TUN 模式的代理（FlClash 等）可能接管局域网组播。先关掉 TUN 试试，或在规则里让 `239.255.255.250` 和局域网网段直连。

## 已实现

**发现（SSDP）**
- 回应 `ssdp:all` / `upnp:rootdevice` / `uuid:` / 设备和服务类型的 M-SEARCH；媒体服务器和投屏接收是两个独立设备，各有 UUID
- 每块网卡各自广播 alive，退出时发 byebye；用 `SO_REUSEADDR` 与 Windows 自带的 SSDPSRV 共用 UDP 1900；启动时自检
- 网卡选择：只用启用、支持组播、私有网段的网卡，排除 TUN、Tailscale、Hyper-V 等虚拟网卡；可用 `interfaces` 指定
- 设备 UUID 跨重启不变，BOOTID 每次启动加 1

**媒体服务器**
- ContentDirectory：`Browse`（`BrowseMetadata` / `BrowseDirectChildren`，支持分页）、`GetSystemUpdateID`、`GetSearchCapabilities`、`GetSortCapabilities`
- ConnectionManager、GENA 订阅与事件
- 媒体流：单段 / 开放 / 后缀 Range、416、HEAD；`contentFeatures.dlna.org`（`OP=01;CI=0`）、`transferMode.dlna.org`，头名按 DLNA 原样大小写输出；大于 4GB 的文件
- 同名 `.srt` 外挂字幕（`res` + 三星的 `sec:CaptionInfoEx` / `CaptionInfo.sec`）
- 对象 ID 由路径哈希得到，重启后不变；遇到索引里没有的 ID 会重新扫描共享目录（30 秒内最多一次）
- 中文文件名、XML 双重转义；跳过隐藏/系统文件和无法表示为 UTF-8 的文件名

**投屏接收**
- AVTransport：`SetAVTransportURI`、`Play`、`Pause`、`Stop`、`Seek`（`REL_TIME` / `ABS_TIME`；停止状态下的 Seek 作为下次播放的起点）、`GetTransportInfo`、`GetPositionInfo`、`GetMediaInfo`、`GetCurrentTransportActions` 等
- RenderingControl：音量、静音
- ConnectionManager：宽泛的 Sink 列表（含 HLS），以 `http-get:*:*:*` 兜底
- GENA LastChange 事件：播放、暂停、播放结束、出错、关窗口、在 mpv 窗口里暂停或调音量，手机都会收到
- mpv 按需启动，空闲时不显示窗口；窗口被关掉后下次投屏自动重启；通过命名管道 JSON IPC 控制
- HLS 播放列表用 `#EXT-X-DISCONTINUITY` 拼接多段（如优酷在正片前插入广告、片头）时，按接缝切开，用 mpv 的 EDL 接成一条时间轴播放；否则 mpv 在接缝处会把声音和画面错开十几秒

**华为 Cast+ 屏幕镜像（实验性）**
- 局域网发现（CoAP，UDP 5684）、配对码配对、RTSP 会话、AES 加密的 RTP 音视频
- 画面跟随手机横竖屏，电脑模式为横屏 1920x1080
- 接收缓冲吸收 Wi-Fi 抖动，手机暂停发声音时补静音，声画同步；积压时自动追赶延迟

**托盘与设置页**
- 托盘图标和菜单；浏览器设置页（无 WebView），改完立即在进程内重启服务
- 原生文件夹选择窗口；开机启动（注册表 Run 项，商店版交给系统"启动应用"管理）；单实例

## 暂未实现

- 时间轴 seek（`TimeSeekRange.dlna.org` 返回 406，客户端会退回字节 Range）
- 缩略图、时长/分辨率等元数据（需要 ffprobe）
- 转码、`Search`、`X_MS_MediaReceiverRegistrar`（Xbox）、三星的 `X_GetFeatureList`
- 投屏接收的播放列表（`SetNextAVTransportURI`）
- 设备图标

## 开发

需要 Go 1.26+。

```powershell
go test ./...
$env:GOODLNA_MPV = 'C:\path\to\mpv.exe'; go test ./internal/player   # 用真实 mpv 跑播放器集成测试

pwsh scripts/build.ps1                          # 编译两个 exe 到 dist\（含图标、版本信息）
pwsh scripts/package-msix.ps1 -Version X.Y.Z    # 打微软商店用的 MSIX（含 mpv）

go run ./cmd/genicons   # 重新生成 assets/icon.ico、商店图标
```

```
main.go                命令行入口、discover 子命令
cast.go                cast 子命令（控制端）
tray_windows.go        托盘版入口和菜单
internal/app           按配置启动/重启所有服务，日志缓冲
internal/settings      设置页（127.0.0.1）和配置控制器；web/ 是页面
internal/winui         文件夹选择、开机启动、单实例等 Windows 接口
internal/i18n          中英文界面文字（i18n.T(\"中文\", \"English\")）
internal/config        TOML 配置
internal/state         设备 UUID / BOOTID 持久化
internal/netif         网卡筛选
internal/ssdp          M-SEARCH 应答、NOTIFY、搜索客户端
internal/upnp          SOAP、GENA、共用的 HTTP 工具
internal/dms           媒体服务器：设备描述、ContentDirectory、DIDL-Lite、媒体流
internal/media         目录树、对象 ID、MIME 和 DLNA 参数
internal/dmr           投屏接收：AVTransport、RenderingControl、LastChange
internal/player        mpv 进程管理和 JSON IPC
internal/hls           把带接缝的 HLS 播放列表切段，交给 mpv 用 EDL 播放
internal/castplus      华为 Cast+ 屏幕镜像接收（发现、配对、RTSP/RTP、转成 MPEG-TS 交给 mpv）
internal/control       控制端：发现接收端、调用 AVTransport
cmd/genicons           图标生成
scripts/               编译、MSIX 打包脚本（CI 也用）
packaging/             MSIX 清单、随包 mpv 的许可证
```

发版流程（版本号、商店资料、打 tag）见 [AGENTS.md](AGENTS.md)。

## 许可证

goodlna 以 [Apache License 2.0](LICENSE) 发布。

goodlna 把 [mpv](https://mpv.io/) 作为独立进程调用，不包含 mpv 的代码。mpv 以 GPL-2.0+（部分构建为 LGPL-2.1+）发布；如果你随 goodlna 一起分发 mpv，需要同时附上 mpv 的许可证并提供其源代码获取方式。

"DLNA" 是 Digital Living Network Alliance 的商标。goodlna 未经 DLNA 认证，与其没有关联。
