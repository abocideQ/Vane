# Vane · 极简智能代理客户端

Vane 是基于官方原版 **mihomo**（原 Clash.Meta）内核的极简、智能、低内存、跨平台代理客户端，目标平台为 **Windows 10/11 (x64)** 与 **Linux (x64 / arm64)**。项目严格遵循 [`VANE_SPEC.md`](./VANE_SPEC.md) 的架构、技术栈与验收标准。

> 核心后端 `core/` 为 **100% 纯 Go（`CGO_ENABLED=0`）**；桌面壳与无头版共用同一套 Go Core、同一套本地 HTTP/WebSocket API 与同一套 React UI。

---

## 核心特性

- **隧道零打断**：内置 `tunnel_guard.json` 预设守护清单（内网穿透 / 虚拟组网 / 远程同步 3 大类 14 项）及自定义进程守护，合并进 mihomo 第一层 `PROCESS-NAME,…,DIRECT`、`dns.fake-ip-filter`、TUN `route-exclude-address`；切模式时守护连接永不踢断。
- **三档毫秒热切**：智能 / 全局代理 / 全局直连只并发调用 3 次 `PUT /proxies/{group}`，随后通过 `DELETE /connections/{id}` 精准踢断非守护旧连接；**不重启内核、不重载配置、不重建 TUN、永不写 `mode: global`**。
- **零魔改内核的 Smart Router**：本地 SOCKS5 兜底网关，决策管线为  
  `永久锁定表 → goja JS onRoute(ctx)（50ms 硬熔断）→ 分级学习缓存 → DNS 防污染快判 → TLS 首包缓存重放 + 300ms 错峰竞速`  
  缓存 TTL：直连胜出 24h / 明确阻断 7d / 仅超时落入代理 30m。
- **纯本地多格式订阅转换**：Clash/mihomo YAML、Base64 通用订阅、`vless://` `vmess://` `trojan://` `ss://` `hysteria2://`/`hy2://` `tuic://` `socks://` `http(s)://` 分享链接、sing-box JSON、WireGuard `.conf`；只提取 `proxies`，彻底丢弃机场 `dns`/`tun`/`rules`/`rule-providers`/`script` 与任何 UDP 443 REJECT 规则。
- **三选一互斥接管**：仅本地端口 / 系统代理（Win 注册表 + WinInet 广播；Linux GNOME gsettings / KDE kwriteconfig）/ TUN；退出与崩溃脏标记恢复，绝不遗留死代理。
- **极简 5 视图 UI**：首页、节点与订阅、隧道守护、智能分流与脚本、设置。
- **托盘驻留零 UI 内存**：Wails v3 桌面壳关闭窗口即销毁 WebView 窗口（仅保留 Go Core + 托盘），左键/双击托盘按需重建。

---

## 界面预览

深色玻璃质感 + 蓝图网格背景，桌面端与移动端自适应；全部界面均由同一套 React 组件驱动（截图为 1440px 桌面宽度）。

| 首页 · 三档模式 / 接管 / 实时速率 | 智能分流与脚本 |
| :---: | :---: |
| ![首页](docs/screenshots/home.png) | ![智能分流与脚本](docs/screenshots/smart.png) |

| 节点与订阅 | 隧道守护 |
| :---: | :---: |
| ![节点与订阅](docs/screenshots/nodes.png) | ![隧道守护](docs/screenshots/guard.png) |

| 设置与日志 | 移动端首页 |
| :---: | :---: |
| ![设置](docs/screenshots/settings.png) | ![移动端首页](docs/screenshots/mobile-home.png) |

---

## 目录结构

```text
Vane/
├── cmd/
│   ├── vane-desktop/         # Wails v3 桌面壳：托盘、按需创建/销毁窗口
│   └── vane-daemon/          # 纯 Go 无头守护进程（内嵌编译后的前端）
├── core/
│   ├── mihomo/               # mihomo 进程生命周期、REST API 客户端、config_gen.go
│   ├── router/               # Smart Router：SOCKS5 网关、DNS 防污染、TLS 首包重放、错峰竞速、学习缓存
│   ├── script/               # goja 沙箱、onRoute(ctx)、utils、50ms Interrupt 熔断
│   ├── guard/                # 预设 + 自定义守护、Fake-IP / TUN 网段合并
│   ├── sub/                  # 5 类本地订阅解析 + Subscription-Userinfo
│   ├── mode/                 # 三档热切状态机 + 精准断连
│   ├── store/                # bbolt 持久化（设置/订阅/锁定表/缓存/守护/脚本/脏标记）
│   ├── api/                  # App 控制器 + 统一 HTTP/WebSocket API + Web 静态服务
│   └── platform/             # 全部 OS 差异（windows/linux 条件编译）
├── frontend/                 # React 18 + TypeScript + Vite + Tailwind CSS（embed.go 内嵌 dist）
├── assets/
│   ├── presets/tunnel_guard.json
│   ├── assets.go / icon.png
├── .github/workflows/release.yml
├── VANE_SPEC.md
├── go.mod / go.sum
└── README.md
```

