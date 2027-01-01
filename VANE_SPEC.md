# Vane 极简智能代理软件 — 架构设计、开发步骤与验收标准

> **文档用途**：本规格书作为 **Vane** 项目的唯一权威研发与验收基准。开发方须严格遵循本文档的技术选型、目录结构、核心逻辑与避坑红线进行实现；交付时将逐项对照第 6 章的硬性验收标准（Acceptance Criteria）进行代码审计与实机验收。

---

## 1. 项目概述与核心设计原则

### 1.1 产品定位
**Vane** 是一款基于官方原版 **`mihomo`（原 Clash.Meta）** 内核的极简、智能、低内存、跨平台代理客户端，目标运行平台为 **Windows 10/11 (x64)** 与 **Linux (x64/arm64，提供桌面版与无头守护进程版)**。

### 1.2 四大核心设计铁律（不可违背）
1. **隧道零打断**：Cloudflare Tunnel（`cloudflared`）及各类内网穿透、虚拟组网、远程直连工具，在任何模式（包括 **TUN 虚拟网卡 + 全局代理**）下均必须保持零断连、零 Fake-IP 污染。
2. **秒切免重启**：支持 **智能分流 / 全局代理 / 全局直连** 三档毫秒级热切换，**严禁重启 `mihomo` 内核、严禁重建 TUN 网卡、严禁切 `mode: global`**，并在切换瞬间自动精准踢断非守护进程的旧连接。
3. **零魔改内核的运行时可扩展路由**：严禁 Fork 魔改 `mihomo` 源码。通过内置本地 **Smart Router** 接管未命中规则的兜底流量，实现 **用户自定义 JS 脚本钩子 + DNS 防污染快判 + 错峰竞速测直连 + 分级学习缓存**。
4. **极简接管与极致低内存**：接管方式三选一严格互斥；内置纯本地多格式订阅转换器，只取节点、彻底丢弃机场脏配置；桌面端关闭窗口即释放 WebView 内存，托盘后台常驻总内存极低。

---

## 2. 技术栈与项目目录规范（强制约束）

开发方**不得擅自更换**以下核心技术栈，以确保 Windows 与 Linux 后端逻辑零重写、UI 像素级统一且零多余运行时依赖。

### 2.1 强制技术栈
| 层级 | 强制选型 | 说明与约束 |
| :--- | :--- | :--- |
| **代理内核** | 官方原版 `mihomo` 二进制 | 作为 Sidecar 独立子进程管理，通过本地 RESTful API + 启动时动态生成的随机 Bearer Secret 通信 |
| **核心后端 (`core/`)** | **Go 1.22+** | 核心业务层 **100% 纯 Go、`CGO_ENABLED=0`**，Windows/Linux 后端零重写；仅操作系统底层差异通过 `*_windows.go` / `*_linux.go` 条件编译隔离 |
| **脚本引擎** | `github.com/dop251/goja` | 纯 Go ES5.1+ JavaScript 引擎，无 CGO 依赖 |
| **本地持久化** | `go.etcd.io/bbolt` 或 `modernc.org/sqlite` | 纯 Go 无 CGO；存储配置、订阅节点、分级学习缓存、用户锁定规则 |
| **桌面壳与 UI** | **Wails (v2/v3) + React 18 + TypeScript + Vite + Tailwind CSS** | 复用系统 WebView2 / WebKitGTK，Windows 与 Linux 共用 100% 同一套前端代码 |
| **进程枚举** | `github.com/shirou/gopsutil/v3/process` | 跨平台获取本机运行中进程列表，用于 UI 一键添加守护进程 |

