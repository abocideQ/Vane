# Vane · 极简智能代理客户端

Vane 是基于官方原版 **mihomo**（原 Clash.Meta）内核的极简、智能、低内存、跨平台代理客户端，目标平台为 **Windows 10/11 (x64)** 与 **Linux (x64 / arm64)**。项目严格遵循 [`VANE_SPEC.md`](./VANE_SPEC.md)，并已按 [`RECTIFICATION.md`](./RECTIFICATION.md) 完成缺陷修复与 Gemini 风格极简 UI/UX 重构。

> 核心后端 `core/` 为 **100% 纯 Go（`CGO_ENABLED=0`）**；桌面壳与无头版共用同一套 Go Core、同一套本地 HTTP/WebSocket API 与同一套 React UI。

---

## 核心特性

- **隧道零打断**：内置 3 大类 14 项预设守护（内网穿透 / 虚拟组网 / 远程同步）与自定义本机软件守护，合并进 mihomo 第一层 `PROCESS-NAME,…,DIRECT`、`dns.fake-ip-filter`、TUN `route-exclude-address`；切模式时守护连接永不踢断。
- **三档毫秒热切**：智能分流 / 全局代理 / 全局直连只并发调用 3 次 `PUT /proxies/{group}`，再精准清理非守护旧连接；**不重启内核、不重载配置、不重建 TUN、永不写 `mode: global`**。
- **零魔改内核的 Smart Router**：本地 SOCKS5 兜底网关，决策管线为  
  `永久锁定表 → goja JS onRoute(ctx)（50ms 硬熔断）→ 分级学习缓存 → DNS 防污染快判 → TLS 首包重放 + 300ms 错峰竞速`  
  缓存 TTL：直连胜出 24h / 明确阻断 7d / 仅超时落入代理 30m；`localhost`、`*.local`、`127.0.0.0/8`、`::1` 永远直连且不进入学习流。
- **脚本上下文真实可用**：`ctx.ip` 为解析后的真实 IP，`ctx.geoip` 通过内置 `Country.mmdb` 查询国家/地区码；不再暴露无法可靠获取的 `ctx.process` 死字段。
- **纯本地多格式订阅**：Clash/mihomo YAML、Base64 通用订阅、`vless://` `vmess://` `trojan://` `ss://` `hysteria2://`/`hy2://` `tuic://` `socks://` `http(s)://`、sing-box JSON、WireGuard `.conf`；只取节点，丢弃机场配置中的多余内容与任何 UDP 443 REJECT 规则。
- **二维码图片识别添加订阅**：「添加订阅」弹窗新增「二维码」页签，支持上传 / 拖拽 PNG、JPG、GIF 图片（最大 8MB），由纯 Go 的 `gozxing` 在本机解码，不上传任何服务器；识别到 `http(s)://` 时自动按 URL 订阅提交（开启自动刷新），识别到分享链接或节点内容时按粘贴订阅处理，可填写可选名称后直接添加。
- **加密 DNS 兜底**：`runtime.yaml` 的 `dns` 配置国内明文解析 + 加密 `fallback`（DoH）与 `fallback-filter: {geoip: true, geoip-code: CN}`；Smart Router 的 DoH 仅在境内 DNS 失败时按需走代理查询，不浪费正常解析流量。
- **安全本地 API**：所有 `/api/*`（含 WebSocket）均要求每个进程随机生成的 `X-Vane-Token`；CORS 仅允许 `localhost` / `127.0.0.1` / Wails Origin 白名单，拒绝任意公网站点的跨站请求。
- **三选一互斥接管**：仅本地端口 / 系统代理（Win 注册表 + WinInet；Linux GNOME gsettings / KDE kwriteconfig）/ TUN；退出与崩溃脏标记恢复，绝不遗留死代理；管理员提权重启时旧实例先优雅释放 `vane.db`、mihomo 与端口。
- **Gemini 风格极简 UI**：单列居中 `max-w-[880px]`、柔和深石板色阶（`#131314` / `#1E1F20` / `#282A2C`）、浅蓝 `#A8C7FA` 单一强调色、无英文眉标/霓虹发光/蓝图网格；5 个两字导航（概览 / 节点 / 守护 / 分流 / 设置），可收起侧边栏，渐进式披露高级诊断信息；概览页提供一键总开关（恢复上次接管方式与模式，关闭时释放系统代理/网卡并切为直连）。
- **托盘驻留零 UI 内存**：Wails v3 桌面壳关闭窗口即销毁 WebView 窗口（仅保留 Go Core + 托盘），左键/双击托盘按需重建。