`core/` 下除 `core/platform/*_{windows,linux}.go` 外没有任何平台分支。

---

## 环境要求

| 工具 | 版本 | 说明 |
| :--- | :--- | :--- |
| Go | **1.26+**（已在 1.27.5 验证） | 纯 Go 构建，`CGO_ENABLED=0` |
| Node.js | 18+（已在 v24 验证） | 仅构建前端需要 |
| mihomo | 官方原版二进制（已验证 v1.19.35） | 运行时 Sidecar，不随源码分发，可放入 `bin/` 或 `exe` 同目录 |
| 地理数据库（可选） | `geosite.dat` / `geoip.dat` / `country.mmdb` | 放 `exeDir/geo/` 或 `数据目录/mihomo/`；缺失时 mihomo 首次启动会自动下载 |

> Windows 上运行 `go test -race` 需要 C 编译器，可安装 LLVM/Clang 后设置 `CC=clang CGO_ENABLED=1`（仅 race 测试使用，构建产物仍是 `CGO_ENABLED=0`）。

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

`.tools/` 与 `bin/` 均不纳入 Git；新环境按上文安装 Go 后即可直接构建。

---

## 构建与运行

### 1. 构建前端（两个可执行文件都内嵌 `frontend/dist`）

```bash
cd frontend
npm ci
npm run build      # 输出 frontend/dist
```

开发调试前端时可另起 `npm run dev`（默认代理 `/api` 到 `http://127.0.0.1:17890`）。

### 2. 无头守护进程 `vane-daemon`（Windows / Linux 通用）

```bash
CGO_ENABLED=0 go build -trimpath -o bin/vane-daemon ./cmd/vane-daemon
# 运行：默认监听 127.0.0.1:17890，数据目录为系统配置目录/Vane
./bin/vane-daemon --listen 127.0.0.1:17890 --data-dir ./vane-data --mihomo ./bin/mihomo
```

打开 `http://127.0.0.1:17890` 即为 Vane Web UI。`Ctrl+C` / `SIGTERM` 会优雅恢复系统代理并停止 mihomo。

可用参数：`--data-dir`、`--listen`、`--mihomo`、`--version`。

### 3. Wails 桌面版 `vane-desktop`

```bash
# Windows（建议 -H windowsgui 隐藏控制台；生成 GUI 程序）
CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o bin/vane-desktop.exe ./cmd/vane-desktop

# Linux（purego 构建标签：无需编译期 GTK/WebKit 头文件，运行时加载系统 WebKitGTK）
CGO_ENABLED=0 go build -tags purego -trimpath -ldflags "-s -w" -o bin/vane-desktop ./cmd/vane-desktop
```

桌面版启动私有回环 API（随机端口），把 API 地址注入内嵌 `index.html`（`window.__VANE_API_BASE__`）；界面关闭（`X`）时窗口与 WebView 被销毁，仅保留 Go Core、mihomo 与托盘；点击托盘图标重建窗口，右键托盘可直接切换三档模式或退出。

### 4. 内核与地理数据放置

Vane 按以下顺序寻找 mihomo 二进制：

1. 环境变量 `VANE_MIHOMO_PATH`
2. 设置中的 `mihomoPath`
3. 可执行文件同目录 / `exeDir/bin/` / `exeDir/mihomo/`
4. 当前工作目录 / `cwd/bin/`
5. `数据目录/bin/`
6. `PATH`（`exec.LookPath("mihomo")`）

地理数据库 `geosite.dat` / `geoip.dat` / `country.mmdb` 可放在 `exeDir/geo/`、`exeDir/`、`cwd/geo/` 或 `数据目录/geo/`，首次启动时自动复制到 `数据目录/mihomo/`（mihomo 的 `-d` 目录）。若都没有，mihomo 会按自身逻辑联网下载。

### 5. 运行测试

```bash
# 全量单测（Windows 下如已安装 Clang）
CC=clang CGO_ENABLED=1 go test -race ./...

# 纯 Go 无 race 模式（CGO_ENABLED=0，可直接在任意平台执行）
CGO_ENABLED=0 go test ./...
```