### 2.2 强制目录结构
```text
Vane/
├── cmd/
│   ├── vane/            # Vane 桌面入口（构建产物 Vane/Vane.exe）、系统托盘管理、窗口按需创建与销毁
│   └── vane-daemon/             # 纯 Go 无头守护进程（内嵌编译后的前端静态资源，适用于无桌面 Linux/服务器/WSL）
├── core/
│   ├── mihomo/                  # mihomo 进程生命周期管理、API 客户端、干净配置生成器 (config_gen.go)
│   ├── router/                  # Smart Router：本地代理监听、防污染 DNS、错峰竞速、TLS SNI 首包重放、分级缓存
│   ├── script/                  # goja JS 脚本沙箱、上下文注入、50ms 硬超时熔断、在线试运行器
│   ├── guard/                   # 隧道与进程守护：内置预设清单加载、自定义进程规则、Fake-IP 过滤合并
│   ├── sub/                     # 纯本地多格式订阅解析与统一节点模型转换器
│   ├── mode/                    # 三档模式热切状态机 + 选择性精准断连器
│   ├── store/                   # bbolt / sqlite 持久化封装（配置、订阅、缓存、永久覆盖表）
│   ├── api/                     # 统一的本地 HTTP/WebSocket API（供桌面端与无头版共用）
│   └── platform/                # 跨平台抽象接口 Platform（严禁在 core 其他包写 OS 分支）
│       ├── platform.go
│       ├── sysproxy_windows.go  # Windows 注册表 + WinInet InternetSetOption
│       ├── sysproxy_linux.go    # GNOME gsettings / KDE kwriteconfig5/6
│       ├── privilege_windows.go # Windows 服务 / UAC 提权检测与拉起
│       ├── privilege_linux.go   # pkexec setcap cap_net_admin,cap_net_bind_service=+ep
│       ├── netif_windows.go     # 物理默认网卡获取与防回环绑定
│       ├── netif_linux.go       # SO_MARK 设置与物理网卡防回环
│       └── process_list.go      # gopsutil 进程列表去重与查询
├── frontend/                    # React + TypeScript + Vite + Tailwind 极简 UI
├── assets/
│   └── presets/
│       └── tunnel_guard.json    # 内置预设隧道守护清单（支持热更新）
├── .github/
│   └── workflows/
│       └── release.yml          # Windows + Linux 双端自动编译打包流水线
├── VANE_SPEC.md                 # 本规格文档
└── go.mod
```

---

## 3. 系统架构与流量全景

### 3.1 组件分层架构图
```mermaid
flowchart TD
    UI["统一极简 Web UI (React + TypeScript + Tailwind)"]
    Desktop["Wails 桌面壳 (托盘驻留 / 关窗销毁 WebView)"]
    Headless["无头模式 (vane-daemon 内嵌静态 Web)"]

    Desktop --> UI
    Headless --> UI
    UI --> API["Go Core 本地控制层 (HTTP / WebSocket API)"]

    subgraph Core["Go Core (100% 纯 Go，Windows / Linux 同源零重写)"]
        API --> Mode["三档热切引擎 (core/mode)"]
        API --> Guard["隧道与进程守护 (core/guard)"]
        API --> Sub["纯本地多格式订阅引擎 (core/sub)"]
        API --> Script["goja JS 脚本沙箱 (core/script)"]
        API --> Platform["跨平台适配层 (core/platform)"]
        Mode --> MihomoMgr["mihomo 托管与配置生成 (core/mihomo)"]
        Guard --> MihomoMgr
        Sub --> MihomoMgr
        Script --> SmartRouter["Smart Router 本地兜底网关 (core/router)"]
        Store["本地存储 (bbolt / sqlite)"] --> Sub
        Store --> Guard
        Store --> SmartRouter
    end

    MihomoMgr -->|"RESTful API + runtime.yaml"| Mihomo["官方原版 mihomo Sidecar"]
    SmartRouter <-->|"MATCH 兜底 / 专用直通 Listener"| Mihomo
```

### 3.2 数据面流量全景流转图
```mermaid
flowchart LR
    Sys["系统流量 (TUN / 系统代理 / 本地端口)"] --> Mihomo["mihomo 内核 (永远运行在 mode: rule)"]

    Mihomo --> L1{"第 1 层：置顶永不失效守护"}
    L1 -->|"cloudflared 等守护进程 / vane 自身 / 局域网与 CGNAT"| Direct1["DIRECT (任何模式永不断连)"]

    L1 -->|"未命中守护"| L2{"第 2 层：用户永久锁定表"}
    L2 -->|"命中用户锁定域名"| UserRule["DIRECT / Vane-Proxy / 指定地区组"]

    L2 -->|"未命中锁定"| L3{"第 3 层：受三档开关控制的业务规则"}
    L3 -->|"国内规则 (GeoSite-CN / GeoIP-CN)"| GDom["策略组: Vane-Domestic"]
    L3 -->|"已知海外规则 (GeoSite-Proxy)"| GOvs["策略组: Vane-Overseas"]
    L3 -->|"MATCH 未命中兜底"| GFal["策略组: Vane-Fallback"]

    GFal -->|"智能模式"| SR["Vane-SmartRouter (127.0.0.1:ephemeral)"]

    subgraph SmartRouterPipe["Smart Router 决策管线"]
        SR --> P1["1. 用户永久覆盖表"]
        P1 --> P2["2. JS 脚本 onRoute(ctx) (50ms 熔断)"]
        P2 --> P3["3. 本地分级学习缓存"]
        P3 --> P4["4. DNS 防污染快判 + 300ms 错峰竞速"]
    end

    P4 -->|"直连胜出 (防回环出口)"| Direct2["真实物理网卡 DIRECT"]
    P4 -->|"代理胜出 / 阻断"| Relay["mihomo 专用直通 Listener (proxy: Vane-Proxy)"]
    Relay -->|"跳过 rules 引擎防死循环"| ProxyOut["代理节点出站"]
```

