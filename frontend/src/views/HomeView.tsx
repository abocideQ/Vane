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

const MODES: { key: Mode; title: string; desc: string; icon: IconName; ring: string; glow: string }[] = [
  {
    key: 'smart',
    title: '智能模式',
    desc: '国内直连 · 已知海外走代理 · 未知流量由 Smart Router 竞速决策',
    icon: 'sparkles',
    ring: 'border-sky-400/60 bg-sky-500/10',
    glow: 'text-sky-300',
  },
  {
    key: 'global',
    title: '全局代理',
    desc: '除守护进程与局域网外 100% 走代理，美区页面与子资源全走代理 IP',
    icon: 'globe',
    ring: 'border-violet-400/60 bg-violet-500/10',
    glow: 'text-violet-300',
  },
  {
    key: 'direct',
    title: '全局直连',
    desc: '全部直连，不关 TUN、不刷系统路由，随时秒切回来',
    icon: 'zap',
    ring: 'border-emerald-400/60 bg-emerald-500/10',
    glow: 'text-emerald-300',
  },
]

const TAKEOVERS: { key: Takeover; title: string; desc: string; icon: IconName }[] = [
  { key: 'port_only', title: '仅本地端口', desc: '127.0.0.1 混合代理端口，不修改系统设置、不开 TUN', icon: 'terminal' },
  { key: 'system_proxy', title: '系统代理', desc: '写入系统代理并立即广播生效，自动关闭 TUN', icon: 'globe' },
  { key: 'tun', title: '虚拟网卡 TUN', desc: '接管全部系统流量，自动关闭系统代理防双重接管', icon: 'shield' },
]