---

## 界面预览

| 概览（三档 / 接管 / 状态） | 节点 |
| :---: | :---: |
| ![概览](docs/screenshots/home.png) | ![节点](docs/screenshots/nodes.png) |

| 守护（紧凑设置列表） | 分流 · 最近记录 |
| :---: | :---: |
| ![守护](docs/screenshots/guard.png) | ![最近记录](docs/screenshots/smart-stream.png) |

| 分流 · 指定网站 | 分流 · 脚本 |
| :---: | :---: |
| ![指定网站](docs/screenshots/smart-rules.png) | ![脚本](docs/screenshots/smart-script.png) |

| 设置 | 移动端概览 |
| :---: | :---: |
| ![设置](docs/screenshots/settings.png) | ![移动端概览](docs/screenshots/mobile-home.png) |

| 添加订阅 · 二维码图片识别 | 概览 · 总开关开启状态 |
| :---: | :---: |
| ![添加订阅二维码](docs/screenshots/add-qr.png) | ![总开关开启](docs/screenshots/home.png) |

更多移动端截图见 `docs/screenshots/`（`mobile-nodes.png`、`mobile-guard.png`、`mobile-smart.png`、`mobile-settings.png`）。

---

## 目录结构

```text
Vane/
├── cmd/
│   ├── vane-desktop/         # Wails v3 桌面壳：托盘、按需创建/销毁窗口、Token 注入
│   └── vane-daemon/          # 纯 Go 无头守护进程（内嵌编译后的前端）
├── core/
│   ├── mihomo/               # mihomo 进程生命周期、REST API、config_gen.go（含加密 fallback DNS）
│   ├── router/               # Smart Router：SOCKS5 网关、DNS 防污染、GeoIP、TLS 首包重放、错峰竞速、学习缓存
│   ├── script/               # goja 沙箱、onRoute(ctx)、utils、50ms Interrupt 熔断
│   ├── guard/                # 预设 + 自定义守护、Fake-IP / TUN 网段合并
│   ├── sub/                  # 5 类本地订阅解析 + Subscription-Userinfo
│   ├── mode/                 # 三档热切状态机 + 精准断连
│   ├── store/                # bbolt 持久化（Timeout 3s 容忍提权新旧交替）
│   ├── api/                  # App 控制器 + 统一 HTTP/WS API + Token/CORS 安全中间件
│   └── platform/             # 全部 OS 差异（windows/linux 条件编译）
├── frontend/                 # React 18 + TypeScript + Vite + Tailwind CSS（embed.go 内嵌 dist）
├── assets/                   # presets/tunnel_guard.json、icon.png
├── docs/screenshots/         # 最新桌面端 1440px 与移动端截图
├── .github/workflows/release.yml
├── VANE_SPEC.md / RECTIFICATION.md
└── go.mod / go.sum / README.md
```

`core/` 下除 `core/platform/*_{windows,linux}.go` 外没有任何平台分支。

---

## 环境要求

| 工具 | 版本 | 说明 |
| :--- | :--- | :--- |
| Go | **1.26+**（已在 1.27.5 验证） | 纯 Go 构建，`CGO_ENABLED=0` |
| Node.js | 18+（已在 v24 验证） | 仅构建前端需要 |
| mihomo | 官方原版二进制（已验证 v1.19.35） | 运行时 Sidecar，不随源码分发，可放入 `bin/` 或程序目录 |
| 地理数据库（可选） | `geosite.dat` / `geoip.dat` / `country.mmdb` | 放 `exeDir/geo/` 或 `数据目录/geo/`，启动时自动复制到 `数据目录/mihomo/`（`ctx.geoip` 使用 `Country.mmdb`）；缺失时 mihomo 首次启动自动下载 |

