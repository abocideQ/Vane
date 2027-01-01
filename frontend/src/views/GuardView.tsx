import React, { useEffect, useRef, useState } from 'react'
import { api, formatTime, GuardPreset, GuardView as GuardData, ProcessInfo, Status } from '../api'
import { Badge, Card, EmptyState, Icon, IconName, Modal, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

const CATEGORIES: { key: string; title: string; hint: string; icon: IconName; tone: string }[] = [
  { key: 'tunnel', title: '内网穿透', hint: 'Cloudflare Tunnel / FRP / ngrok / bore / rathole / chisel', icon: 'globe', tone: 'sky' },
  { key: 'mesh', title: '虚拟组网', hint: 'Tailscale / ZeroTier / WireGuard / EasyTier / tinc', icon: 'nodes', tone: 'violet' },
  { key: 'remote', title: '远程与同步', hint: 'RustDesk / Syncthing / OpenSSH Server', icon: 'terminal', tone: 'green' },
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
  const osKey = status.platform === 'windows' ? 'windows' : 'linux'

  return (
    <div className="space-y-6">
      {/* Summary */}
      <div className="grid gap-4 md:grid-cols-4">
        <Card className="md:col-span-2">
          <div className="flex items-center gap-4">
            <div className={`flex h-14 w-14 items-center justify-center rounded-2xl ${enabledCount + data.customs.length > 0 ? 'bg-emerald-500/15 text-emerald-300' : 'bg-amber-500/15 text-amber-300'}`}>
              <Icon name="shield" className="h-7 w-7" />
            </div>
            <div>
              <div className="flex items-center gap-2">
                <span className={`h-2.5 w-2.5 rounded-full ${enabledCount + data.customs.length > 0 ? 'bg-emerald-400 pulse-dot' : 'bg-amber-400'}`} />
                <span className="text-base font-semibold text-white">
                  {enabledCount + data.customs.length > 0 ? '隧道守护生效中' : '尚未启用任何守护'}
                </span>
              </div>
              <p className="mt-1 text-xs leading-relaxed text-slate-400">
                所有已启用守护进程在 TUN / 全局代理下始终置顶 <span className="font-mono text-slate-300">PROCESS-NAME,…,DIRECT</span>，
                其域名合并进 <span className="font-mono text-slate-300">fake-ip-filter</span>，网段合并进 TUN 路由排除表，切模式时永不断连。
              </p>
            </div>
          </div>
        </Card>
        <Card>
          <div className="text-xs text-slate-500">已启用预设 / 自定义</div>
          <div className="mt-1 flex items-baseline gap-2">
            <span className="text-2xl font-semibold text-white">{enabledCount}</span>
            <span className="text-sm text-slate-500">/ {data.presets.length} 预设</span>
            <span className="text-sm text-slate-500">· {data.customs.length} 自定义</span>
          </div>
          <div className="mt-2 text-[11px] text-slate-500">第 1 层放行进程：{data.processes.length} 个</div>
        </Card>
        <Card>
          <div className="text-xs text-slate-500">合并后的过滤规模</div>
          <div className="mt-1 text-2xl font-semibold text-white">{data.fakeIpFilter.length}</div>
          <div className="text-[11px] text-slate-500">fake-ip-filter 条目</div>
          <div className="mt-1 text-[11px] text-slate-500">{data.routeExcludeCIDRs.length} 条 TUN 路由排除网段</div>
        </Card>
      </div>

      {data.processes.length > 0 && (
        <Card title="当前第一层放行进程" subtitle="来自已启用预设与自定义规则（当前平台）">
          <div className="flex flex-wrap gap-1.5">
            {data.processes.map((p) => (
              <span key={p} className="rounded-lg border border-emerald-500/15 bg-emerald-500/[0.07] px-2 py-1 font-mono text-[11px] text-emerald-200/90">
                {p}
              </span>
            ))}
          </div>
        </Card>
      )}

      {/* Presets by category */}
      {CATEGORIES.map((cat) => {
        const list = data.presets.filter((p) => p.category === cat.key)
        if (list.length === 0) return null
        return (
          <Card key={cat.key} title={cat.title} subtitle={cat.hint}>
            <div className="grid gap-3 lg:grid-cols-2">
              {list.map((p) => (
                <div
                  key={p.id}
                  className={`rounded-2xl border p-4 transition ${
                    p.enabled ? 'border-emerald-500/20 bg-emerald-500/[0.04]' : 'border-white/[0.06] bg-white/[0.015]'
                  }`}
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className={`text-sm font-semibold ${p.enabled ? 'text-white' : 'text-slate-400'}`}>{p.name}</span>
                        {p.enabled && <Badge tone="green">守护中</Badge>}
                      </div>
                      <div className="mt-1.5 flex flex-wrap gap-1">
                        {(p.processes[osKey] || []).map((proc) => (
                          <span key={proc} className="rounded-md bg-white/[0.05] px-1.5 py-0.5 font-mono text-[10px] text-slate-400">
                            {proc}
                          </span>
                        ))}
                      </div>
                    </div>
                    <div className="flex items-center gap-2">
                      {busyPreset === p.id && <Spinner className="h-4 w-4 text-sky-300" />}
                      <Toggle checked={p.enabled} disabled={busyPreset === p.id} onChange={() => togglePreset(p)} />
                    </div>
                  </div>
                  {p.fakeIpBypassDomains.length > 0 && (
                    <div className="mt-2.5 flex flex-wrap gap-1">
                      {p.fakeIpBypassDomains.map((d) => (
                        <span key={d} className="rounded-md bg-sky-500/[0.08] px-1.5 py-0.5 font-mono text-[10px] text-sky-300/80">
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
        title={`自定义守护（${data.customs.length}）`}
        subtitle="把任意运行中的进程加入第一层守护：适合自建隧道、改名的穿透工具、私有同步服务"
        right={
          <button className="btn-primary btn-sm" onClick={() => setPickerOpen(true)}>
            <Icon name="plus" className="h-3.5 w-3.5" /> 从运行中进程添加
          </button>
        }
      >
        {data.customs.length === 0 ? (
          <EmptyState icon="shield" title="暂无自定义守护" hint="点击右上角「从运行中进程添加」，搜索并勾选需要保护的进程" />
        ) : (
          <div className="space-y-2.5">
            {data.customs.map((c) => (
              <div key={c.id} className="flex items-center justify-between gap-3 rounded-xl border border-white/[0.06] bg-white/[0.02] px-4 py-3">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-mono text-sm text-emerald-200">{c.processName}</span>
                    {c.name !== c.processName && <span className="text-xs text-slate-400">{c.name}</span>}
                    <span className="text-[10px] text-slate-600">{formatTime(c.createdAt)}</span>
                  </div>
                  {(c.fakeIpBypassDomains.length > 0 || c.excludeCIDRs.length > 0) && (
                    <div className="mt-1 flex flex-wrap gap-1">
                      {c.fakeIpBypassDomains.map((d) => (
                        <span key={d} className="rounded-md bg-sky-500/[0.08] px-1.5 py-0.5 font-mono text-[10px] text-sky-300/80">{d}</span>
                      ))}
                      {c.excludeCIDRs.map((d) => (
                        <span key={d} className="rounded-md bg-violet-500/[0.1] px-1.5 py-0.5 font-mono text-[10px] text-violet-300/80">{d}</span>
                      ))}
                    </div>
                  )}
                </div>
                <button className="btn-danger btn-sm shrink-0" disabled={removing === c.id} onClick={() => removeCustom(c.id, c.processName)}>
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
          <label className="label">搜索进程（按名称 / 路径）</label>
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
                      if (!name.trim()) setName(p.name)
                    }}
                    className={`flex w-full items-center justify-between gap-3 px-3.5 py-2.5 text-left transition ${
                      active ? 'bg-sky-500/15' : p.isGuarded ? 'cursor-default opacity-60' : 'hover:bg-white/[0.04]'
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
          <div className="space-y-3 rounded-2xl border border-sky-500/20 bg-sky-500/[0.04] p-4">
            <div className="text-xs text-sky-200">
              已选择进程：<span className="font-mono font-semibold">{selected.name}</span>
            </div>
            <div>
              <label className="label">显示名称（可选）</label>
              <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder={selected.name} />
            </div>
            <div className="grid gap-3 md:grid-cols-2">
              <div>
                <label className="label">附加 Fake-IP 排除域名（可选，逗号分隔）</label>
                <input className="input font-mono text-xs" placeholder="+.my-tunnel.com, +.example.org" value={domains} onChange={(e) => setDomains(e.target.value)} />
              </div>
              <div>
                <label className="label">附加排除网段 CIDR（可选，逗号分隔）</label>
                <input className="input font-mono text-xs" placeholder="10.20.0.0/16, 192.168.100.0/24" value={cidrs} onChange={(e) => setCidrs(e.target.value)} />
              </div>
            </div>
            <p className="text-[11px] leading-relaxed text-slate-500">
              添加后立即写入本机持久化并热更新 mihomo：该进程立刻享受第 1 层最高优先级直连、域名不走 Fake-IP、网段不进入 TUN 路由；三档模式切换时其连接不会被踢断。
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