测试覆盖：配置生成（三层规则顺序 / 无 UDP 443 REJECT / TUN 排除 / Fake-IP 合并 / 直通 Listener / 区域分组）、5 类订阅解析与脏配置丢弃、三档热切与精准断连、JS 沙箱 50ms 熔断与危险调用拒绝、错峰竞速状态机（直连快胜 / 黑洞超时 30m / 拒绝与 TLS Alert 立即切换 7d / 状态机竞速）、DNS 防污染判定与 DoH 回退（本地 UDP DNS + httptest DoH）、学习缓存 TTL、定时订阅刷新与守护预设热更新、订阅/守护/锁定 API 全链路与 WebSocket 推送、脏标记恢复。

Windows 系统代理真实注册表往返测试为显式开关（会短暂修改系统代理并始终恢复原值）：

```powershell
$env:VANE_TEST_SYSPROXY = "1"
go test ./core/platform -run TestWindowsSystemProxyRoundTrip -v
```

---

## 本地持久化

使用 `go.etcd.io/bbolt`（纯 Go、无 CGO），数据库位于 `数据目录/vane.db`，桶结构：

| 桶 | 内容 |
| :--- | :--- |
| `settings` | 端口、允许局域网、接管模式、三档模式、错峰阈值、智能兜底、当前节点、自启、日志级别、自定义区域组 |
| `subscriptions` | 多订阅与解析后的节点、`Subscription-Userinfo`、更新时间、最近错误 |
| `overrides` | 第 2 层永久锁定表（域名后缀 / 精确域名 / IP / CIDR → DIRECT / PROXY / PROXY:组 / REJECT） |
| `cache` | 分级学习缓存（含 TTL 过期时间） |
| `guard` | 预设开关、自定义守护规则、热更新预设 |
| `script` | 用户 JS 脚本源码 |
| `state` | 系统代理接管脏标记（原始代理状态快照） |

`runtime.yaml` 生成在 `数据目录/mihomo/runtime.yaml`（位于 mihomo 的 home 目录内，保证 `PUT /configs` 热重载通过 mihomo 的 SAFE_PATHS 校验）。

---

## 本地 HTTP / WebSocket API

所有接口绑定 `127.0.0.1`，同一套 API 服务于桌面端与无头版。

| 方法 | 路径 | 说明 |
| :--- | :--- | :--- |
| GET | `/api/health` | 健康检查 `{ok, version}` |
| GET | `/api/status` | 运行状态：模式、接管、内核、Smart Router、流量、守护、TUN 权限、系统代理脏标记等 |
| GET / PUT | `/api/mode` | 读取 / 切换三档模式 `{mode: smart\|global\|direct}`，返回耗时与踢断统计 |
| PUT | `/api/takeover` | 切换接管方式 `{takeover: port_only\|system_proxy\|tun}` |
| POST | `/api/elevate` | 请求提权重启（Windows UAC / Linux pkexec） |
| POST | `/api/tun/grant` | Linux 一键 `pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo>` |
| GET / PUT | `/api/settings` | 读取 / 部分更新设置 |
| GET | `/api/processes?q=` | 运行中进程去重列表（gopsutil），含 `isGuarded` |
| GET | `/api/guard` | 守护预设、自定义规则、合并后的过滤/排除摘要 |
| PUT | `/api/guard/presets` | 热更新内置预设定义（原生 JSON 数组或 `{"presets":[...]}`，与 `tunnel_guard.json` 同 schema，持久化并重载） |
| PUT | `/api/guard/presets/{id}` | 开关内置预设 `{enabled}` |
| POST / DELETE | `/api/guard/custom`、`/api/guard/custom/{id}` | 添加（进程 + 可选域名/CIDR）/ 移除自定义守护 |
| GET / POST | `/api/subscriptions` | 列出 / 添加订阅（`url` 或 `content`+`kind`） |
| POST / DELETE | `/api/subscriptions/{id}/refresh`、`/api/subscriptions/{id}` | 刷新（重新拉取 URL）/ 删除 |
| PUT | `/api/subscriptions/{id}/auto-update` | 开关 URL 订阅定时刷新 `{autoUpdate}`（后台每 6 小时检查一次到期项） |
| GET | `/api/nodes` | 全部节点（名称、类型、服务器、来源订阅） |
| POST | `/api/nodes/delay` | 测速 `{name}` |
| PUT | `/api/node` | 切换当前节点 `{name}` |
| GET / POST / DELETE | `/api/overrides` | 永久锁定表；DELETE 使用 `?host=` |
| GET / PUT | `/api/script` | 读取 / 保存脚本（语法错误仍保存并报告 `compileError`，运行时自动降级 AUTO） |
| POST | `/api/script/test` | 试运行 `{source?, host, port, protocol, ip}`，返回决策、耗时、是否熔断降级 |
| GET | `/api/learning?limit=` | 最近 Smart Router 学习流 |
| GET | `/api/logs?limit=`、`/api/logs/export` | 日志读取 / 纯文本导出 |
| GET | `/api/ws` | WebSocket 推送：`traffic`、`learning`、`log`、`mode`、`node`、`override`、`settings`、`takeover` |