> Windows 上运行 `go test -race` 需要 C 编译器：安装 LLVM/Clang 后设置 `CC=clang CGO_ENABLED=1`（仅测试使用，构建产物仍是 `CGO_ENABLED=0`）。

### 本地工作区工具链（`.tools/`，已 gitignore）

本机验证时使用的 Go 工具链、模块缓存与构建缓存全部位于仓库目录内，不写入工作区外：

```powershell
$env:Path = "$PWD\.tools\go\bin;$env:Path"
$env:GOPATH = "$PWD\.tools\gopath"
$env:GOMODCACHE = "$PWD\.tools\gopath\pkg\mod"
$env:GOCACHE = "$PWD\.tools\gocache"
$env:GOTELEMETRY = "off"
$env:APPDATA = "$PWD\.tools\config"   # 让 Go 遥测数据也落在工作区内
go build ./...
```

---

## 构建与运行

### 1. 构建前端（两个可执行文件都内嵌 `frontend/dist`）

```bash
cd frontend
npm ci
npm run build
```

开发调试前端时可另起 `npm run dev`，并让 daemon 使用固定的开发 Token：`VANE_API_TOKEN=dev-token ./bin/vane-daemon --data-dir ./vane-data`，然后 `VANE_API_TOKEN=dev-token npm run dev`（Vite 会把 Token 编译进开发包并代理 `/api` 与 WebSocket）。

### 2. 无头守护进程 `vane-daemon`

```bash
CGO_ENABLED=0 go build -trimpath -o bin/vane-daemon ./cmd/vane-daemon
./bin/vane-daemon --listen 127.0.0.1:17890 --data-dir ./vane-data --mihomo ./bin/mihomo
```

打开 `http://127.0.0.1:17890` 即为 Vane Web UI（页面内由服务端注入 `window.__VANE_TOKEN__`，无需手动填写 Token）。`Ctrl+C` / `SIGTERM` 会优雅恢复系统代理并停止 mihomo。

### 3. Wails 桌面版 `vane-desktop`

```bash
# Windows（必须带 -H windowsgui，否则会弹出终端黑窗；也可直接运行 scripts\build-windows.ps1）
& scripts\build-windows.ps1
# 等价手动命令：
CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o bin/vane-desktop.exe ./cmd/vane-desktop

# Linux（purego：无需编译期 GTK/WebKit 头文件，运行时加载系统 WebKitGTK）
CGO_ENABLED=0 go build -tags purego -trimpath -ldflags "-s -w" -o bin/vane-desktop ./cmd/vane-desktop
```

桌面版启动私有回环 API（随机端口），把 API 地址与 Token 同时注入内嵌 `index.html`（`window.__VANE_API_BASE__` / `window.__VANE_TOKEN__`）；界面关闭（`X`）时窗口与 WebView 被销毁，仅保留 Go Core、mihomo 与托盘；点击托盘图标重建窗口，右键托盘可切换三档模式或退出。

### 4. 内核与地理数据放置

Vane 按以下顺序寻找 mihomo 二进制：`VANE_MIHOMO_PATH` 环境变量 → 设置中的 `mihomoPath` → 程序同目录 / `exeDir/bin/` / `exeDir/mihomo/` → 当前目录 / `cwd/bin/` → `数据目录/bin/` → `PATH`。

地理数据库可放在 `exeDir/geo/`、`exeDir/`、`cwd/geo/` 或 `数据目录/geo/`，首次启动自动复制到 `数据目录/mihomo/`（mihomo 的 `-d` 目录）。

### 从 GitHub Release 下载（无需自行编译）