---

## 4. 六大核心模块详细技术规范与避坑红线

### 4.1 模块 1：`mihomo` 托管与干净配置生成器 (`core/mihomo`)

#### 绝对红线
- 导入任何外部订阅时，**只提取节点列表（`proxies`）及可选分组名**，**彻底丢弃机场自带的 `dns`、`tun`、`rules`、`rule-providers`、`script` 段**，全部由 `config_gen.go` 统一生成干净的 `runtime.yaml`。
- `mode` 字段**永远固定为 `rule`**，任何时候禁止修改为 `global` 或 `direct`。
- **严禁**生成全局 `AND,((NETWORK,UDP),(DST-PORT,443)),REJECT` 规则，保障现代 QUIC 隧道（如 `cloudflared`）畅通。

#### DNS 与 TUN 硬性配置要求
- **TUN 配置**：
  - `tun.enable`: 按当前接管模式动态开关
  - `tun.auto-route: true`、`tun.auto-detect-interface: true`、`tun.strict-route: true`
  - `tun.route-exclude-address` **必须默认排除以下所有网段**，并合并所有已启用守护条目的 `excludeCIDRs`：
    - `10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`（RFC1918 私网）
    - `100.64.0.0/10`（CGNAT / Tailscale / ZeroTier / 新兴虚拟组网常用段）
    - `127.0.0.0/8`、`169.254.0.0/16`、`224.0.0.0/4`、`fc00::/7`、`fe80::/10`
- **DNS 配置**：
  - `dns.enhanced-mode: fake-ip`
  - `dns.fake-ip-filter` 必须合并：基础排除（`*.lan`, `*.local`, `localhost.ptlogin2.qq.com`, `time.*.com`, `ntp.*.com` 等）+ **所有已启用隧道守护条目的 `fakeIpBypassDomains`**（如 `+.argotunnel.com`, `+.cfargotunnel.com`, `+.cloudflare.com`, `+.tailscale.com`, `+.zerotier.com`）。

#### 专用回送直通 Listener（防死循环关键设计）
为防止 Smart Router 决定走代理时把流量送回 `mihomo` 又再次命中 `MATCH` 造成死循环，必须在 `runtime.yaml` 的 `listeners` 段配置专用内部直通端口：
```yaml
listeners:
  - name: vane-proxy-relay
    type: socks
    port: <ephemeral_relay_port>
    listen: 127.0.0.1
    proxy: Vane-Proxy   # mihomo 原生特性：直接绑定策略组，彻底跳过 rules 引擎
```
若用户 JS 脚本返回自定义地区策略组（如 `"PROXY:US"`），`config_gen.go` 应支持为已存在的地区策略组自动生成或按需复用对应的直通 Listener（或在 Smart Router 中通过 `mihomo` 专用入站路由）。

#### 规则三层严格顺序
```yaml
rules:
  # === 第 1 层：永不失效置顶守护 ===
  - PROCESS-NAME,Vane.exe,DIRECT           # 防 Smart Router 自身回环（Linux 为 vane / vane-daemon）
  - PROCESS-NAME,cloudflared.exe,DIRECT    # 动态展开所有启用的守护进程
  - IP-CIDR,127.0.0.0/8,DIRECT,no-resolve
  - IP-CIDR,10.0.0.0/8,DIRECT,no-resolve
  - IP-CIDR,172.16.0.0/12,DIRECT,no-resolve
  - IP-CIDR,192.168.0.0/16,DIRECT,no-resolve
  - IP-CIDR,100.64.0.0/10,DIRECT,no-resolve

  # === 第 2 层：用户永久锁定表（覆盖一切规则与学习缓存） ===
  # 例如：- DOMAIN-SUFFIX,amazon.com,Vane-Proxy

  # === 第 3 层：受三档开关控制的业务层 ===
  - GEOSITE,cn,Vane-Domestic
  - GEOIP,CN,Vane-Domestic,no-resolve
  - GEOSITE,geolocation-!cn,Vane-Overseas
  - MATCH,Vane-Fallback
```