export default function HomeView({
  status,
  traffic,
  notify,
  refresh,
  onNavigate,
}: {
  status: Status
  traffic: { up: number; down: number }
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
  }, [status.settings.selectedNode])

  const switchMode = async (mode: Mode) => {
    if (busyMode || mode === status.mode) return
    setBusyMode(mode)
    try {
      const res = await api<SwitchResult>('/api/mode', { method: 'PUT', body: { mode } })
      notify(
        `已切换为${MODE_LABEL[mode]} · ${res.elapsedMs.toFixed(0)}ms · 踢断 ${res.closed} 条旧连接 · 保留 ${res.kept} 条守护连接`,
        'success',
      )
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

  const elevate = async () => {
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

  const guardOK = status.guard.enabledPresets + status.guard.customs > 0
  const kernelOK = status.kernel.running && status.kernel.healthy

  return (
    <div className="space-y-6">
      {/* Three-way hot switch */}
      <Card
        title="三档模式 · 毫秒热切"
        subtitle="切换只改写三个策略组并精准踢断旧连接：不重启内核、不重建 TUN、不切 mode: global"
        right={<Badge tone="sky">{MODE_LABEL[status.mode]}</Badge>}
      >
        <div className="grid gap-3 md:grid-cols-3">
          {MODES.map((m) => {
            const active = status.mode === m.key
            return (
              <button
                key={m.key}
                disabled={!!busyMode}
                onClick={() => switchMode(m.key)}
                className={`group relative overflow-hidden rounded-2xl border p-4 text-left transition-all duration-200 disabled:cursor-wait ${
                  active
                    ? `${m.ring} shadow-[0_0_0_1px_rgba(255,255,255,0.04),0_18px_40px_-24px_rgba(56,189,248,0.6)]`
                    : 'border-white/[0.07] bg-white/[0.02] hover:border-white/15 hover:bg-white/[0.04]'
                }`}
              >
                <div className="flex items-center justify-between">
                  <div className={`flex h-10 w-10 items-center justify-center rounded-xl ${active ? 'bg-white/10 ' + m.glow : 'bg-white/[0.04] text-slate-400'}`}>
                    {busyMode === m.key ? <Spinner className="h-5 w-5" /> : <Icon name={m.icon} className="h-5 w-5" />}
                  </div>
                  {active && (
                    <span className="flex items-center gap-1 text-[11px] font-medium text-emerald-300">
                      <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                      当前生效
                    </span>
                  )}
                </div>
                <div className="mt-3 text-base font-semibold text-white">{m.title}</div>
                <p className="mt-1 text-xs leading-relaxed text-slate-400">{m.desc}</p>
              </button>
            )
          })}
        </div>
        {status.mode === 'smart' && (
          <p className="mt-3 text-xs text-slate-500">
            智能兜底：
            <span className="text-slate-300">
              {status.settings.smartFallbackProxy ? '纯净海外 · 未命中规则直接走 Vane-Proxy' : '自动测直连 · 未命中规则交给 Smart Router 脚本与错峰竞速'}
            </span>
          </p>
        )}
      </Card>

      <div className="grid gap-6 xl:grid-cols-3">
        <div className="space-y-6 xl:col-span-2">
          {/* Takeover modes */}
          <Card
            title="接管方式 · 三选一严格互斥"
            subtitle="仅本地端口 / 系统代理 / 虚拟网卡 TUN 互不叠加，避免双重接管"
            right={<Badge tone="amber">{TAKEOVER_LABEL[status.takeover]}</Badge>}
          >
            <div className="grid gap-3 md:grid-cols-3">
              {TAKEOVERS.map((t) => {
                const active = status.takeover === t.key
                return (
                  <button
                    key={t.key}
                    disabled={!!busyTakeover}
                    onClick={() => switchTakeover(t.key)}
                    className={`rounded-2xl border p-4 text-left transition disabled:cursor-wait ${
                      active
                        ? 'border-amber-400/50 bg-amber-500/10'
                        : 'border-white/[0.07] bg-white/[0.02] hover:border-white/15 hover:bg-white/[0.04]'
                    }`}
                  >
                    <div className="flex items-center justify-between">
                      <Icon name={t.icon} className={`h-5 w-5 ${active ? 'text-amber-300' : 'text-slate-400'}`} />
                      {busyTakeover === t.key ? (
                        <Spinner className="h-4 w-4 text-amber-300" />
                      ) : active ? (
                        <Badge tone="amber">已启用</Badge>
                      ) : null}
                    </div>
                    <div className="mt-2.5 text-sm font-semibold text-white">{t.title}</div>
                    <p className="mt-1 text-xs leading-relaxed text-slate-400">{t.desc}</p>
                  </button>
                )
              })}
            </div>
            {!status.tun.ready && (
              <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/25 bg-amber-500/[0.07] px-4 py-3">
                <div className="flex items-start gap-2 text-xs text-amber-200/90">
                  <Icon name="alert" className="mt-0.5 h-4 w-4 shrink-0" />
                  <div>
                    <div className="font-medium text-amber-200">TUN 模式需要权限</div>
                    <div className="mt-0.5 text-amber-200/70">{status.tun.detail}</div>
                  </div>
                </div>
                <button onClick={elevate} disabled={elevating} className="btn-ghost btn-sm border-amber-400/30 text-amber-200 hover:bg-amber-500/15">
                  {elevating ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="shield" className="h-3.5 w-3.5" />}
                  {status.platform === 'linux' ? '一键授予 TUN 权限' : '以管理员身份重启'}
                </button>
              </div>
            )}
            <div className="mt-4 flex flex-wrap gap-x-5 gap-y-1 text-[11px] text-slate-500">
              <span>系统代理：{status.systemProxy.enabled ? (status.systemProxy.addr || '已接管') : '未启用'}</span>
              <span>脏标记：{status.systemProxy.dirty ? '存在（下次启动自动恢复）' : '无'}</span>
              <span>代理端口：{status.settings.mixedPort}</span>
              <span>
                系统代理已由 Vane 接管：{status.systemProxy.enabled ? '是' : '否'}
              </span>
            </div>
          </Card>

          {/* Kernel + traffic */}
          <div className="grid gap-6 md:grid-cols-2">
            <Card title="实时速率" right={<span className="text-[11px] text-slate-500">经 mihomo /traffic</span>}>
              <div className="grid grid-cols-2 gap-3">
                <div className="rounded-2xl bg-emerald-500/[0.06] p-4">
                  <div className="flex items-center gap-1.5 text-xs text-emerald-300/80">
                    <Icon name="up" className="h-3.5 w-3.5" /> 上行
                  </div>
                  <div className="mt-2 font-mono text-xl font-semibold text-emerald-200">{formatBytes(traffic.up, true)}</div>
                </div>
                <div className="rounded-2xl bg-sky-500/[0.06] p-4">
                  <div className="flex items-center gap-1.5 text-xs text-sky-300/80">
                    <Icon name="down" className="h-3.5 w-3.5" /> 下行
                  </div>
                  <div className="mt-2 font-mono text-xl font-semibold text-sky-200">{formatBytes(traffic.down, true)}</div>
                </div>
              </div>
              <div className="mt-3 space-y-1 text-[11px] text-slate-500">
                <div>混合端口：127.0.0.1:{status.settings.mixedPort}{status.settings.allowLan ? '（允许局域网）' : ''}</div>
                <div>Smart Router：{status.smartRouter.addr || '未监听'}</div>
              </div>
            </Card>

            <Card
              title="mihomo 内核"
              right={
                <Badge tone={kernelOK ? 'green' : 'rose'}>
                  <span className={`h-1.5 w-1.5 rounded-full ${kernelOK ? 'bg-emerald-400' : 'bg-rose-400'}`} />
                  {kernelOK ? '在线' : status.kernel.running ? '启动中' : '未运行'}
                </Badge>
              }
            >
              <div className="space-y-1.5 text-xs text-slate-400">
                <div className="flex justify-between"><span className="text-slate-500">版本</span><span className="font-mono text-slate-300">{status.kernel.version || '—'}</span></div>
                <div className="flex justify-between"><span className="text-slate-500">PID</span><span className="font-mono text-slate-300">{status.kernel.pid || '—'}</span></div>
                <div className="flex justify-between gap-3"><span className="shrink-0 text-slate-500">二进制</span><span className="truncate font-mono text-slate-400" title={status.kernel.binPath}>{status.kernel.binPath || '未找到'}</span></div>
              </div>
              {status.kernel.lastError && (
                <div className="mt-3 rounded-lg border border-rose-500/20 bg-rose-500/[0.07] px-3 py-2 text-[11px] leading-relaxed text-rose-300/90">
                  {status.kernel.lastError}
                </div>
              )}
            </Card>
          </div>
        </div>

        {/* Right column */}
        <div className="space-y-6">
          <Card
            title="当前节点"
            subtitle="快速切换 Vane-Proxy 选中节点"
            right={nodeBusy ? <Spinner className="h-4 w-4 text-sky-300" /> : undefined}
          >
            {nodes.length === 0 ? (
              <div className="rounded-xl border border-dashed border-white/10 px-4 py-5 text-center">
                <p className="text-xs text-slate-500">还没有任何节点</p>
                <button onClick={() => onNavigate('nodes')} className="btn-primary btn-sm mt-3">
                  <Icon name="plus" className="h-3.5 w-3.5" /> 去添加订阅
                </button>
              </div>
            ) : (
              <>
                <select
                  value={status.selectedNode || ''}
                  disabled={nodeBusy}
                  onChange={(e) => selectNode(e.target.value)}
                  className="input"
                >
                  {!nodes.some((n) => n.name === status.selectedNode) && (
                    <option value={status.selectedNode || ''}>{status.selectedNode || '请选择节点'}</option>
                  )}
                  {nodes.map((n) => (
                    <option key={n.name} value={n.name}>
                      {n.name} · {n.type.toUpperCase()}
                    </option>
                  ))}
                </select>
                {(() => {
                  const cur = nodes.find((n) => n.name === status.selectedNode)
                  return cur ? (
                    <div className="mt-3 flex items-center justify-between text-[11px] text-slate-500">
                      <span className="truncate font-mono">{cur.server}:{cur.port}</span>
                      <Badge tone="sky">{cur.type.toUpperCase()}</Badge>
                    </div>
                  ) : null
                })()}
              </>
            )}
          </Card>

          <Card
            title="隧道守护"
            right={
              <span className="flex items-center gap-1.5 text-xs">
                <span className={`h-2.5 w-2.5 rounded-full ${guardOK ? 'bg-emerald-400 pulse-dot' : 'bg-amber-400'}`} />
                <span className={guardOK ? 'text-emerald-300' : 'text-amber-300'}>{guardOK ? '保护中' : '未启用'}</span>
              </span>
            }
          >
            <div className="grid grid-cols-3 gap-2 text-center">
              <div className="rounded-xl bg-white/[0.03] px-2 py-2.5">
                <div className="text-lg font-semibold text-white">{status.guard.enabledPresets}</div>
                <div className="text-[10px] text-slate-500">启用预设</div>
              </div>
              <div className="rounded-xl bg-white/[0.03] px-2 py-2.5">
                <div className="text-lg font-semibold text-white">{status.guard.customs}</div>
                <div className="text-[10px] text-slate-500">自定义进程</div>
              </div>
              <div className="rounded-xl bg-white/[0.03] px-2 py-2.5">
                <div className="text-lg font-semibold text-white">{status.guard.processes.length}</div>
                <div className="text-[10px] text-slate-500">第一层放行</div>
              </div>
            </div>
            <div className="mt-3 flex flex-wrap gap-1.5">
              {status.guard.processes.slice(0, 8).map((p) => (
                <span key={p} className="rounded-md bg-white/[0.04] px-1.5 py-0.5 font-mono text-[10px] text-slate-400">
                  {p}
                </span>
              ))}
              {status.guard.processes.length > 8 && (
                <span className="px-1 py-0.5 text-[10px] text-slate-500">+{status.guard.processes.length - 8}</span>
              )}
            </div>
            <button onClick={() => onNavigate('guard')} className="btn-ghost btn-sm mt-4 w-full">
              管理守护列表 →
            </button>
          </Card>

          <Card title="当前分流摘要">
            <div className="space-y-2 text-xs">
              <SummaryRow label="Vane-Domestic" value={status.mode === 'global' ? 'Vane-Proxy' : 'DIRECT'} />
              <SummaryRow label="Vane-Overseas" value={status.mode === 'direct' ? 'DIRECT' : 'Vane-Proxy'} />
              <SummaryRow
                label="Vane-Fallback"
                value={status.mode === 'direct' ? 'DIRECT' : status.mode === 'global' ? 'Vane-Proxy' : status.settings.smartFallbackProxy ? 'Vane-Proxy' : 'Vane-SmartRouter'}
              />
            </div>
            <p className="mt-3 text-[11px] leading-relaxed text-slate-500">
              第一层：守护进程 / 自身 / 局域网永远直连 · 第二层：永久锁定表 · 第三层：受三档开关控制
            </p>
          </Card>
        </div>
      </div>
    </div>
  )
}

function SummaryRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex items-center justify-between rounded-lg bg-white/[0.03] px-3 py-2">
      <span className="font-mono text-[11px] text-slate-400">{label}</span>
      <span className="font-mono text-[11px] text-sky-300">{value}</span>
    </div>
  )
}