向仓库推送 `v*` 标签（如 `git tag v0.1.0 && git push origin v0.1.0`）会触发 `.github/workflows/release.yml`，自动构建并上传以下产物到 Release：

- `vane-windows-amd64.zip`：**绿色免安装**，解压后直接双击 `vane-desktop.exe`（GUI 子系统，无终端窗口；`vane-daemon.exe` 保留控制台用于命令行）。包内已含 `mihomo.exe` 与 `geo/`（geosite / geoip / country.mmdb），无需再装其他东西。
- `vane-linux-amd64.deb` / `vane-linux-arm64.deb`、`vane-linux-{arch}.tar.gz`、`Vane-linux-amd64.AppImage`（详见下方 Linux 安装与桌面图标）。
- 若只是下载仓库源码 ZIP，则需要按本章自行安装 Go 1.26+ / Node 18+ 并执行前端构建与 Go 编译；`mihomo` 二进制与 `geo/` 数据可从 Release 包中取用或让 mihomo 首次启动自动下载。

### Linux 安装与桌面图标

GitHub Release 会产出 3 种 Linux 包，按使用方式选择：

| 包 | 是否需要安装 | 桌面图标 | 说明 |
| :--- | :--- | :--- | :--- |
| `vane-linux-amd64.deb` / `vane-linux-arm64.deb` | 需要 | **安装后自动出现在应用菜单** | 推荐。`sudo apt install ./vane-linux-amd64.deb`；安装器写入 `/usr/share/applications/vane.desktop` 与 `/usr/share/icons/hicolor/256x256/apps/vane.png`，`Exec=vane-desktop`、`Terminal=false`，并从应用菜单启动。卸载：`sudo apt remove vane` |
| `Vane-linux-amd64.AppImage` | 免安装直接运行 | 需做一次桌面集成 | `chmod +x Vane-linux-amd64.AppImage && ./Vane-linux-amd64.AppImage`；要出现在应用菜单并显示图标，运行 `bash scripts/install-appimage.sh ./Vane-linux-amd64.AppImage`（复制到 `~/.local/bin`、解出 AppDir 内的 `vane.png` 到 hicolor 图标目录并创建 `~/.local/share/applications/vane.desktop`），或安装 AppImageLauncher 后双击集成 |
| `vane-linux-amd64.tar.gz` / `arm64` | 免安装，解压即用 | 不自动创建 | 解压后运行 `./vane-desktop`；需要菜单图标可按 AppImage 脚本中的方式手动编写 `vane.desktop` 与复制 `assets/icon.png` |

- Linux 桌面版（purego）运行时需要系统提供 **WebKit2GTK 4.1**（Ubuntu 24.04：`sudo apt install libwebkit2gtk-4.1-0`，`.deb` 已声明依赖）；若启动提示缺少库请先安装。
- AppImage 直接运行需要 FUSE（Ubuntu 24.04：`sudo apt install libfuse2t64`，或临时用 `--appimage-extract-and-run` 参数）。
- 托盘图标依赖桌面环境的 StatusNotifier/AppIndicator 支持（GNOME 可安装 AppIndicator 扩展）；应用菜单与窗口图标来自包内的 Vane 图标资源，不依赖托盘。
- `vane-daemon` 是纯命令行无头版：`./vane-daemon --listen 127.0.0.1:17890`，在浏览器打开 `http://127.0.0.1:17890` 即可（无桌面图标概念）。

### 5. 运行测试

```bash
# 全量单测（含 race；Windows 下需 Clang）
CC=clang CGO_ENABLED=1 go test -race ./...

# 纯 Go 无 race 模式
CGO_ENABLED=0 go test ./...
```

