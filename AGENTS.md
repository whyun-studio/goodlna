# AGENTS.md

给在这个仓库里工作的 AI 助手和开发者的说明。

## 项目

GooDLNA：Windows 上的 DLNA 投屏接收端（mpv 播放）+ 局域网媒体服务器，Go 编写，无 cgo。

- 产品名在界面、商店里写作 **GooDLNA**；可执行文件、Go 模块、配置目录用小写 `goodlna`。
- 两个程序来自同一份源码：`goodlna.exe`（托盘版，`-H windowsgui -X main.guiBuild=true`）和 `goodlna-cli.exe`（命令行版）。
- 目录结构见 README 的"开发"一节。

## 常用命令

```powershell
go vet ./...
go test ./...
$env:GOODLNA_MPV = 'C:\path\to\mpv.exe'; go test ./internal/player   # 真实 mpv 集成测试
pwsh scripts/build.ps1                    # 编译两个 exe 到 dist\（含图标、版本信息）
pwsh scripts/package-msix.ps1 -Version X.Y.Z   # 打 MSIX（下载并校验固定版本的 mpv）
go run ./cmd/genicons                     # 改了图标设计后重新生成 ico 和商店图标
```

## 约定

- 代码注释用英文。
- 界面文字和日志中英双语，按系统语言或配置 `language` 选择：
  - Go：写成 `i18n.T("中文", "English")`；格式化用 `i18n.F`，返回错误用 `i18n.E`（支持 `%w`）。不要再直接写只有中文的字符串。
  - 设置页：静态文字在 `index.html` 里写中文，并加 `data-i18n` / `data-i18n-placeholder` / `data-i18n-label` 键，英文写在 `assets/i18n.js` 的 `en` 里；`app.js` 里的动态文字用 `t(key)`，`zh` 和 `en` 都要写。
- 文档以中文为主。README 默认是英文（`README.md`），中文版是 `README.zh-CN.md`；`docs/privacy.en.md` 是隐私政策的英文版。中英文版本要同步修改。
- 提交前 `gofmt`、`go vet`、`go test` 都要通过（CI 会检查）。
- 不要提交 exe、`dist/`、`*.syso`、`mpv/`。
- 不要在仓库里写入个人信息（用户名、主机名、真实 IP、本机路径）。截图用演示数据。
- 托盘版正在播放时（`mpv` 进程存在），不要重启或退出它。

## 发版流程

每次发版都按下面的顺序做，**每次都要更新商店资料 CSV**。

1. **改版本号**：`main.go` 里的 `var version = "X.Y.Z"`。
2. **更新商店资料 CSV**：`store_apply/goodlna-store-listing/listingData-9PB983DTCKQV-*.csv`。`store_apply` 被 `.gitignore` 排除，只在维护者本机，不进仓库。格式参照 Partner Center 导出的模板：
   - 列是 `Field,ID,Type (类型),default,zh-cn,en-us`：`zh-cn` 写中文，`en-us` 写英文，`default` 留空。不要改行和前三列。
   - 每次都要改 `ReleaseNotes`，写本版的变化。
   - 功能有变化时同步改：`Description`、`Feature1`–`Feature20`、`ShortDescription`、`SearchTerm1`–`SearchTerm7`。
   - 界面有变化时重新截图（中文放 `store_apply/screenshots/`，英文放 `store_apply/screenshots/en-us/`，用演示数据，不能出现真实主机名、用户名、IP），再运行 `store_apply/src/render.ps1`：它渲染商店徽标并把截图拷到 `goodlna-store-listing/images/`。
   - CSV 里的图片路径要带文件夹名前缀：`goodlna-store-listing/images/...`；`goodlna-store-listing` 文件夹里只能放 CSV 和图片。
   - 用 UTF-8（带 BOM）、LF 换行保存。
3. **更新 README**（如果功能、用法有变化）：`README.md`（英文）和 `README.zh-CN.md`（中文）都要改。
4. **提交并打 tag**：`git tag vX.Y.Z && git push origin main vX.Y.Z`。
   GitHub Actions 的 Release 工作流会测试、编译，并生成：
   - `GooDLNA-X.Y.Z-windows-x64.zip`：便携版（不含 mpv），发布到 GitHub Release。
   - `GooDLNA_X.Y.Z.0_x64.msix`：商店包（含 mpv，只有托盘版；命令行版作为第二个应用需要 `AppListEntry="none"`，商店会当成"无外设应用"拒收）。它没有签名，**不放进 Release**，只在这次运行的 artifact 里；用 `gh run download <run-id> -n GooDLNA-X.Y.Z -D store_apply` 下载。
5. **提交到微软商店**（Partner Center → GooDLNA → 新建提交）：
   - "程序包"：上传从 artifact 下载的 `.msix`（商店会签名）。
   - "商店一览"：先上传程序包（语言来自程序包），再用「导入列表 › 导入文件夹」选择 `store_apply/goodlna-store-listing`。
   - 其他信息（定价、分类、年龄分级、隐私政策网址、`runFullTrust` 说明、认证备注）见 `store_apply/submission-notes.md`。

### 商店包标识（来自 Partner Center，不能改）

| 字段 | 值 |
|---|---|
| Identity Name | `whyun.GooDLNA` |
| Publisher | `CN=48325D51-0D86-4D4C-811F-9CFEA8D3F947` |
| PublisherDisplayName | `whyun` |
| Package Family Name | `whyun.GooDLNA_km4j8f8t218pg` |
| Store ID | `9PB983DTCKQV` |

这些值写在 `packaging/AppxManifest.xml` 里。MSIX 版本号是 `X.Y.Z.0`，最后一段必须是 0（商店要求）。

### 更新内置的 mpv

`scripts/package-msix.ps1` 里固定了 mpv 的下载地址和 sha256。更新时同时改：脚本里的地址和 sha256、`THIRD-PARTY-NOTICES.md` 里的版本和提交号、`packaging/licenses/mpv/` 下从对应 mpv 提交取得的许可证文件。
