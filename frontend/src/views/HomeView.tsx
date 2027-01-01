import React, { useEffect, useState } from 'react'
import {
  api,
  formatBytes,
  Mode,
  MODE_LABEL,
  NodeInfo,
  Status,
  SwitchResult,
  Takeover,
  TAKEOVER_LABEL,
} from '../api'
import { Badge, Card, Icon, IconName, Spinner } from '../components/ui'
import type { Notify, ViewKey } from '../App'

const MODES: {
  key: Mode
  title: string
  desc: string
  tags: string[]
  icon: IconName
  active: string
  iconActive: string
  dot: string
}[] = [
  {
    key: 'smart',
    title: '智能模式',
    desc: '国内直连，已知海外走代理；未命中规则的域名交由脚本与错峰竞速智能决策。',
    tags: ['国内直连', '海外代理', '未知流量竞速'],
    icon: 'sparkles',
    active:
      'border-sky-400/45 bg-gradient-to-br from-sky-400/[0.14] via-sky-400/[0.04] to-transparent shadow-[0_0_0_1px_rgba(56,189,248,0.12),0_24px_48px_-30px_rgba(56,189,248,0.75)]',
    iconActive: 'bg-sky-400/20 text-sky-200',
    dot: 'bg-sky-400',
  },
  {
    key: 'global',
    title: '全局代理',
    desc: '除守护进程与局域网外，所有流量都经代理节点转发，页面与子资源共用同一出口。',
    tags: ['除守护外全代理', '子资源同出口'],
    icon: 'globe',
    active:
      'border-violet-400/45 bg-gradient-to-br from-violet-400/[0.14] via-violet-400/[0.04] to-transparent shadow-[0_0_0_1px_rgba(167,139,250,0.12),0_24px_48px_-30px_rgba(167,139,250,0.75)]',
    iconActive: 'bg-violet-400/20 text-violet-200',
    dot: 'bg-violet-400',
  },
  {
    key: 'direct',
    title: '全局直连',
    desc: '所有流量直接访问；不关闭 TUN、不重置路由，可随时毫秒级切回其他模式。',
    tags: ['全部直连', '保留 TUN', '随时秒切'],
    icon: 'zap',
    active:
      'border-emerald-400/45 bg-gradient-to-br from-emerald-400/[0.14] via-emerald-400/[0.04] to-transparent shadow-[0_0_0_1px_rgba(52,211,153,0.12),0_24px_48px_-30px_rgba(52,211,153,0.7)]',
    iconActive: 'bg-emerald-400/20 text-emerald-200',
    dot: 'bg-emerald-400',
  },
]

const TAKEOVERS: { key: Takeover; title: string; desc: string; icon: IconName }[] = [
  { key: 'port_only', title: '仅本地端口', desc: '在 127.0.0.1 提供混合代理端口，不修改任何系统设置。', icon: 'terminal' },
  { key: 'system_proxy', title: '系统代理', desc: '写入系统代理并立即生效，同时自动关闭 TUN，避免双重接管。', icon: 'globe' },
  { key: 'tun', title: '虚拟网卡 TUN', desc: '接管全部系统流量，自动关闭系统代理，适合全局与游戏场景。', icon: 'shield' },
]