---

### 4.2 模块 2：三档模式毫秒热切与精准断连 (`core/mode`)

在 `runtime.yaml` 中定义 3 个内部 `select` 策略组：`Vane-Domestic`、`Vane-Overseas`、`Vane-Fallback`，并把本地 Smart Router 注册为一个出站节点 `Vane-SmartRouter`（`type: socks5`, `server: 127.0.0.1`, `port: <smart_router_port>`）。

#### 三档模式映射表
| 模式 | `Vane-Domestic` | `Vane-Overseas` | `Vane-Fallback` | 效果说明 |
| :--- | :--- | :--- | :--- | :--- |
| **智能模式 (`smart`)** | `DIRECT` | `Vane-Proxy` | `Vane-SmartRouter` *(可选子开关切为 `Vane-Proxy` 实现纯净海外模式)* | 国内直连，已知海外走代理，未知交 Smart Router 脚本/错峰竞速 |
| **全局代理 (`global`)** | `Vane-Proxy` | `Vane-Proxy` | `Vane-Proxy` | 除第 1 层隧道/局域网外 **100% 走代理**，美区页面与子资源全走代理 IP |
| **全局直连 (`direct`)** | `DIRECT` | `DIRECT` | `DIRECT` | 全部直连，不关 TUN、不刷系统路由、随时秒切回来 |

#### 热切执行逻辑（必须 < 100ms 完成）
1. 并发调用 3 次 `mihomo` API：`PUT /proxies/Vane-Domestic`、`PUT /proxies/Vane-Overseas`、`PUT /proxies/Vane-Fallback`（**严禁重载配置、严禁重启 TUN**）。
2. 立即调用 `GET /connections` 获取全部活跃连接：
   - 过滤：若连接的 `metadata.process`（不区分大小写，兼容 `.exe` 后缀）命中**已启用隧道守护进程列表**或 `vane` 自身进程，**必须保留不断开**。
   - 断连：对其余全部普通连接并发调用 `DELETE /connections/{id}`，强制浏览器/应用丢弃旧 Keep-Alive 复用连接，确保 1 秒内刷新即生效。

---

### 4.3 模块 3：隧道与进程守护系统 (`core/guard`)

#### 内置预设清单规范 (`assets/presets/tunnel_guard.json`)
支持离线内置与后续热更新，JSON Schema 示例：
```json
[
  {
    "id": "cloudflare-tunnel",
    "name": "Cloudflare Tunnel",
    "category": "tunnel",
    "enabledByDefault": true,
    "processes": {
      "windows": ["cloudflared.exe"],
      "linux": ["cloudflared"]
    },
    "fakeIpBypassDomains": [
      "+.argotunnel.com",
      "+.cfargotunnel.com",
      "+.cloudflare.com"
    ],
    "excludeCIDRs": []
  },
  {
    "id": "tailscale",
    "name": "Tailscale",
    "category": "mesh",
    "enabledByDefault": true,
    "processes": {
      "windows": ["tailscaled.exe", "tailscale-ipn.exe"],
      "linux": ["tailscaled"]
    },
    "fakeIpBypassDomains": ["+.tailscale.com", "+.tailscale.io"],
    "excludeCIDRs": ["100.64.0.0/10"]
  }
]
```

#### 必须内置的 3 大类默认守护清单
- **内网穿透 (`tunnel`)**：`cloudflared`、`frpc` / `frps`、`ngrok`、`bore`、`rathole`、`chisel`
- **虚拟组网 (`mesh`)**：`tailscaled`、`zerotier-one`、`wireguard`、`easytier`、`tinc`
- **远程与同步 (`remote`)**：`rustdesk`、`syncthing`、`sshd`

#### 动态选择进程放行功能
- 提供 `GET /api/processes` 接口，使用 `gopsutil` 获取当前系统运行中进程，按进程名去重，返回字段：`name`、`exePath`、`pidCount`、`isGuarded`，支持关键词搜索。
- 用户在 UI 勾选某进程（并可选填写附加 `fakeIpBypassDomains` 与 `excludeCIDRs`）加入自定义守护后，写入持久化存储并触发 `mihomo` 增量配置更新（尽量保持 TUN 不重建），立即享有第 1 层最高优先级保护。