---

## 验收标准自检（对应 `VANE_SPEC.md` 第 6 章）

| 编号 | 状态 | 说明 |
| :--- | :--- | :--- |
| **AC-01** 隧道零打断 | 逻辑/配置已实现；TUN 实机验收待管理员环境 | 预设守护已合并 `PROCESS-NAME` / `fake-ip-filter` / `route-exclude-address`；`cloudflared` 连接在真实 mihomo 下连续切模式 `kept=1/closed=0` 且持续通信；真实 TUN + 外部 60 次探活需管理员权限与外部机器，按规格由验收方实机复核 |
| **AC-02** 三档秒切 | 已通过（真实 mihomo v1.19.35 验证） | API 热切实测 `0.5~1.2ms`（要求 <100ms），内核 PID 不变、日志无重载/TUN 重建；普通连接（`powershell.exe`）被踢断，`cloudflared.exe` 守护连接保留并保持收发；单测覆盖 3 个策略组并发 PUT 与精准断连 |
| **AC-03** 动态守护 | 已实现并验证配置热更新；真实出口 IP 需节点/提权环境 | `/api/processes` + 自定义守护写入持久化并热重载 `runtime.yaml`（真实 mihomo 重载后 PID 不变、`PROCESS-NAME,my-custom-tunnel.exe,DIRECT` 立即生效）；内置预设支持 `PUT /api/guard/presets` 热更新并持久化 |
| **AC-04** 错峰竞速 | 状态机单测全绿；真实 mihomo 中继链路已验证 | 直连快胜 24h、黑洞 `t=stagger` 拉起代理 30m、TCP 拒绝/TLS Alert/TLS EOF 立即切代理 7d、并发竞速与落败连接关闭、锁定后写第 2 层并踢旧连接；服务端真实链路经 mihomo `vane-proxy-relay` 完成 SOCKS5 往返 |
| **AC-05** JS 沙箱 | 全绿 | 死循环脚本约 50ms `vm.Interrupt` 熔断并降级 AUTO、连续 10 次不泄漏；`require`/`process`/`this.constructor.constructor` 等逃逸全部抛错降级；`ctx`/`utils` 只读；试运行 API 正常 |
| **AC-06** 订阅与洁净 | 全绿 | 5 类格式（Clash YAML / Base64 / 分享链接 / sing-box JSON / WireGuard conf）解析测试通过；夹带脏 `dns`/`rules`/`UDP 443 REJECT` 的订阅被彻底丢弃；真实 mihomo 加载生成的 `runtime.yaml` 正常启动 |
| **AC-07** 跨平台/内存/测试 | 单测 `go test -race ./...` 100% 通过 | Windows 桌面实机验证：关闭窗口后 `vane-desktop` 与 `mihomo` 存活、全部 `msedgewebview2` 子进程退出、API 仍可用，工作集回收到约 64MB（桌面 2MB + mihomo 62MB）；按需重建窗口验证通过（重新出现窗口句柄并启动新的 WebView2 宿主进程）；Windows 真实系统代理注册表 + WinInet 写入/恢复往返通过且原值完整还原；Linux 无头版与桌面版（`-tags purego`）交叉编译通过；无头 Chrome（CDP）端到端 UI 流程 13/13 通过：模式切换、节点搜索与切换、脚本试运行（正常命中与死循环 50ms 熔断，界面端到端约 95ms）、守护开关、设置脏状态还原、移动端无横向溢出、无未捕获前端异常 |

---

## 已知边界与说明

- Smart Router 的错峰竞速针对 TCP（TLS 首包重放 + ServerHello 校验）；UDP ASSOCIATE 仅做快速判定（覆盖/脚本/缓存）后直连转发，命中 `PROXY` 的 UDP 包会被丢弃以促使客户端回退到 TCP 决策管线。
- 切换订阅/守护/锁定表/端口会重新生成 `runtime.yaml` 并调用 `PUT /configs?force=true` 热重载（必要时自动回退为重启内核）；**三档模式切换永远不触发热重载**。
- Windows 下 TUN 需要以管理员身份运行（界面提供「以管理员身份重启」）；Linux 下通过 `pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo>` 一次授权即可普通用户使用。
- 移动端/其他 OS 不在规格范围；`core/platform` 仅提供 windows / linux 实现。
