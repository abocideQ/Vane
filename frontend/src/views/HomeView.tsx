import React, { useEffect, useState } from 'react'
import { api, formatBytes, Mode, NodeInfo, PowerResult, Status, SwitchResult, Takeover, TAKEOVER_LABEL } from '../api'
import { Icon, IconName, Modal, Spinner } from '../components/ui'
import type { Notify, ViewKey } from '../App'

const MODES: { key: Mode; title: string; desc: string; icon: IconName }[] = [
  { key: 'smart', title: '智能分流', desc: '国内直连，未知网站自动选最快路径', icon: 'sparkles' },
  { key: 'global', title: '全局代理', desc: '除守护软件外，全部走当前节点', icon: 'globe' },
  { key: 'direct', title: '全局直连', desc: '暂停代理，网卡不断连', icon: 'zap' },
]

const TAKEOVERS: { key: Takeover; label: string }[] = [
  { key: 'port_only', label: '仅本地' },
  { key: 'system_proxy', label: '系统代理' },
  { key: 'tun', label: '全局网卡' },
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
  const [busyPower, setBusyPower] = useState(false)
  const [elevating, setElevating] = useState(false)
  const [elevateOpen, setElevateOpen] = useState(false)
  const [nodes, setNodes] = useState<NodeInfo[]>([])
  const [nodeBusy, setNodeBusy] = useState(false)
  const [speedState, setSpeedState] = useState<'idle' | 'testing' | 'ok' | 'fail'>('idle')
  const [speedMs, setSpeedMs] = useState<number | null>(null)

  const kernelOK = status.kernel.running && status.kernel.healthy

  useEffect(() => {
    api<NodeInfo[]>('/api/nodes')
      .then((n) => setNodes(Array.isArray(n) ? n : []))
      .catch(() => {})
  }, [status.settings.selectedNode, status.settings.mixedPort])

  useEffect(() => {
    setSpeedState('idle')
    setSpeedMs(null)
  }, [status.selectedNode])

  const togglePower = async () => {
    if (busyPower || busyMode || busyTakeover) return
    const next = !status.powered
    setBusyPower(true)
    try {
      const res = await api<PowerResult>('/api/power', { method: 'PUT', body: { enabled: next } })
      if (res.note) {
        notify(res.note, 'info')
      } else {
        notify(next ? '已开启代理' : '已关闭代理', 'success')
      }
      await refresh()
    } catch (e: any) {
      notify(e?.message || (next ? '开启失败' : '关闭失败'), 'error')
    } finally {
      setBusyPower(false)
    }
  }

  const switchMode = async (mode: Mode) => {
    if (busyMode || mode === status.mode) return
    setBusyMode(mode)
    try {
      const res = await api<SwitchResult>('/api/mode', { method: 'PUT', body: { mode } })
      notify(`已切换为${MODES.find((m) => m.key === mode)?.title || mode}${res.elapsedMs ? ` · ${res.elapsedMs.toFixed(0)}ms` : ''}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换失败', 'error')
    } finally {
      setBusyMode(null)
    }
  }

  const switchTakeover = async (t: Takeover) => {
    if (busyTakeover || t === status.takeover) return
    if (t === 'tun' && !status.tun.ready) {
      setElevateOpen(true)
      return
    }
    setBusyTakeover(t)
    try {
      await api('/api/takeover', { method: 'PUT', body: { takeover: t } })
      notify(`接管范围已切换为「${TAKEOVER_LABEL[t]}」`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换失败', 'error')
    } finally {
      setBusyTakeover(null)
    }
  }

  const elevate = async () => {
    if (elevating) return
    setElevating(true)
    try {
      if (status.platform === 'linux') {
        await api('/api/tun/grant', { method: 'POST' })
        notify('已授予 TUN 权限', 'success')
      } else {
        await api('/api/elevate', { method: 'POST' })
        notify('已请求管理员权限，请在弹出的窗口中确认', 'success')
      }
      setElevateOpen(false)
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
      notify(`已切换到 ${name}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换节点失败', 'error')
    } finally {
      setNodeBusy(false)
    }
  }

  const testDelay = async () => {
    if (!status.selectedNode || speedState === 'testing') return
    setSpeedState('testing')
    setSpeedMs(null)
    try {
      const res = await api<{ delay: number }>('/api/nodes/delay', { method: 'POST', body: { name: status.selectedNode } })
      setSpeedMs(res.delay)
      setSpeedState('ok')
    } catch {
      setSpeedState('fail')
    }
  }

  const guardTotal = status.guard.enabledPresets + status.guard.customs
  const hasCloudflared = status.guard.processes.some((p) => p.toLowerCase().startsWith('cloudflared'))
  const guardSummary =
    guardTotal === 0
      ? '未启用守护'
      : hasCloudflared
        ? `已守护 ${guardTotal} 项 · 含 cloudflared`
        : `已守护 ${guardTotal} 项`

  const statusTitle = !kernelOK
    ? status.kernel.running
      ? '内核启动中'
      : '内核未就绪'
    : status.powered
      ? status.mode === 'global'
        ? '已开启 · 全局代理'
        : '已开启 · 智能分流'
      : status.takeover === 'port_only' && status.mode !== 'direct'
        ? `仅本地端口 · ${status.settings.mixedPort}`
        : status.takeover !== 'port_only' && status.mode === 'direct'
          ? status.takeover === 'tun'
            ? '已暂停 · 保留网卡'
            : '已暂停 · 全局直连'
          : '未开启'

  return (
    <div className="space-y-8">
      {/* 1. Master switch + status + takeover hub */}
      <section>
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-4">
            <button
              type="button"
              onClick={togglePower}
              disabled={busyPower || !!busyMode || !!busyTakeover}
              title={status.powered ? '点击关闭代理' : '点击一键开启代理'}
              aria-label={status.powered ? '关闭代理' : '开启代理'}
              aria-pressed={status.powered}
              className={`flex h-14 w-14 shrink-0 items-center justify-center rounded-full transition-all duration-200 disabled:cursor-wait disabled:opacity-60 ${
                status.powered
                  ? 'bg-white text-black shadow-[0_0_24px_-4px_rgba(255,255,255,0.35)] hover:bg-white/90'
                  : 'bg-white/[0.09] text-g-muted hover:bg-white/[0.15] hover:text-white'
              }`}
            >
              {busyPower ? <Spinner className="h-5 w-5" /> : <Icon name="power" className="h-6 w-6" />}
            </button>
            <div>
              <h1 className="text-[24px] font-normal leading-tight tracking-tight text-g-text md:text-[30px]">{statusTitle}</h1>
              <div className="mt-1.5 flex items-center gap-4 font-mono text-xs text-g-muted">
                {status.powered || status.takeover !== 'port_only' || status.mode !== 'direct' ? (
                  <>
                    <span>↓ {formatBytes(traffic.down, true)}</span>
                    <span>↑ {formatBytes(traffic.up, true)}</span>
                  </>
                ) : (
                  <span className="font-sans">点击左侧开关一键开启</span>
                )}
              </div>
            </div>
          </div>
          <div className="inline-flex rounded-full bg-g-surface p-1">
            {TAKEOVERS.map((t) => {
              const active = status.takeover === t.key
              return (
                <button
                  key={t.key}
                  disabled={!!busyTakeover}
                  onClick={() => switchTakeover(t.key)}
                  title={
                    t.key === 'port_only' ? '仅本机代理端口' : t.key === 'system_proxy' ? '接管系统代理设置' : '通过虚拟网卡接管全部流量'
                  }
                  className={`flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-xs transition-colors disabled:opacity-50 ${
                    active ? 'bg-g-surface2 font-medium text-g-accent' : 'text-g-muted hover:text-g-text'
                  }`}
                >
                  {busyTakeover === t.key && <Spinner className="h-3 w-3" />}
                  {t.label}
                </button>
              )
            })}
          </div>
        </div>
      </section>

      {/* 2. Routing mode */}
      <section>
        <h2 className="mb-3 text-sm font-medium text-g-muted">分流模式</h2>
        <div className="grid gap-3 md:grid-cols-3">
          {MODES.map((m) => {
            const active = status.mode === m.key
            return (
              <button
                key={m.key}
                disabled={!!busyMode}
                onClick={() => switchMode(m.key)}
                className={`group rounded-[22px] p-5 text-left transition-colors duration-150 disabled:cursor-wait ${
                  active ? 'bg-g-surface2' : 'bg-g-surface hover:bg-white/[0.08]'
                }`}
              >
                <div className="flex items-center justify-between">
                  <span
                    className={`flex h-9 w-9 items-center justify-center rounded-full ${
                      active ? 'bg-g-accent/15 text-g-accent' : 'bg-g-surface2 text-g-muted group-hover:text-g-text'
                    }`}
                  >
                    {busyMode === m.key ? <Spinner className="h-4 w-4" /> : <Icon name={m.icon} className="h-4 w-4" />}
                  </span>
                  {active && <span className="h-1.5 w-1.5 rounded-full bg-g-accent" />}
                </div>
                <div className="mt-4 text-[15px] font-medium text-g-text">{m.title}</div>
                <p className="mt-1.5 text-[13px] leading-relaxed text-g-muted">{m.desc}</p>
              </button>
            )
          })}
        </div>
      </section>

      {/* 3. Node + Guard dual entry */}
      <section className="grid gap-3 md:grid-cols-2">
        <div className="rounded-[22px] bg-g-surface p-5">
          <div className="flex items-center justify-between">
            <span className="text-xs text-g-muted">当前节点</span>
            <button onClick={() => onNavigate('nodes')} className="text-xs text-g-muted transition-colors hover:text-g-accent">
              全部
            </button>
          </div>
          {nodes.length === 0 ? (
            <div className="mt-3 flex items-center justify-between gap-3">
              <span className="text-sm text-g-muted">尚未添加节点</span>
              <button onClick={() => onNavigate('nodes')} className="btn-primary btn-sm">
                添加订阅
              </button>
            </div>
          ) : (
            <div className="mt-2 flex items-center gap-2">
              <div className="relative min-w-0 flex-1">
                <select
                  value={status.selectedNode || ''}
                  disabled={nodeBusy}
                  onChange={(e) => selectNode(e.target.value)}
                  className="w-full appearance-none truncate bg-transparent py-1 pr-7 text-[15px] font-medium text-g-text focus:outline-none"
                >
                  {!nodes.some((n) => n.name === status.selectedNode) && (
                    <option value={status.selectedNode || ''}>{status.selectedNode || '选择节点'}</option>
                  )}
                  {nodes.map((n) => (
                    <option key={n.name} value={n.name} className="bg-g-surface">
                      {n.name}
                    </option>
                  ))}
                </select>
                <Icon name="chevronDown" className="pointer-events-none absolute right-1 top-1/2 h-4 w-4 -translate-y-1/2 text-g-muted" />
              </div>
              {nodeBusy ? (
                <Spinner className="h-4 w-4 text-g-accent" />
              ) : (
                <button
                  onClick={testDelay}
                  title="测速"
                  className="rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-text"
                >
                  {speedState === 'testing' ? <Spinner className="h-4 w-4" /> : <Icon name="zap" className="h-4 w-4" />}
                </button>
              )}
              {speedState !== 'idle' && speedState !== 'testing' && (
                <span className={`font-mono text-xs ${speedState === 'ok' ? 'text-g-green' : 'text-g-red'}`}>
                  {speedState === 'ok' ? `${speedMs} ms` : '超时'}
                </span>
              )}
            </div>
          )}
        </div>

        <div className="rounded-[22px] bg-g-surface p-5">
          <div className="flex items-center justify-between">
            <span className="text-xs text-g-muted">隧道守护</span>
            <button onClick={() => onNavigate('guard')} className="text-xs text-g-muted transition-colors hover:text-g-accent">
              管理
            </button>
          </div>
          <div className="mt-3 flex items-center gap-2 text-sm text-g-text">
            <span className={`h-2 w-2 shrink-0 rounded-full ${guardTotal > 0 ? 'bg-g-green' : 'bg-g-dim'}`} />
            <span className="truncate">{guardSummary}</span>
          </div>
        </div>
      </section>

      <Modal open={elevateOpen} title="需要管理员权限" onClose={() => setElevateOpen(false)}>
        <p className="text-sm leading-relaxed text-g-muted">
          全局网卡模式需要更高权限。{status.platform === 'windows' ? '授权后 Vane 会以管理员身份重新启动。' : '授权一次后，普通用户即可启停虚拟网卡。'}
        </p>
        <div className="mt-2 rounded-2xl bg-g-bg px-4 py-3 font-mono text-[11px] break-all text-g-muted">{status.tun.detail || status.tun.binPath}</div>
        <div className="mt-5 flex justify-end gap-2">
          <button className="btn-ghost" onClick={() => setElevateOpen(false)}>
            稍后
          </button>
          <button className="btn-primary" disabled={elevating} onClick={elevate}>
            {elevating ? <Spinner className="h-4 w-4" /> : null}
            {status.platform === 'linux' ? '一键授权' : '以管理员身份重启'}
          </button>
        </div>
      </Modal>
    </div>
  )
}