---

### 4.4 模块 4：Smart Router + 错峰竞速 + JS 脚本引擎 (`core/router` & `core/script`)

#### 1. 防回环硬性保证（至关重要）
Smart Router 自己发起的直连探测与转发流量，绝对禁止再被 TUN 抓回 `mihomo`：
- **Windows**：
  1. `Vane.exe` / `vane-daemon.exe` 强制置顶在 `mihomo` 第 1 层 `PROCESS-NAME,...,DIRECT`；
  2. 同时在 Dialer 中支持绑定当前默认物理出口网卡（排除 Wintun 虚拟网卡）。
- **Linux**：
  1. Dialer 的 `net.Dialer.Control` 中调用 `syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_MARK, mark)`，与 `mihomo` 的 `routing-mark` 协同豁免；
  2. 同时写入第 1 层 `PROCESS-NAME` 白名单做双保险。

#### 2. 完整请求决策管线（严格按 1 → 4 顺序）
1. **用户永久覆盖表**：先精确匹配 `host`，再匹配根域名（eTLD+1），命中则直接执行 `DIRECT` / `PROXY` / 指定组。
2. **用户 JS 脚本钩子 (`core/script`)**：
   - 约定入口：`function onRoute(ctx) { ... }`
   - `ctx` 只读属性：
     - `host` (`string`)：目标域名或 IP
     - `port` (`int`)：目标端口
     - `protocol` (`string`)：`"tcp"` 或 `"udp"`
     - `process` (`string`)：来源进程名（若可获取）
     - `ip` (`string`)：解析后的 IP（若可用）
     - `geoip` (`string`)：2 位国家代码（如 `"CN"`, `"US"`）
   - 注入只读工具对象 `utils`：`utils.matchDomain(host, suffix)`、`utils.isPrivateIP(ip)`。
   - 合法返回值：`"DIRECT"` | `"PROXY"` | `"PROXY:<GroupName>"` | `"REJECT"` | `"AUTO"`（交由后续自动探测）。
   - **安全与性能红线**：
     - 使用 `goja.Runtime` 隔离对象池，严禁暴露文件系统、网络、环境变量、命令执行能力；
     - 每次调用启动独立计时器，超过 **50ms** 调用 `vm.Interrupt("timeout")` 硬熔断；
     - 任何语法错误、运行时异常、返回值非法或超时，**自动降级为 `"AUTO"`** 并记录告警日志，绝不阻塞连接或引发主进程 panic。
3. **本地分级学习缓存查询**：查询 `host`（或 eTLD+1）未过期的缓存条目，命中直接转发。
4. **DNS 防污染快判 + 错峰竞速（Staggered Racing）**：
   - **Step 0 — DNS 快判**：并行查询国内快速 DNS（如 `223.5.5.5`）与可信 DoH（经代理通道）。若国内 DNS 返回已知黑洞/污染段、私网地址或明显异常，0ms 直接判定 `PROXY` 并写入 7 天缓存。
   - **Step 1 — `t = 0ms` 直连探测 + 首包缓存重放**：
     - 使用目标真实 IP 发起直连 TCP 连接；
     - **关键防误判（TLS/HTTPS）**：收到客户端发来的首包（如 `TLS ClientHello`）时先缓存在内存缓冲中（上限如 16KB），发往直连侧并校验是否收到合法 `TLS ServerHello`（不能只看 TCP 三次握手成功！）；普通非 TLS 流量验证 TCP 建连成功。
   - **Step 2 — 提前失败秒切**：若在阈值内直连返回 `TCP RST`、`Connection Refused`、`TLS Alert` 或连接异常 EOF，**不等超时，0ms 立即拉起代理通道**（连接 `mihomo` 专用直通 Listener），将缓存的客户端首包原样重放过去。
   - **Step 3 — `t = 300ms`（可配置 150~600ms）错峰并发竞速**：
     - 若直连超过 300ms 仍未完成有效握手，**不取消直连**，并发拉起代理通道并重放首包；
     - 两路竞速，谁先完成有效握手就接管后续双向 `io.Copy`，并立即关闭落败一方连接。
   - **Step 4 — 分级写入学习缓存**：
     - 直连胜出 → 写入 `DIRECT`，TTL = **24 小时**；
     - 明确阻断（DNS 污染 / RST / TLS 异常）→ 写入 `PROXY`，TTL = **7 天**；
     - 仅因超时落入代理（可能是国内站点临时抽风）→ 写入 `PROXY`，TTL = **30 分钟**。