测试覆盖：配置生成（三层规则顺序 / 无 UDP 443 REJECT / TUN 排除 / Fake-IP 合并 / localhost 与 ::1 直连 / 加密 fallback DNS / 直通 Listener / 区域分组）、5 类订阅解析与脏配置丢弃、二维码图片解码（`sub.DecodeQRImage` 正常 URL / 分享链接 / 多行内容、空白图与非法图片、API Base64/DataURL 上传与未授权拒绝）、三档热切与精准断连、总开关状态流转、JS 沙箱 50ms 熔断与危险调用拒绝、脚本 `ctx.ip`/`ctx.geoip` 注入与 DNS 复用、竞速状态机与落败连接防泄漏、loopback 不写学习流、DNS 防污染/已知投毒特征/DoH 回退、学习缓存 TTL、订阅自动刷新、守护预设热更新、令牌与 Origin 白名单安全校验、管理员提权优雅退出与释放存储锁、系统代理改端口同步刷新、Windows 动态物理网卡绑定缓存、SO_MARK 权限降级判断、脏标记恢复、WebSocket 推送等。

Windows 系统代理真实注册表往返测试为显式开关（会短暂修改系统代理并始终恢复原值）：

```powershell
$env:VANE_TEST_SYSPROXY = "1"
go test ./core/platform -run TestWindowsSystemProxyRoundTrip -v
```

---

## 本地持久化

使用 `go.etcd.io/bbolt`（纯 Go、无 CGO，`Timeout: 3s`），数据库位于 `数据目录/vane.db`：

| 桶 | 内容 |
| :--- | :--- |
| `settings` | 端口、允许局域网、接管模式、三档模式、错峰阈值、未知网站默认行为、当前节点、自启、日志级别、自定义区域组 |
| `subscriptions` | 多订阅、解析节点、`Subscription-Userinfo`、更新时间、自动刷新标记、最近错误 |
| `overrides` | 第 2 层永久锁定表（域名后缀 / 精确域名 / IP / CIDR → DIRECT / PROXY / PROXY:组 / REJECT） |
| `cache` | 分级学习缓存（含 TTL 过期时间） |
| `guard` | 预设开关、自定义守护规则、热更新预设 |
| `script` | 用户 JS 脚本源码 |
| `state` | 系统代理接管脏标记（原始代理状态快照 + 当前地址） |

`runtime.yaml` 生成在 `数据目录/mihomo/runtime.yaml`（位于 mihomo 的 `-d` home 目录内，满足 `PUT /configs` 的 SAFE_PATHS 校验）。

---

## 本地 API 与安全模型

所有接口绑定 `127.0.0.1`。**每个 `/api/*` HTTP 请求必须携带 `X-Vane-Token`，WebSocket 使用 `?token=`**；Token 在进程启动时随机生成（`VANE_API_TOKEN` 环境变量可显式指定，用于开发/脚本），并自动注入到 UI 的 `index.html`。