export default function HomeView({
  status,
  traffic,
  history,
  notify,
  refresh,
  onNavigate,
}: {
  status: Status
  traffic: { up: number; down: number }
  history: { up: number[]; down: number[] }
  notify: Notify
  refresh: () => Promise<void>
  onNavigate: (v: ViewKey) => void
}) {
  const [busyMode, setBusyMode] = useState<Mode | null>(null)
  const [busyTakeover, setBusyTakeover] = useState<Takeover | null>(null)
  const [elevating, setElevating] = useState(false)
  const [nodes, setNodes] = useState<NodeInfo[]>([])
  const [nodeBusy, setNodeBusy] = useState(false)

  useEffect(() => {
    api<NodeInfo[]>('/api/nodes')
      .then((n) => setNodes(Array.isArray(n) ? n : []))
      .catch(() => {})
  }, [status.settings.selectedNode, status.settings.mixedPort])

  const switchMode = async (mode: Mode) => {
    if (busyMode || mode === status.mode) return
    setBusyMode(mode)
    try {
      const res = await api<SwitchResult>('/api/mode', { method: 'PUT', body: { mode } })
      const connPart =
        res.closed || res.kept
          ? ` · 清理 ${res.closed} 条旧连接${res.kept ? `，保留 ${res.kept} 条守护连接` : ''}`
          : ''
      notify(`已切换为${MODE_LABEL[mode]} · ${res.elapsedMs.toFixed(0)}ms${connPart}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '模式切换失败', 'error')
    } finally {
      setBusyMode(null)
    }
  }

  const switchTakeover = async (t: Takeover) => {
    if (busyTakeover || t === status.takeover) return
    setBusyTakeover(t)
    try {
      await api('/api/takeover', { method: 'PUT', body: { takeover: t } })
      notify(`接管方式已切换为「${TAKEOVER_LABEL[t]}」`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '接管方式切换失败', 'error')
    } finally {
      setBusyTakeover(null)
    }
  }

  const elevate = async (ev?: React.MouseEvent) => {
    ev?.stopPropagation()
    if (elevating) return
    setElevating(true)
    try {
      if (status.platform === 'linux') {
        await api('/api/tun/grant', { method: 'POST' })
        notify('已授予 mihomo TUN 能力', 'success')
      } else {
        await api('/api/elevate', { method: 'POST' })
        notify('已请求管理员权限，请在弹出的 UAC 窗口中确认', 'success')
      }
      await refresh()
    } catch (e: any) {
      notify(e?.message || '提权失败', 'error')
    } finally {
      setElevating(false)
    }
  }

  const selectNode = async (name: string) => {
    if (!name || name === status.selectedNode || nodeBusy) return
    setNodeBusy(true)
    try {
      await api('/api/node', { method: 'PUT', body: { name } })
      notify(`当前节点已切换为 ${name}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '节点切换失败', 'error')
    } finally {
      setNodeBusy(false)
    }
  }

  const guardActive = status.guard.enabledPresets + status.guard.customs > 0
  const kernelOK = status.kernel.running && status.kernel.healthy
  const fallbackLabel =
    status.mode === 'direct'
      ? 'DIRECT'
      : status.mode === 'global' || status.settings.smartFallbackProxy
        ? 'Vane-Proxy'
        : 'Vane-SmartRouter'
  const modeSummary =
    status.mode === 'smart'
      ? status.settings.smartFallbackProxy
        ? '未知流量将直接交给代理节点（纯净海外直出）。'
        : '未知流量将依次经过 JS 脚本、学习缓存与 DNS 检测，再以错峰竞速决定直连或代理。'
      : status.mode === 'global'
        ? '守护进程与局域网保持直连，其余流量全部使用当前节点。'
        : '所有流量直接访问，TUN 保持开启，随时可以秒切回来。'

  const currentMode = MODES.find((m) => m.key === status.mode) || MODES[0]

  return (
    <div className="space-y-6">
      {/* ---- Three-way hot switch ---- */}
      <section className="card p-5 md:p-6">
        <div className="mb-4 flex flex-wrap items-start justify-between gap-3">
          <div>
            <div className="eyebrow mb-1.5">Routing Mode</div>
            <h3 className="text-base font-semibold tracking-tight text-white">三档模式 · 毫秒热切</h3>
            <p className="mt-1.5 text-xs leading-relaxed text-slate-400">
              切换只调整策略组路由并清理旧连接，全程不重启内核、不重建 TUN，隧道与守护进程连接不中断。
            </p>
          </div>
          <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-400/20 bg-emerald-400/[0.08] px-2.5 py-1 text-[11px] text-emerald-200">
            <span className={`h-1.5 w-1.5 rounded-full ${currentMode.dot}`} />
            {MODE_LABEL[status.mode] || status.mode}
          </span>
        </div>

        <div className="grid gap-3 md:grid-cols-3">
          {MODES.map((m) => {
            const active = status.mode === m.key
            return (
              <button
                key={m.key}
                disabled={!!busyMode}
                onClick={() => switchMode(m.key)}
                className={`group relative overflow-hidden rounded-2xl border p-4 text-left transition-all duration-200 disabled:cursor-wait md:p-5 ${
                  active ? m.active : 'border-white/[0.06] bg-white/[0.015] hover:border-white/[0.15] hover:bg-white/[0.035]'
                }`}
              >
                <div className="flex items-start justify-between">
                  <div
                    className={`flex h-10 w-10 items-center justify-center rounded-xl transition-colors ${
                      active ? m.iconActive : 'bg-white/[0.04] text-slate-400 group-hover:text-slate-200'
                    }`}
                  >
                    {busyMode === m.key ? <Spinner className="h-5 w-5" /> : <Icon name={m.icon} className="h-5 w-5" />}
                  </div>
                  {active ? (
                    <span className="inline-flex items-center gap-1.5 rounded-full bg-white/[0.06] px-2 py-0.5 text-[10px] font-medium text-emerald-200">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-400 pulse-dot" />
                      当前生效
                    </span>
                  ) : (
                    <span className="rounded-full border border-white/[0.07] px-2 py-0.5 text-[10px] text-slate-500 opacity-0 transition group-hover:opacity-100">
                      点击切换
                    </span>
                  )}
                </div>
                <div className="mt-3.5 flex items-baseline gap-2">
                  <span className="text-[17px] font-semibold tracking-tight text-white">{m.title}</span>
                </div>
                <p className="mt-1.5 min-h-[40px] text-xs leading-relaxed text-slate-400">{m.desc}</p>
                <div className="mt-3 flex flex-wrap gap-1.5">
                  {m.tags.map((t) => (
                    <span
                      key={t}
                      className={`rounded-md px-1.5 py-0.5 text-[10px] ${
                        active ? 'bg-white/[0.08] text-slate-200' : 'bg-white/[0.035] text-slate-500'
                      }`}
                    >
                      {t}
                    </span>
                  ))}
                </div>
              </button>
            )
          })}
        </div>

        <div className="mt-4 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-white/[0.05] bg-white/[0.02] px-3.5 py-2.5 text-xs">
          <span className="flex items-center gap-2 text-slate-400">
            <Icon name="info" className="h-3.5 w-3.5 shrink-0 text-sky-300/80" />
            {modeSummary}
          </span>
          {status.mode === 'smart' && (
            <button onClick={() => onNavigate('settings')} className="shrink-0 text-[11px] font-medium text-sky-300 hover:text-sky-200">
              竞速阈值 {status.settings.staggerMs}ms · 去调整 →
            </button>
          )}
        </div>
      </section>

      {nodes.length === 0 && (
        <div className="card flex flex-wrap items-center justify-between gap-4 border-sky-400/20 bg-gradient-to-r from-sky-400/[0.09] via-sky-400/[0.03] to-transparent px-5 py-4">
          <div className="flex items-center gap-3.5">
            <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-sky-400/15 text-sky-200">
              <Icon name="nodes" className="h-5 w-5" />
            </div>
            <div>
              <div className="text-sm font-semibold text-white">还没有可用节点</div>
              <div className="mt-0.5 text-xs leading-relaxed text-slate-400">
                添加订阅链接、粘贴分享链接或导入订阅文件，Vane 会在本地完成解析与去重。
              </div>
            </div>
          </div>
          <button className="btn-primary btn-sm" onClick={() => onNavigate('nodes')}>
            添加订阅 <Icon name="arrowRight" className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      <div className="grid gap-6 xl:grid-cols-3">
        {/* ---- Left column ---- */}
        <div className="space-y-6 xl:col-span-2">
          <Card
            eyebrow="Takeover"
            title="接管方式 · 三选一严格互斥"
            subtitle="仅本地端口 / 系统代理 / 虚拟网卡 TUN 互不叠加，避免双重接管。"
            right={
              <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-400/20 bg-amber-400/[0.08] px-2.5 py-1 text-[11px] text-amber-200">
                {TAKEOVER_LABEL[status.takeover]}
              </span>
            }
          >
            <div className="grid gap-3 md:grid-cols-3">
              {TAKEOVERS.map((t) => {
                const active = status.takeover === t.key
                return (
                  <button
                    key={t.key}
                    disabled={!!busyTakeover}
                    onClick={() => switchTakeover(t.key)}
                    className={`group relative rounded-2xl border p-4 text-left transition-all duration-200 disabled:cursor-wait ${
                      active
                        ? 'border-amber-400/45 bg-gradient-to-br from-amber-400/[0.12] via-amber-400/[0.03] to-transparent'
                        : 'border-white/[0.06] bg-white/[0.015] hover:border-white/[0.15] hover:bg-white/[0.035]'
                    }`}
                  >
                    <div className="flex items-center justify-between">
                      <div
                        className={`flex h-9 w-9 items-center justify-center rounded-xl ${
                          active ? 'bg-amber-400/15 text-amber-200' : 'bg-white/[0.04] text-slate-400 group-hover:text-slate-200'
                        }`}
                      >
                        <Icon name={t.icon} className="h-[18px] w-[18px]" />
                      </div>
                      {busyTakeover === t.key ? (
                        <Spinner className="h-4 w-4 text-amber-300" />
                      ) : active ? (
                        <span className="inline-flex items-center gap-1 text-[10px] font-medium text-amber-200">
                          <span className="h-1.5 w-1.5 rounded-full bg-amber-300" />
                          已启用
                        </span>
                      ) : null}
                    </div>
                    <div className="mt-3 text-sm font-semibold text-white">{t.title}</div>
                    <p className="mt-1.5 text-xs leading-relaxed text-slate-400">{t.desc}</p>
                    {t.key === 'tun' && !status.tun.ready && (
                      <div className="mt-2.5 flex items-center gap-2 text-[11px]">
                        <span className="inline-flex items-center gap-1 text-amber-300/85">
                          <Icon name="alert" className="h-3 w-3" />
                          需要管理员权限
                        </span>
                        <button
                          onClick={elevate}
                          className="font-medium text-amber-200 underline-offset-2 hover:underline"
                          disabled={elevating}
                        >
                          {status.platform === 'linux' ? '一键授权' : '去提权'}
                        </button>
                      </div>
                    )}
                  </button>
                )
              })}
            </div>

            {status.takeover === 'tun' && !status.tun.ready && (
              <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/25 bg-amber-500/[0.06] px-4 py-3">
                <div className="flex items-start gap-2 text-xs text-amber-200/90">
                  <Icon name="alert" className="mt-0.5 h-4 w-4 shrink-0" />
                  <div>
                    <div className="font-medium text-amber-100">TUN 模式需要提升权限</div>
                    <div className="mt-0.5 text-amber-200/70">{status.tun.detail}</div>
                  </div>
                </div>
                <button onClick={elevate} disabled={elevating} className="btn-ghost btn-sm border-amber-400/30 text-amber-100 hover:bg-amber-500/15">
                  {elevating ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="shield" className="h-3.5 w-3.5" />}
                  {status.platform === 'linux' ? '一键授予 TUN 权限' : '以管理员身份重启'}
                </button>
              </div>
            )}

            <div className="mt-4 grid gap-2 text-[11px] text-slate-500 sm:grid-cols-3">
              <div className="flex items-center gap-2 rounded-lg bg-white/[0.025] px-3 py-2">
                <span className={`h-1.5 w-1.5 rounded-full ${status.systemProxy.enabled ? 'bg-emerald-400' : 'bg-slate-600'}`} />
                系统代理：{status.systemProxy.enabled ? status.systemProxy.addr || '已接管' : '未启用'}
              </div>
              <div className="flex items-center gap-2 rounded-lg bg-white/[0.025] px-3 py-2">
                <span className="h-1.5 w-1.5 rounded-full bg-sky-400/80" />
                混合端口：<span className="font-mono text-slate-400">127.0.0.1:{status.settings.mixedPort}</span>
              </div>
              <div className="flex items-center gap-2 rounded-lg bg-white/[0.025] px-3 py-2">
                <span className={`h-1.5 w-1.5 rounded-full ${status.systemProxy.dirty ? 'bg-amber-400' : 'bg-slate-600'}`} />
                异常恢复：{status.systemProxy.dirty ? '检测到待恢复标记' : '状态干净'}
              </div>
            </div>
          </Card>

          <div className="grid gap-6 md:grid-cols-2">
            <Card
              eyebrow="Live Traffic"
              title="实时速率"
              right={<span className="text-[11px] text-slate-500">mihomo 实时采样</span>}
            >
              <div className="space-y-3">
                <TrafficTile label="上行" value={traffic.up} history={history.up} tone="emerald" icon="up" />
                <TrafficTile label="下行" value={traffic.down} history={history.down} tone="sky" icon="down" />
              </div>
              <div className="mt-4 space-y-1.5 text-[11px] text-slate-500">
                <div className="flex justify-between gap-2">
                  <span>混合端口</span>
                  <span className="font-mono text-slate-400">127.0.0.1:{status.settings.mixedPort}{status.settings.allowLan ? ' · 允许局域网' : ''}</span>
                </div>
                <div className="flex justify-between gap-2">
                  <span>Smart Router</span>
                  <span className="font-mono text-slate-400">{status.smartRouter.addr || '未监听'}</span>
                </div>
              </div>
            </Card>

            <Card
              eyebrow="Kernel"
              title="mihomo 内核"
              right={
                <span
                  className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] ${
                    kernelOK
                      ? 'border-emerald-400/20 bg-emerald-400/[0.08] text-emerald-200'
                      : 'border-rose-400/20 bg-rose-400/[0.08] text-rose-200'
                  }`}
                >
                  <span className={`h-1.5 w-1.5 rounded-full ${kernelOK ? 'bg-emerald-400 pulse-dot' : 'bg-rose-400'}`} />
                  {kernelOK ? '在线' : status.kernel.running ? '启动中' : '未运行'}
                </span>
              }
            >
              <div className="space-y-2 text-xs">
                <InfoRow label="版本" value={status.kernel.version || '—'} mono />
                <InfoRow label="进程 PID" value={status.kernel.pid ? String(status.kernel.pid) : '—'} mono />
                <InfoRow label="内核路径" value={status.kernel.binPath || '未找到'} mono truncate />
              </div>
              {status.kernel.lastError ? (
                <div className="mt-3 rounded-xl border border-rose-500/20 bg-rose-500/[0.06] px-3 py-2.5 text-[11px] leading-relaxed text-rose-200/90">
                  {status.kernel.lastError}
                </div>
              ) : (
                <div className="mt-3 rounded-xl border border-white/[0.05] bg-white/[0.02] px-3 py-2.5 text-[11px] leading-relaxed text-slate-500">
                  内核始终运行在 <span className="font-mono text-slate-400">mode: rule</span>，三档切换仅调整策略组，不重载配置。
                </div>
              )}
            </Card>
          </div>
        </div>

        {/* ---- Right column ---- */}
        <div className="space-y-6">
          <Card
            eyebrow="Active Node"
            title="当前节点"
            right={
              nodeBusy ? (
                <Spinner className="h-4 w-4 text-sky-300" />
              ) : (
                <button onClick={() => onNavigate('nodes')} className="text-[11px] font-medium text-sky-300 hover:text-sky-200">
                  管理节点 →
                </button>
              )
            }
          >
            {nodes.length === 0 ? (
              <div className="rounded-xl border border-dashed border-white/10 bg-white/[0.015] px-4 py-6 text-center">
                <div className="mx-auto mb-3 flex h-10 w-10 items-center justify-center rounded-xl bg-sky-400/10 text-sky-300">
                  <Icon name="nodes" className="h-5 w-5" />
                </div>
                <p className="text-sm font-medium text-slate-200">还没有可用节点</p>
                <p className="mt-1 text-xs leading-relaxed text-slate-500">添加订阅或粘贴分享链接，节点会自动出现在这里。</p>
                <button onClick={() => onNavigate('nodes')} className="btn-primary btn-sm mt-4">
                  <Icon name="plus" className="h-3.5 w-3.5" /> 添加订阅
                </button>
              </div>
            ) : (
              <>
                <div className="relative">
                  <select
                    value={status.selectedNode || ''}
                    disabled={nodeBusy}
                    onChange={(e) => selectNode(e.target.value)}
                    className="input appearance-none pr-9 font-medium"
                  >
                    {!nodes.some((n) => n.name === status.selectedNode) && (
                      <option value={status.selectedNode || ''}>{status.selectedNode || '请选择节点'}</option>
                    )}
                    {nodes.map((n) => (
                      <option key={n.name} value={n.name}>
                        {n.name}
                      </option>
                    ))}
                  </select>
                  <Icon name="chevronDown" className="pointer-events-none absolute right-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-500" />
                </div>
                {(() => {
                  const cur = nodes.find((n) => n.name === status.selectedNode)
                  return cur ? (
                    <div className="mt-3 flex items-center justify-between gap-2 rounded-xl border border-white/[0.05] bg-white/[0.025] px-3 py-2.5">
                      <div className="min-w-0">
                        <div className="truncate font-mono text-[11px] text-slate-400">{cur.server}:{cur.port}</div>
                        <div className="mt-0.5 truncate text-[11px] text-slate-500">{cur.subscriptionName}</div>
                      </div>
                      <Badge tone="sky">{(cur.type || '').toUpperCase()}</Badge>
                    </div>
                  ) : null
                })()}
              </>
            )}
          </Card>

          <Card
            eyebrow="Tunnel Guard"
            title="隧道守护"
            right={
              <span className={`inline-flex items-center gap-1.5 text-xs ${guardActive ? 'text-emerald-300' : 'text-amber-300'}`}>
                <span className={`h-2 w-2 rounded-full ${guardActive ? 'bg-emerald-400 pulse-dot' : 'bg-amber-400'}`} />
                {guardActive ? '守护中' : '未启用'}
              </span>
            }
          >
            <div className="grid grid-cols-3 gap-2 text-center">
              <StatBox value={status.guard.enabledPresets} label="启用预设" />
              <StatBox value={status.guard.customs} label="自定义" />
              <StatBox value={status.guard.processes.length} label="放行进程" />
            </div>
            <div className="mt-3.5 flex flex-wrap gap-1.5">
              {status.guard.processes.slice(0, 6).map((p) => (
                <span key={p} className="chip">
                  {p}
                </span>
              ))}
              {status.guard.processes.length > 6 && (
                <span className="px-1 py-0.5 text-[10px] text-slate-500">+{status.guard.processes.length - 6}</span>
              )}
            </div>
            <button onClick={() => onNavigate('guard')} className="btn-ghost btn-sm mt-4 w-full">
              管理守护规则 <Icon name="arrowRight" className="h-3.5 w-3.5" />
            </button>
          </Card>

          <Card eyebrow="Routing Table" title="当前分流摘要">
            <div className="space-y-2">
              <RoutingRow label="国内规则" group="Vane-Domestic" value={status.mode === 'global' ? 'Vane-Proxy' : 'DIRECT'} tone={status.mode === 'global' ? 'violet' : 'green'} />
              <RoutingRow label="海外规则" group="Vane-Overseas" value={status.mode === 'direct' ? 'DIRECT' : 'Vane-Proxy'} tone={status.mode === 'direct' ? 'green' : 'sky'} />
              <RoutingRow label="未知流量" group="Vane-Fallback" value={fallbackLabel} tone={fallbackLabel === 'DIRECT' ? 'green' : fallbackLabel === 'Vane-Proxy' ? 'sky' : 'violet'} />
            </div>
            <div className="mt-4 grid grid-cols-3 gap-1.5 text-center text-[10px] text-slate-500">
              <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-1 py-1.5 leading-tight">
                <span className="text-emerald-300/80">①</span> 守护直连
              </div>
              <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-1 py-1.5 leading-tight">
                <span className="text-sky-300/80">②</span> 锁定优先
              </div>
              <div className="rounded-lg border border-white/[0.05] bg-white/[0.02] px-1 py-1.5 leading-tight">
                <span className="text-violet-300/80">③</span> 模式路由
              </div>
            </div>
          </Card>
        </div>
      </div>
    </div>
  )
}

function InfoRow({ label, value, mono, truncate }: { label: string; value: string; mono?: boolean; truncate?: boolean }) {
  return (
    <div className="flex items-start justify-between gap-3">
      <span className="shrink-0 text-slate-500">{label}</span>
      <span
        title={value}
        className={`${truncate ? 'truncate' : 'break-all'} text-right text-slate-300 ${mono ? 'font-mono text-[11px]' : ''}`}
      >
        {value}
      </span>
    </div>
  )
}

function StatBox({ value, label }: { value: number; label: string }) {
  return (
    <div className="rounded-xl border border-white/[0.05] bg-white/[0.025] px-2 py-2.5">
      <div className="text-lg font-semibold leading-none text-white">{value}</div>
      <div className="mt-1.5 text-[10px] text-slate-500">{label}</div>
    </div>
  )
}

function RoutingRow({
  label,
  group,
  value,
  tone,
}: {
  label: string
  group: string
  value: string
  tone: 'green' | 'sky' | 'violet'
}) {
  const dot = tone === 'green' ? 'bg-emerald-400' : tone === 'sky' ? 'bg-sky-400' : 'bg-violet-400'
  const text = tone === 'green' ? 'text-emerald-200' : tone === 'sky' ? 'text-sky-200' : 'text-violet-200'
  return (
    <div className="flex items-center justify-between gap-2 rounded-xl border border-white/[0.05] bg-white/[0.025] px-3 py-2">
      <div className="min-w-0">
        <div className="text-xs font-medium text-slate-200">{label}</div>
        <div className="mt-0.5 truncate font-mono text-[10px] text-slate-500">{group}</div>
      </div>
      <span className={`inline-flex shrink-0 items-center gap-1.5 rounded-md bg-black/20 px-2 py-1 font-mono text-[11px] ${text}`}>
        <span className={`h-1.5 w-1.5 rounded-full ${dot}`} />
        {value}
      </span>
    </div>
  )
}

function TrafficTile({
  label,
  value,
  history,
  tone,
  icon,
}: {
  label: string
  value: number
  history: number[]
  tone: 'emerald' | 'sky'
  icon: IconName
}) {
  const colors =
    tone === 'emerald'
      ? { bg: 'bg-emerald-400/[0.06] border-emerald-400/10', text: 'text-emerald-200', sub: 'text-emerald-300/70', spark: 'text-emerald-400' }
      : { bg: 'bg-sky-400/[0.06] border-sky-400/10', text: 'text-sky-200', sub: 'text-sky-300/70', spark: 'text-sky-400' }
  const data = history.length ? history : [0, 0]
  const max = Math.max(1, ...data)
  const stepX = data.length > 1 ? 100 / (data.length - 1) : 100
  const points = data.map((v, i) => `${(i * stepX).toFixed(1)},${(26 - (v / max) * 23).toFixed(1)}`)
  const area = `0,28 ${points.join(' ')} 100,28`
  return (
    <div className={`rounded-xl border p-3 ${colors.bg}`}>
      <div className="flex items-center justify-between">
        <span className={`flex items-center gap-1.5 text-[11px] font-medium ${colors.sub}`}>
          <Icon name={icon} className="h-3.5 w-3.5" />
          {label}
        </span>
        <span className={`font-mono text-[15px] font-semibold ${colors.text}`}>{formatBytes(value, true)}</span>
      </div>
      <div className={`mt-1.5 ${colors.spark}`}>
        <svg viewBox="0 0 100 28" preserveAspectRatio="none" className="h-7 w-full overflow-visible">
          <polygon points={area} fill="currentColor" opacity="0.1" />
          <polyline
            points={points.join(' ')}
            fill="none"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinejoin="round"
            strokeLinecap="round"
            vectorEffect="non-scaling-stroke"
          />
        </svg>
      </div>
    </div>
  )
}