---

### 4.5 模块 5：多格式纯本地订阅引擎 (`core/sub`)

- **严禁**调用任何第三方远程订阅转换接口，所有解析 100% 在本地 Go 代码完成。
- 必须支持的 5 类输入源：
  1. **Clash / mihomo YAML**：完整提取 `proxies` 中所有 `mihomo` 原生支持协议（VLESS Reality/XTLS、VMess、Trojan、SS/SS2022、Hysteria2、TUIC、WireGuard、AnyTLS 等）。
  2. **Base64 通用订阅**（V2RayN / Shadowrocket 常见格式）：自动 Base64 解码并逐行解析节点 URI。
  3. **单条/多条分享链接直接粘贴**：支持 `vless://`、`vmess://`、`trojan://`、`ss://`、`hysteria2://` / `hy2://`、`tuic://`、`socks://`、`http://`。
  4. **sing-box JSON**：解析 `outbounds` 数组中常见代理类型并映射为 `mihomo` proxy 配置。
  5. **WireGuard `.conf` 文件**：解析 `[Interface]` 与 `[Peer]` 生成 `mihomo` WireGuard 节点。
- **元数据与多订阅管理**：
  - 自动解析订阅响应头 `Subscription-Userinfo`（`upload`、`download`、`total`、`expire`）。
  - 支持同时添加多个订阅与自建节点池、自动去重命名、手动/定时刷新、调用 `mihomo` `/proxies/{name}/delay` 进行延迟测速。

---

### 4.6 模块 6：跨平台接管层与极简桌面 UI (`core/platform` & `frontend`)

