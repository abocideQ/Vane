import React, { useEffect, useRef, useState } from 'react'
import { api, formatTime, GuardPreset, GuardView as GuardData, ProcessInfo, Status } from '../api'
import { Badge, Card, EmptyState, Icon, IconName, Modal, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

const CATEGORIES: { key: string; title: string; hint: string; icon: IconName }[] = [
  { key: 'tunnel', title: '内网穿透', hint: 'Cloudflare Tunnel · FRP · ngrok · bore · rathole · chisel', icon: 'globe' },
  { key: 'mesh', title: '虚拟组网', hint: 'Tailscale · ZeroTier · WireGuard · EasyTier · tinc', icon: 'nodes' },
  { key: 'remote', title: '远程与同步', hint: 'RustDesk · Syncthing · OpenSSH Server', icon: 'terminal' },
]

export default function GuardView({
  status,
  notify,
  refresh,
}: {
  status: Status
  notify: Notify
  refresh: () => Promise<void>
}) {
  const [data, setData] = useState<GuardData | null>(null)
  const [loading, setLoading] = useState(true)
  const [busyPreset, setBusyPreset] = useState<string | null>(null)
  const [removing, setRemoving] = useState<string | null>(null)
  const [pickerOpen, setPickerOpen] = useState(false)
  const [showAllProcs, setShowAllProcs] = useState(false)

  const load = async () => {
    try {
      const g = await api<GuardData>('/api/guard')
      setData(g)
    } catch (e: any) {
      notify(e?.message || '加载守护列表失败', 'error')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const togglePreset = async (p: GuardPreset) => {
    if (busyPreset) return
    setBusyPreset(p.id)
    try {
      const g = await api<GuardData>(`/api/guard/presets/${encodeURIComponent(p.id)}`, {
        method: 'PUT',
        body: { enabled: !p.enabled },
      })
      setData(g)
      notify(`${p.name} 守护已${!p.enabled ? '开启' : '关闭'}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '更新守护状态失败', 'error')
    } finally {
      setBusyPreset(null)
    }
  }

  const removeCustom = async (id: string, name: string) => {
    if (removing) return
    if (!window.confirm(`确定移除自定义守护进程「${name}」吗？`)) return
    setRemoving(id)
    try {
      const g = await api<GuardData>(`/api/guard/custom/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setData(g)
      notify(`已移除自定义守护 ${name}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '移除失败', 'error')
    } finally {
      setRemoving(null)
    }
  }

  const onCustomAdded = async (g: GuardData, name: string) => {
    setData(g)
    setPickerOpen(false)
    notify(`已添加自定义守护 ${name}，立即生效`, 'success')
    await refresh()
  }

  if (loading || !data) {
    return (
      <div className="flex justify-center py-20">
        <Spinner className="h-6 w-6 text-sky-400" />
      </div>
    )
  }

  const enabledCount = data.presets.filter((p) => p.enabled).length
  const totalActive = enabledCount + data.customs.length
  const osKey = status.platform === 'windows' ? 'windows' : 'linux'
  const visibleProcs = showAllProcs ? data.processes : data.processes.slice(0, 10)

  return (
    <div className="space-y-6">
      {/* Summary */}
      <div className="grid gap-4 lg:grid-cols-4">
        <div className="card card-pad relative overflow-hidden lg:col-span-2">
          <div
            className={`pointer-events-none absolute -right-16 -top-20 h-56 w-56 rounded-full blur-3xl ${
              totalActive > 0 ? 'bg-emerald-400/10' : 'bg-amber-400/10'
            }`}
          />
          <div className="relative flex items-start gap-4">
            <div
              className={`flex h-12 w-12 shrink-0 items-center justify-center rounded-2xl ${
                totalActive > 0
                  ? 'bg-gradient-to-br from-emerald-400/25 to-teal-400/10 text-emerald-200'
                  : 'bg-amber-400/15 text-amber-200'
              }`}
            >
              <Icon name="shield" className="h-6 w-6" />
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2">
                <span className={`h-2 w-2 rounded-full ${totalActive > 0 ? 'bg-emerald-400 pulse-dot' : 'bg-amber-400'}`} />
                <h3 className="text-base font-semibold tracking-tight text-white">
                  {totalActive > 0 ? '隧道守护生效中' : '尚未启用任何守护'}
                </h3>
              </div>
              <p className="mt-1.5 text-xs leading-relaxed text-slate-400">
                已启用的守护进程在任何模式下都保持直连，域名跳过 Fake-IP，网段不进入 TUN 路由；切换模式时连接不会被中断。
              </p>
              <div className="mt-3 flex flex-wrap gap-1.5">
                {['进程直连', '跳过 Fake-IP', '不进入 TUN 路由', '切模式不断连'].map((t) => (
                  <span key={t} className="rounded-md border border-emerald-400/15 bg-emerald-400/[0.06] px-2 py-0.5 text-[10px] text-emerald-200/85">
                    {t}
                  </span>
                ))}
              </div>
            </div>
          </div>
        </div>

        <Card>
          <div className="eyebrow mb-2">启用数量</div>
          <div className="flex items-baseline gap-2">
            <span className="text-3xl font-semibold tracking-tight text-white">{enabledCount}</span>
            <span className="text-sm text-slate-500">/ {data.presets.length} 预设</span>
          </div>
          <div className="mt-2 text-[11px] text-slate-500">
            另有 <span className="text-slate-300">{data.customs.length}</span> 个自定义守护 · 第一层放行{' '}
            <span className="text-slate-300">{data.processes.length}</span> 个进程
          </div>
        </Card>

        <Card>
          <div className="eyebrow mb-2">过滤规则</div>
          <div className="flex items-baseline gap-2">
            <span className="text-3xl font-semibold tracking-tight text-white">{data.fakeIpFilter.length}</span>
            <span className="text-sm text-slate-500">条 Fake-IP 白名单</span>
          </div>
          <div className="mt-2 text-[11px] text-slate-500">
            <span className="text-slate-300">{data.routeExcludeCIDRs.length}</span> 条 TUN 路由排除网段
          </div>
        </Card>
      </div>

      {data.processes.length > 0 && (
        <Card
          eyebrow="Layer 1 Allowlist"
          title="当前第一层放行进程"
          subtitle="来自已启用的预设与自定义规则（当前平台）"
          right={<Badge tone="green">{data.processes.length} 个进程</Badge>}
        >
          <div className="flex flex-wrap gap-1.5">
            {visibleProcs.map((p) => (
              <span key={p} className="chip border-emerald-400/15 bg-emerald-400/[0.06] text-emerald-200/85">
                {p}
              </span>
            ))}
          </div>
          {data.processes.length > 10 && (
            <button
              onClick={() => setShowAllProcs((v) => !v)}
              className="mt-3 inline-flex items-center gap-1 text-[11px] font-medium text-sky-300 hover:text-sky-200"
            >
              {showAllProcs ? '收起' : `展开全部 ${data.processes.length} 个进程`}
              <Icon name="chevronDown" className={`h-3 w-3 transition-transform ${showAllProcs ? 'rotate-180' : ''}`} />
            </button>
          )}
        </Card>
      )}

      {/* Preset categories */}
      {CATEGORIES.map((cat) => {
        const list = data.presets.filter((p) => p.category === cat.key)
        if (list.length === 0) return null
        const enabledInCat = list.filter((p) => p.enabled).length
        return (
          <Card
            key={cat.key}
            title={
              <span className="flex items-center gap-2">
                <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-white/[0.05] text-slate-300">
                  <Icon name={cat.icon} className="h-4 w-4" />
                </span>
                {cat.title}
              </span>
            }
            subtitle={cat.hint}
            right={
              <Badge tone={enabledInCat > 0 ? 'green' : 'slate'}>
                {enabledInCat} / {list.length} 已启用
              </Badge>
            }
          >
            <div className="grid gap-3 lg:grid-cols-2">
              {list.map((p) => (
                <div
                  key={p.id}
                  className={`group rounded-2xl border p-4 transition ${
                    p.enabled
                      ? 'border-emerald-400/20 bg-gradient-to-br from-emerald-400/[0.055] via-transparent to-transparent'
                      : 'border-white/[0.06] bg-white/[0.012] hover:border-white/[0.12]'
                  }`}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className={`h-1.5 w-1.5 rounded-full ${p.enabled ? 'bg-emerald-400' : 'bg-slate-600'}`} />
                        <span className={`text-sm font-semibold ${p.enabled ? 'text-white' : 'text-slate-400'}`}>{p.name}</span>
                      </div>
                      <div className="mt-2 flex flex-wrap gap-1">
                        {(p.processes[osKey] || []).map((proc) => (
                          <span key={proc} className="chip">
                            {proc}
                          </span>
                        ))}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {busyPreset === p.id && <Spinner className="h-4 w-4 text-sky-300" />}
                      <Toggle checked={p.enabled} disabled={busyPreset === p.id} onChange={() => togglePreset(p)} />
                    </div>
                  </div>
                  {p.fakeIpBypassDomains.length > 0 && (
                    <div className="mt-2.5 flex flex-wrap gap-1">
                      {p.fakeIpBypassDomains.map((d) => (
                        <span key={d} className="rounded-md bg-sky-400/[0.07] px-1.5 py-0.5 font-mono text-[10px] text-sky-300/75">
                          {d}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </Card>
        )
      })}

      {/* Custom guards */}
      <Card
        eyebrow="Custom"
        title={
          <span className="flex items-center gap-2">
            自定义守护 <span className="rounded-md bg-white/[0.06] px-1.5 py-0.5 font-mono text-[11px] text-slate-400">{data.customs.length}</span>
          </span>
        }
        subtitle="把任意运行中的进程加入第一层守护，适合自建隧道、改名的穿透工具和私有同步服务。"
        right={
          <button className="btn-primary btn-sm" onClick={() => setPickerOpen(true)}>
            <Icon name="plus" className="h-3.5 w-3.5" /> 从运行中进程添加
          </button>
        }
      >
        {data.customs.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-white/10 bg-white/[0.012] px-4 py-9 text-center">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-white/[0.04] text-slate-500">
              <Icon name="shield" className="h-5 w-5" />
            </div>
            <p className="mt-3 text-sm text-slate-300">还没有自定义守护</p>
            <p className="mt-1 max-w-sm text-xs leading-relaxed text-slate-500">
              如果某个进程不在预设列表中，可以直接从运行中的进程里挑选并设为守护。
            </p>
            <button className="btn-ghost btn-sm mt-4" onClick={() => setPickerOpen(true)}>
              <Icon name="plus" className="h-3.5 w-3.5" /> 选择进程
            </button>
          </div>
        ) : (
          <div className="space-y-2.5">
            {data.customs.map((c) => (
              <div
                key={c.id}
                className="flex items-center justify-between gap-3 rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3 transition hover:border-white/[0.12]"
              >
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-sm text-emerald-200">{c.processName}</span>
                    {c.name !== c.processName && <span className="text-xs text-slate-400">{c.name}</span>}
                    <span className="text-[10px] text-slate-600">添加于 {formatTime(c.createdAt)}</span>
                  </div>
                  {(c.fakeIpBypassDomains.length > 0 || c.excludeCIDRs.length > 0) && (
                    <div className="mt-1.5 flex flex-wrap gap-1">
                      {c.fakeIpBypassDomains.map((d) => (
                        <span key={d} className="rounded-md bg-sky-400/[0.07] px-1.5 py-0.5 font-mono text-[10px] text-sky-300/80">
                          {d}
                        </span>
                      ))}
                      {c.excludeCIDRs.map((d) => (
                        <span key={d} className="rounded-md bg-violet-400/10 px-1.5 py-0.5 font-mono text-[10px] text-violet-300/85">
                          {d}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
                <button
                  className="btn-danger btn-sm shrink-0"
                  disabled={removing === c.id}
                  onClick={() => removeCustom(c.id, c.processName)}
                >
                  {removing === c.id ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="trash" className="h-3.5 w-3.5" />}
                  移除
                </button>
              </div>
            ))}
          </div>
        )}
      </Card>

      <ProcessPickerModal open={pickerOpen} onClose={() => setPickerOpen(false)} onAdded={onCustomAdded} notify={notify} />
    </div>
  )
}

function splitTokens(s: string): string[] {
  return s
    .split(/[,，\s]+/)
    .map((x) => x.trim())
    .filter(Boolean)
}

function ProcessPickerModal({
  open,
  onClose,
  onAdded,
  notify,
}: {
  open: boolean
  onClose: () => void
  onAdded: (g: GuardData, name: string) => void
  notify: Notify
}) {
  const [query, setQuery] = useState('')
  const [procs, setProcs] = useState<ProcessInfo[]>([])
  const [loading, setLoading] = useState(false)
  const [selected, setSelected] = useState<ProcessInfo | null>(null)
  const [name, setName] = useState('')
  const [domains, setDomains] = useState('')
  const [cidrs, setCidrs] = useState('')
  const [adding, setAdding] = useState(false)
  const timer = useRef<number | undefined>(undefined)

  useEffect(() => {
    if (!open) return
    let cancelled = false
    setLoading(true)
    const run = async () => {
      try {
        const list = await api<ProcessInfo[]>(`/api/processes?q=${encodeURIComponent(query)}`)
        if (!cancelled) setProcs(Array.isArray(list) ? list : [])
      } catch (e: any) {
        if (!cancelled) notify(e?.message || '读取进程列表失败', 'error')
      } finally {
        if (!cancelled) setLoading(false)
      }
    }
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(run, query ? 250 : 0)
    return () => {
      cancelled = true
      window.clearTimeout(timer.current)
    }
  }, [open, query, notify])

  useEffect(() => {
    if (!open) {
      setSelected(null)
      setQuery('')
      setName('')
      setDomains('')
      setCidrs('')
    }
  }, [open])

  const add = async () => {
    if (!selected) {
      notify('请先在列表中选择一个进程', 'error')
      return
    }
    setAdding(true)
    try {
      const g = await api<GuardData>('/api/guard/custom', {
        method: 'POST',
        body: {
          processName: selected.name,
          name: name.trim(),
          fakeIpBypassDomains: splitTokens(domains),
          excludeCIDRs: splitTokens(cidrs),
        },
      })
      onAdded(g, selected.name)
    } catch (e: any) {
      notify(e?.message || '添加自定义守护失败', 'error')
    } finally {
      setAdding(false)
    }
  }

  return (
    <Modal open={open} title="从运行中进程添加守护" onClose={onClose} wide>
      <div className="space-y-4">
        <div>
          <label className="label">搜索进程（名称或路径）</label>
          <div className="relative">
            <Icon name="search" className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-500" />
            <input
              autoFocus
              className="input pl-9"
              placeholder="例如 cloudflared / my-custom-tunnel / rustdesk"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
        </div>

        <div className="max-h-72 overflow-y-auto rounded-xl border border-white/[0.07] bg-ink-950/50">
          {loading ? (
            <div className="flex justify-center py-8">
              <Spinner className="h-5 w-5 text-sky-400" />
            </div>
          ) : procs.length === 0 ? (
            <div className="py-8 text-center text-xs text-slate-500">没有匹配的运行中进程</div>
          ) : (
            <div className="divide-y divide-white/[0.04]">
              {procs.map((p) => {
                const active = selected?.name === p.name
                return (
                  <button
                    key={p.name}
                    type="button"
                    onClick={() => {
                      if (p.isGuarded) return
                      setSelected(p)
                      if (!name.trim() || name === selected?.name) setName(p.name)
                    }}
                    className={`flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition ${
                      active ? 'bg-sky-400/[0.12]' : p.isGuarded ? 'cursor-default opacity-55' : 'hover:bg-white/[0.04]'
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="truncate font-mono text-xs text-slate-200">{p.name}</span>
                        <span className="text-[10px] text-slate-500">× {p.pidCount} 进程</span>
                      </div>
                      <div className="mt-0.5 truncate text-[10px] text-slate-600" title={p.exePath}>
                        {p.exePath || '路径不可用'}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {p.isGuarded ? <Badge tone="green">已守护</Badge> : active ? <Badge tone="sky">已选择</Badge> : null}
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {selected && (
          <div className="space-y-3 rounded-2xl border border-sky-400/20 bg-sky-400/[0.04] p-4">
            <div className="flex items-center gap-2 text-xs text-sky-100">
              <Icon name="check" className="h-3.5 w-3.5 text-sky-300" />
              已选择：<span className="font-mono font-semibold">{selected.name}</span>
            </div>
            <div>
              <label className="label">显示名称（可选）</label>
              <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder={selected.name} />
            </div>
            <div className="grid gap-3 md:grid-cols-2">
              <div>
                <label className="label">附加 Fake-IP 排除域名（可选）</label>
                <input
                  className="input font-mono text-xs"
                  placeholder="+.my-tunnel.com, +.example.org"
                  value={domains}
                  onChange={(e) => setDomains(e.target.value)}
                />
              </div>
              <div>
                <label className="label">附加排除网段 CIDR（可选）</label>
                <input
                  className="input font-mono text-xs"
                  placeholder="10.20.0.0/16, 192.168.100.0/24"
                  value={cidrs}
                  onChange={(e) => setCidrs(e.target.value)}
                />
              </div>
            </div>
            <p className="text-[11px] leading-relaxed text-slate-500">
              添加后立即写入本机并热更新 mihomo，该进程马上享受第一层直连、Fake-IP 绕过与路由排除保护。
            </p>
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <button className="btn-ghost" onClick={onClose}>
            取消
          </button>
          <button className="btn-primary" disabled={!selected || adding} onClick={add}>
            {adding ? <Spinner className="h-4 w-4" /> : <Icon name="shield" className="h-4 w-4" />}
            添加为守护进程
          </button>
        </div>
      </div>
    </Modal>
  )
}