- **CORS 白名单**：仅允许 `localhost` / `127.0.0.1` / `[::1]` 任意端口、`*.wails.localhost`、`wails://wails` 等 Wails WebView Origin；其他 Origin 直接 `403` 且不返回 CORS 头。
- **预检**：`OPTIONS` 对白名单 Origin 返回 `204` 并声明 `Access-Control-Allow-Headers: Content-Type, X-Vane-Token, Authorization`。
- **未授权**：缺失或错误 Token 统一返回 `401`，WebSocket 在升级前同样校验。

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| GET | `/api/health` | 健康检查 `{ok, version}` |
| GET | `/api/status` | 运行状态：模式、接管、内核、Smart Router、流量、守护、TUN 权限、系统代理脏标记等 |
| GET / PUT | `/api/mode` | 读取 / 切换三档模式 `{mode: smart\|global\|direct}` |
| PUT | `/api/takeover` | 切换接管方式 `{takeover: port_only\|system_proxy\|tun}` |
| POST | `/api/elevate` | 请求管理员提权重启（旧实例自动优雅退出） |
| POST | `/api/tun/grant` | Linux 一键 `pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo>` |
| GET / PUT | `/api/settings` | 读取 / 部分更新设置（开关类即时生效） |
| GET | `/api/processes?q=` | 运行中进程去重列表（gopsutil），含 `isGuarded` |
| GET | `/api/guard` | 守护预设、自定义规则、合并后的过滤/排除摘要 |
| PUT | `/api/guard/presets` | 热更新内置预设定义（JSON 数组或 `{"presets":[...]}`） |
| PUT | `/api/guard/presets/{id}` | 开关内置预设 `{enabled}` |
| POST | `/api/guard/custom`、DELETE `/api/guard/custom/{id}` | 添加 / 移除自定义守护 |
| GET / POST | `/api/subscriptions` | 列表 / 添加订阅（`url` 或 `content`+`kind`） |
| POST | `/api/qr/decode` | 本机识别二维码图片 `{image: "data:image/png;base64,..."}`（也接受纯 Base64），返回 `{text}`；仅 PNG/JPG/GIF，最大 8MB |
| POST | `/api/subscriptions/{id}/refresh` | 立即刷新 URL 订阅 |
| PUT | `/api/subscriptions/{id}/auto-update` | 开关定时刷新（后台每 6 小时检查到期项） |
| DELETE | `/api/subscriptions/{id}` | 删除订阅 |
| GET | `/api/nodes` | 全部节点 |
| POST | `/api/nodes/delay` | 测速 `{name}` |
| PUT | `/api/node` | 切换当前节点 `{name}` |
| GET / POST / DELETE | `/api/overrides` | 永久锁定表；DELETE 使用 `?host=` |
| GET / PUT | `/api/script` | 读取（含 `defaultTemplate`） / 保存脚本 |
| POST | `/api/script/test` | 试运行 `{source?, host, port, protocol, ip, geoip}` |
| GET | `/api/learning?limit=` | 最近 Smart Router 学习流 |
| GET | `/api/logs?limit=`、`/api/logs/export` | 日志读取 / 纯文本导出（需 Token） |
| GET（WS） | `/api/ws?token=` | WebSocket 推送：`traffic`、`learning`、`log`、`mode`、`node`、`override`、`settings`、`takeover` |

---

## 验收整改对照（`RECTIFICATION.md`）