#### 接管模式三选一（严格互斥）
1. **仅本地端口 (`port_only`)**：仅在 `127.0.0.1:7890`（可改端口、可选 `allow-lan`）提供 HTTP/SOCKS5 混合代理；确保系统代理关闭、TUN 关闭。
2. **系统代理 (`system_proxy`)**：自动关闭 TUN；Windows 写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`（`ProxyEnable`、`ProxyServer`、`ProxyOverride`）并调用 WinInet `InternetSetOption` 立刻广播生效；Linux 检测桌面环境调用 `gsettings` (GNOME) 或 `kwriteconfig5/6` (KDE)。
3. **虚拟网卡 (`tun`)**：自动关闭系统代理防双重接管，开启 `mihomo` TUN；Windows 通过轻量系统服务或 UAC 提权运行；Linux 提供一键提权按钮执行 `pkexec setcap cap_net_admin,cap_net_bind_service=+ep <mihomo_path>`（授权一次，后续普通用户免密启停 TUN）。

#### 异常退出防断网机制
- 捕获 `SIGINT`、`SIGTERM` 及托盘退出信号，退出前**强制恢复修改前的系统代理原始状态**。
- 在本地存储写入“系统代理接管脏标记”（dirty flag），若上次因强杀/蓝屏异常退出导致脏标记残留，下次启动时自动检测并清理死代理。

#### 极简桌面 UI（严格限制为 5 个视图，拒绝臃肿菜单）
1. **首页**：超大三档热切开关（智能 / 全局代理 / 全局直连）+ 接管模式三选一（仅本地端口 / 系统代理 / 虚拟网卡）+ 当前节点快速切换 + 隧道守护绿灯指示 + 实时上下行速率。
2. **节点与订阅**：添加订阅（URL / 粘贴分享链接 / 导入文件）、多订阅流量与到期进度条、一键测速与选节点。
3. **隧道守护**：内置预设通道一键开关列表 + 「从运行中进程添加」弹窗（支持搜索、可选填排除域名）+ 自定义守护列表管理。
4. **智能分流与脚本**：最近自动学习域名实时流（展示域名、判定结果、耗时、原因，支持一键锁定为永久直连/代理并断旧连）+ 极简 JS 脚本编辑器（含默认注释模板 + 「输入域名试运行」按钮即时显示脚本返回值与耗时）。
5. **设置**：代理端口、允许局域网、错峰竞速超时阈值（ms）、智能模式兜底策略（自动测直连 vs 纯净海外直走代理）、TUN 提权状态、开机自启、日志查看与导出。

#### 托盘驻留零 UI 内存优化
- 点击主窗口关闭按钮（`X`）时，默认**不退出程序，且直接销毁/卸载 WebView 视图**，仅保留 Go Core 与系统托盘图标（右键托盘可直接切换三档模式与退出）。
- 左键点击/双击托盘图标时按需重建窗口，呈现延迟 **< 300ms**。

---

## 5. 分阶段开发实施步骤（Milestones M1 ~ M5）

| 阶段 | 目标名称 | 核心交付内容 | 阶段自检点 |
| :--- | :--- | :--- | :--- |
| **M1** | **核心底座与隧道守护验证** | 搭建项目脚手架；`mihomo` Sidecar 启停与健康监测；`config_gen.go` 干净配置生成；内置 `tunnel_guard.json`；三档策略组热切 + 精准断连；本地 HTTP API | 无头模式下开启 TUN，跑 `cloudflared tunnel` 连续切模式 10 次 0 断连 |
| **M2** | **全格式订阅与双端接管层** | 实现 5 类本地订阅解析器 + `Subscription-Userinfo` 解析；实现 Windows/Linux `Platform` 接口（系统代理、TUN 提权、防回环、崩溃脏标记清理） | 5 种订阅格式单测全绿；Win/Linux 系统代理开启与强杀恢复验证通过 |
| **M3** | **Smart Router 与 JS 脚本引擎** | 本地 SOCKS5 兜底网关；防回环验证；DNS 防污染快判；TLS 首包缓存重放 + 300ms 错峰竞速；分级学习缓存；`goja` 50ms 熔断沙箱与试运行 API | 模拟丢包黑洞站 < 650ms 无感打开；死循环脚本 50ms 内熔断不卡死 |
| **M4** | **极简统一 UI 与内存优化** | Wails + React/Tailwind 5 个页面完整联调；运行中进程选择器；学习流一键锁定纠偏；关闭窗口销毁 WebView 仅留托盘 | 托盘静置内存 <= 85MB；Win/Linux 界面视觉与交互完全一致 |
| **M5** | **双端打包、CI 与验收交付** | 配置 GitHub Actions 自动产出 Windows (`.exe`/安装包)、Linux (`.AppImage`/`.deb`) 与无头版 `vane-daemon`；补齐单元测试与验收录屏/日志 | `go test -race ./...` 100% 通过；7 大类 AC 全部自检 Pass |

---

## 6. 最终硬性验收标准（Acceptance Criteria）

开发完成后，验收方将按以下 **7 大类硬性标准** 逐项打钩验收。标注 **[一票否决]** 的项目只要任意一项不达标，即判定为验收不通过，需返工修复后重验。

| 编号 | 验收大类 | 测试场景与操作步骤 | 硬性通过标准 (Pass Criteria) | 级别 |
| :--- | :--- | :--- | :--- | :--- |
| **AC-01** | **隧道零打断验收** | 本机运行 `cloudflared tunnel` 暴露本地 HTTP 服务，外部机器每 1 秒持续请求探活 60 秒；期间 Vane 开启 **TUN 模式**，并在「智能 → 全局代理 → 全局直连 → 智能」连续来回切换 **10 次**。 | 1. 外部 60 次探活成功率 **100%**（0 超时、0 个 502/503）；<br>2. `cloudflared` 日志无断线重连记录；<br>3. `*.argotunnel.com` 解析为真实 IP 而非 Fake-IP。 | **一票否决** |
| **AC-02** | **三档秒切与免重启验收** | 浏览器打开 IP 检测页（如 `ipinfo.io` / `ifconfig.me`）及模拟美区业务站，从「智能/直连」点击切至「全局代理」后 1 秒内刷新页面。 | 1. 模式切换 API 耗时 **< 100ms**；<br>2. `mihomo` 日志无重载配置、无 TUN 重建记录；<br>3. 旧普通连接被精准踢断，同时 `cloudflared` 连接未被断开；<br>4. 刷新后 **100%** 立即显示代理节点出口 IP。 | **一票否决** |
| **AC-03** | **动态添加新通道守护** | 启动一个不在 `tunnel_guard.json` 预设列表中的自定义测试程序（如改名为 `my-custom-tunnel.exe` 的请求工具），在 UI「隧道守护」的运行中进程列表中搜索勾选添加；随后在 **TUN + 全局代理** 下测试该进程与浏览器的出口 IP。 | 1. 该自定义进程出站始终为本地真实直连 IP；<br>2. 同机浏览器出站为代理节点 IP；<br>3. 两者完全隔离，添加后无需手动重启软件即生效。 | 必过项 |
| **AC-04** | **Smart Router 错峰竞速与防死循环** | 在智能模式下分别测试 4 种场景：<br>A. 未知可直连网站；<br>B. 未知黑洞丢包站点（用本机防火墙丢包或屏蔽域模拟）；<br>C. TCP 通但 TLS SNI 被 RST 站点；<br>D. 在 UI 学习流中点击一键锁定某域名为代理/直连。 | 1. 场景 A：首包额外延迟 **< 100ms**，走直连并写入 24h 缓存；<br>2. 场景 B：首次访问无需刷新，总握手建连耗时 **< 650ms** 自动无感落入代理打开，日志无任何路由回环死循环；<br>3. 场景 C：收到 RST 后不等 300ms 立即切代理打开，写入 7d 代理缓存；<br>4. 场景 D：点击锁定后立即写入最高优先级覆盖表、踢断旧连并生效。 | **一票否决** |
| **AC-05** | **JS 脚本扩展与安全熔断** | 1. 编写脚本 `if (ctx.host.endsWith("amazon.com")) return "PROXY"` 并测试；<br>2. 编写恶意死循环脚本 `function onRoute(ctx) { while(true){} }` 并发起请求；<br>3. 尝试在脚本中调用文件读写或系统命令。 | 1. 正常脚本 100% 命中生效，试运行按钮可即时验证；<br>2. 死循环脚本在 **50ms 内** 被硬熔断并自动降级，主进程不卡死、不崩溃、CPU 不飙升，日志有明确超时记录；<br>3. 沙箱拒绝一切文件/系统危险调用。 | 必过项 |
| **AC-06** | **全格式本地订阅与配置洁净** | 依次导入：① 故意夹带 `REJECT UDP 443` 与脏 `dns` 段的 Clash YAML、② Base64 V2Ray 订阅、③ 单条 `vless://` + `hysteria2://` 分享链接、④ sing-box JSON、⑤ WireGuard `.conf`。 | 1. 5 种格式 **100%** 本地解析成功并能正常连通节点；<br>2. 抓包确认解析过程无任何第三方远程订阅转换域名请求；<br>3. 检查生成的 `runtime.yaml`，确认不含机场夹带的脏规则、脏 DNS 与 UDP 443 拦截规则。 | 必过项 |
| **AC-07** | **跨平台一致、防断网与性能指标** | 1. Windows 11 与 Linux (Ubuntu 22.04/24.04) 使用同一份源码编译运行并比对代码与 UI；<br>2. 开启「系统代理」后分别执行正常退出与强杀（`taskkill /F` / `kill -9`）后重开；<br>3. 监测托盘静置 5 分钟与开窗操作时的内存与 CPU；<br>4. 运行全部 Go 单元测试。 | 1. 双端 UI 一致，代码审计确认 `core/` 下无平台逻辑重写（仅 `core/platform/*_{windows,linux}.go` 存在系统适配）；<br>2. 正常退出或强杀重开后，系统代理均被恢复干净，**绝不遗留死代理**；<br>3. 缩托盘静置 5 分钟总内存（`vane` + `mihomo`）**<= 85 MB**，开窗操作 **<= 160 MB**，空闲 CPU **< 1%**；<br>4. `go test -race ./...` **100% 通过**（必须覆盖订阅解析、配置生成、脚本 50ms 熔断、错峰竞速状态机、学习缓存 TTL）。 | **一票否决** |

---

## 7. 开发交付物与验收提交流程

开发方在申请最终验收时，必须一次性提交以下全部交付物：
1. **完整 Git 代码仓库**：包含清晰规范的 Commit 历史与 `README.md`（本地构建与运行指引）。
2. **双端构建产物与 CI 配置**：Windows 安装包/绿色版、Linux `.AppImage`/`.deb`、无头版 `vane-daemon`，以及可复现运行的 `.github/workflows/release.yml`。
3. **单元测试报告**：`go test -v -race ./...` 的完整执行日志。
4. **实机验收证据包**：针对 **AC-01（隧道 10 次热切 0 断连）**、**AC-02（秒切 IP 生效）**、**AC-04（黑洞站错峰无感打开）**、**AC-05（死循环脚本 50ms 熔断）** 的实机录屏或完整终端/日志证据。
5. **自检表**：逐项勾选本规格书第 6 章 AC-01 ~ AC-07 的自测结果说明。