| 编号 | 处理结果 | 证据 |
| :--- | :--- | :--- |
| **P0-1** CORS / Token | 已修复 | `Server.Start()` 挂载 `Handler()`；白名单 Origin + `X-Vane-Token` 鉴权；daemon 与 Wails `desktopAssetHandler` 均注入 Token；`TestAPISecurityCORSOriginAndToken` 覆盖预检/非法 Origin/缺失 Token/WS/活端口；`TestDesktopAssetHandlerInjectsBaseTokenAndFallsBackToSPA` 覆盖桌面注入 |
| **P0-2** Linux `SO_MARK` EPERM | 已修复 | `netif_linux.go` 对 `EPERM`/`EACCES` 降级忽略并仅提示一次，依赖第一层进程白名单；`TestIsSOmarkPermissionError` 覆盖 |
| **P0-3** Windows 静态网卡绑定 | 已修复 | `NewDirectDialFunc` 改为带 30s TTL 的动态探测缓存，拨号失败立即失效重探并最终降级直连；loopback / IPv6 跳过绑定；`netif_windows_test.go` 覆盖 TTL/失效/跳过逻辑 |
| **P0-4** 提权旧实例未退出 | 已修复 | `RequestElevation` 成功后旧实例优雅 `Shutdown`（恢复系统代理、停止 mihomo、关闭 API Hook、释放 bbolt 锁与端口）再退出；`TestElevationGracefulShutdownAndHooks` 验证 Hook 调用与同目录数据库可立即重新打开 |
| **P1-1** 竞速落败 Socket 泄漏 | 已修复 | `race.go` 显式关闭已返回落败连接，并对仍在运行的落败路 `drainLoser` 回收关闭；`TestRaceClosesLoserWhenBothAttemptsComplete` 多轮断言落败连接关闭、胜出连接保持 |
| **P1-2** `ctx.geoip` / `ctx.process` | 已修复 | 新增 `GeoIPResolver`（`Country.mmdb`），脚本 `ctx.ip`/`ctx.geoip` 真实填充且 DNS 结果被竞速复用；移除不可靠的 `ctx.process` 死字段并更新模板/UI/文档；`TestScriptContextGetsResolvedIPAndGeoIP` 覆盖 |
| **P1-3** `localhost` / `::1` 误判 | 已修复 | 第 1 层规则新增 `DOMAIN,localhost,DIRECT`、`DOMAIN-SUFFIX,local,DIRECT`、`IP-CIDR6,::1/128,DIRECT,no-resolve`；Router 对 loopback 直接短路直连且不写学习流/缓存；`TestServerLoopbackShortCircuitsDirectWithoutLearning` 覆盖 |
| **P1-4** DNS 防污染 / 加密 fallback | 已修复 | `runtime.yaml` 增加 DoH `fallback` 与 `fallback-filter: {geoip: true, geoip-code: CN}`；SmartResolver 增加已知投毒地址识别，正常国内解析不再发 DoH，仅在国内解析失败时经代理查询 DoH；`TestSmartResolverNoDoHForCleanDomestic`、`TestSmartResolverDoHFallback` 覆盖 |
| **P1-5** 系统代理改端口未刷新 | 已修复 | `UpdateSettings` 在 `system_proxy` 模式下改端口后立即 `SetSystemProxy(新端口)` 并同步脏标记 `Addr`；`TestSystemProxyPortChangeRefreshesSystemProxy` 覆盖 |
| **P1-6** AC-01 真实管理员 TUN 证据 | **环境受限，待复验环境补齐** | 本机会话无管理员权限，无法真实创建 TUN 网卡并运行 `cloudflared tunnel`；代码与配置项已就绪（TUN 排除网段、守护合并、模式热切），需在管理员 Windows / `setcap` 后 Linux 上按 `README` 流程录制 60 次探活与 10 次热切证据 |
| **UI/UX** Gemini 极简重构 | 已完成 | 单列 `max-w-[880px]`、石板色阶与 `#A8C7FA` 单一强调色、无英文眉标/霓虹/网格；5 个两字导航可收起；概览 3 层聚焦；节点工具栏 + 添加弹窗 + 整行切换；守护紧凑设置列表 + `+ 添加本机软件`；分流三 Tab（最近记录/指定网站/脚本，语法参考浮层）；设置即改即生效 + 高级与诊断默认折叠；移动端底部安全间距修复；截图已刷新至 `docs/screenshots/` |

无头 Chrome（CDP）端到端 UI 验证 25/25 通过：总开关开启/关闭与系统代理恢复、模式切换、节点搜索与整行切换、极简添加弹窗、二维码图片本机识别并添加订阅（节点内容 + 通过 UI 删除）、分流三 Tab、指定网站增删、脚本正常命中与死循环 50ms 熔断降级、语法参考无 `ctx.process`、守护开关与添加本机软件弹窗、设置即点即生效（未知网站默认行为 + 端口失焦保存）、高级与诊断默认折叠、移动端五页无横向溢出、无未捕获前端异常。

---

## 已知边界

- Smart Router 的错峰竞速针对 TCP（TLS 首包重放 + ServerHello 校验）；UDP ASSOCIATE 仅做快速判定后直连转发，命中 `PROXY` 的 UDP 包会被丢弃以促使客户端回退到 TCP 决策管线。
- `ctx.process` 因 mihomo → Smart Router 的 SOCKS5 握手不携带可靠进程身份而不再暴露；`ctx.ip`/`ctx.geoip` 已真实可用。
- 切换订阅 / 守护 / 锁定表 / 端口会重新生成 `runtime.yaml` 并调用 `PUT /configs?force=true` 热重载（必要时回退为重启内核）；**三档模式切换永远不触发热重载**。
- Windows 下 TUN 需要以管理员身份运行（界面提供提权引导）；Linux 下通过 `pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo>` 一次授权即可普通用户使用。
