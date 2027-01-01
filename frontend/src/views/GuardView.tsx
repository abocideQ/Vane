import React, { useEffect, useRef, useState } from 'react'
import { api, GuardPreset, GuardView as GuardData, ProcessInfo, Status } from '../api'
import { Icon, Modal, Spinner, Toggle } from '../components/ui'
import type { Notify } from '../App'

const CATEGORY_LABEL: Record<string, string> = {
  tunnel: '内网穿透',
  mesh: '虚拟组网',
  remote: '远程与同步',
}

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
  const [expanded, setExpanded] = useState<Record<string, boolean>>({})

  const load = async () => {
    try {
      const g = await api<GuardData>('/api/guard')
      setData(g)
    } catch (e: any) {
      notify(e?.message || '加载失败', 'error')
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
      notify(`${p.name} 已${!p.enabled ? '开启' : '关闭'}守护`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '操作失败', 'error')
    } finally {
      setBusyPreset(null)
    }
  }

  const removeCustom = async (id: string, name: string) => {
    if (removing) return
    if (!window.confirm(`移除自定义守护「${name}」？`)) return
    setRemoving(id)
    try {
      const g = await api<GuardData>(`/api/guard/custom/${encodeURIComponent(id)}`, { method: 'DELETE' })
      setData(g)
      notify(`已移除 ${name}`, 'success')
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
    notify(`已添加 ${name}，立即生效`, 'success')
    await refresh()
  }

  if (loading || !data) {
    return (
      <div className="flex justify-center py-20">
        <Spinner className="h-5 w-5 text-g-accent" />
      </div>
    )
  }

  const osKey = status.platform === 'windows' ? 'windows' : 'linux'
  const enabledCount = data.presets.filter((p) => p.enabled).length
  const categories = Array.from(new Set(data.presets.map((p) => p.category)))

  return (
    <div>
      <h1 className="text-[28px] font-normal tracking-tight text-g-text md:text-[32px]">守护</h1>
      <div className="mb-6 mt-2 flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm text-g-muted">这些软件在任何模式下都保持直连，切换分流时不会断开。</p>
        <button className="btn-primary" onClick={() => setPickerOpen(true)}>
          <Icon name="plus" className="h-4 w-4" />
          添加本机软件
        </button>
      </div>

      {/* Custom guards first */}
      {data.customs.length > 0 && (
        <section className="mb-4">
          <div className="mb-2 px-2 text-xs font-medium text-g-muted">自定义</div>
          <div className="overflow-hidden rounded-[24px] bg-g-surface">
            <div className="divide-y divide-white/[0.045]">
              {data.customs.map((c) => (
                <div key={c.id} className="flex items-center gap-3 px-5 py-3.5">
                  <span className="h-2 w-2 shrink-0 rounded-full bg-g-green" />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="truncate font-mono text-sm text-g-text">{c.processName}</span>
                      {c.name !== c.processName && <span className="text-xs text-g-muted">{c.name}</span>}
                    </div>
                    {(c.fakeIpBypassDomains.length > 0 || c.excludeCIDRs.length > 0) && (
                      <div className="mt-1 truncate text-[11px] text-g-muted">
                        {[...c.fakeIpBypassDomains, ...c.excludeCIDRs].join(' · ')}
                      </div>
                    )}
                  </div>
                  <button
                    className="rounded-full p-2 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-red disabled:opacity-40"
                    disabled={removing === c.id}
                    onClick={() => removeCustom(c.id, c.processName)}
                    title="移除"
                  >
                    {removing === c.id ? <Spinner className="h-4 w-4" /> : <Icon name="trash" className="h-4 w-4" />}
                  </button>
                </div>
              ))}
            </div>
          </div>
        </section>
      )}

      {/* Built-in presets as compact settings rows */}
      <section>
        <div className="mb-2 flex items-center justify-between px-2">
          <span className="text-xs font-medium text-g-muted">内置软件</span>
          <span className="text-xs text-g-muted">
            {enabledCount} / {data.presets.length} 已开启
          </span>
        </div>
        <div className="overflow-hidden rounded-[24px] bg-g-surface">
          {categories.map((cat, ci) => {
            const list = data.presets.filter((p) => p.category === cat)
            return (
              <div key={cat} className={ci > 0 ? 'border-t border-white/[0.045]' : ''}>
                <div className="px-5 pb-1 pt-4 text-[11px] font-medium text-g-dim">{CATEGORY_LABEL[cat] || cat}</div>
                <div className="divide-y divide-white/[0.035]">
                  {list.map((p) => {
                    const procs = p.processes[osKey] || []
                    const hasDetail = p.fakeIpBypassDomains.length > 0 || p.excludeCIDRs.length > 0
                    const isOpen = !!expanded[p.id]
                    return (
                      <div key={p.id}>
                        <div className="flex items-center gap-3 px-5 py-3">
                          <div className="min-w-0 flex-1">
                            <div className={`truncate text-sm ${p.enabled ? 'text-g-text' : 'text-g-muted'}`}>{p.name}</div>
                            <div className="mt-0.5 truncate font-mono text-[11px] text-g-dim">{procs.join(' · ')}</div>
                          </div>
                          {hasDetail && (
                            <button
                              onClick={() => setExpanded((e) => ({ ...e, [p.id]: !isOpen }))}
                              title={isOpen ? '收起' : '查看域名与网段'}
                              className="rounded-full p-1.5 text-g-muted transition-colors hover:bg-g-surface2 hover:text-g-text"
                            >
                              <Icon name="chevronDown" className={`h-4 w-4 transition-transform ${isOpen ? 'rotate-180' : ''}`} />
                            </button>
                          )}
                          {busyPreset === p.id && <Spinner className="h-4 w-4 text-g-accent" />}
                          <Toggle checked={p.enabled} disabled={busyPreset === p.id} onChange={() => togglePreset(p)} />
                        </div>
                        {hasDetail && isOpen && (
                          <div className="px-5 pb-3 text-[11px] leading-relaxed text-g-muted">
                            {p.fakeIpBypassDomains.length > 0 && (
                              <div>
                                <span className="text-g-dim">域名：</span>
                                <span className="font-mono">{p.fakeIpBypassDomains.join('  ')}</span>
                              </div>
                            )}
                            {p.excludeCIDRs.length > 0 && (
                              <div>
                                <span className="text-g-dim">网段：</span>
                                <span className="font-mono">{p.excludeCIDRs.join('  ')}</span>
                              </div>
                            )}
                          </div>
                        )}
                      </div>
                    )
                  })}
                </div>
              </div>
            )
          })}
        </div>
      </section>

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
  const [advanced, setAdvanced] = useState(false)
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
        if (!cancelled) notify(e?.message || '读取进程失败', 'error')
      } finally {
        if (!cancelled) setLoading(false)
      }
    }
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(run, query ? 220 : 0)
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
      setAdvanced(false)
    }
  }, [open])

  const add = async () => {
    if (!selected) {
      notify('请先选择一个进程', 'error')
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
      notify(e?.message || '添加失败', 'error')
    } finally {
      setAdding(false)
    }
  }

  return (
    <Modal open={open} title="添加本机软件" onClose={onClose} wide>
      <div className="space-y-4">
        <div className="relative">
          <Icon name="search" className="pointer-events-none absolute left-4 top-1/2 h-4 w-4 -translate-y-1/2 text-g-muted" />
          <input
            autoFocus
            className="input rounded-full pl-11"
            placeholder="搜索运行中的软件"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </div>

        <div className="max-h-64 overflow-y-auto rounded-2xl bg-g-bg">
          {loading ? (
            <div className="flex justify-center py-8">
              <Spinner className="h-5 w-5 text-g-accent" />
            </div>
          ) : procs.length === 0 ? (
            <div className="py-8 text-center text-xs text-g-muted">没有匹配的进程</div>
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
                    className={`flex w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition-colors ${
                      active ? 'bg-g-surface2' : p.isGuarded ? 'cursor-default opacity-50' : 'hover:bg-g-surface'
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="truncate font-mono text-xs text-g-text">{p.name}</div>
                      <div className="mt-0.5 truncate text-[10px] text-g-dim">{p.exePath || '路径不可用'}</div>
                    </div>
                    <span className={`shrink-0 text-[11px] ${p.isGuarded ? 'text-g-green' : active ? 'text-g-accent' : 'text-g-dim'}`}>
                      {p.isGuarded ? '已守护' : active ? '已选择' : `${p.pidCount} 进程`}
                    </span>
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {selected && (
          <div className="space-y-3 rounded-2xl bg-g-bg p-4">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-xs text-g-muted">
                已选择 <span className="font-mono text-g-text">{selected.name}</span>
              </span>
              <button className="text-xs text-g-muted transition-colors hover:text-g-accent" onClick={() => setAdvanced((v) => !v)}>
                {advanced ? '收起高级选项' : '高级选项'}
              </button>
            </div>
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="显示名称（可选）" />
            {advanced && (
              <div className="grid gap-3 md:grid-cols-2">
                <div>
                  <label className="label">排除域名（可选）</label>
                  <input
                    className="input font-mono text-xs"
                    placeholder="+.my-tunnel.com, +.example.org"
                    value={domains}
                    onChange={(e) => setDomains(e.target.value)}
                  />
                </div>
                <div>
                  <label className="label">排除网段（可选）</label>
                  <input
                    className="input font-mono text-xs"
                    placeholder="10.20.0.0/16, 192.168.100.0/24"
                    value={cidrs}
                    onChange={(e) => setCidrs(e.target.value)}
                  />
                </div>
              </div>
            )}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <button className="btn-ghost" onClick={onClose}>
            取消
          </button>
          <button className="btn-primary" disabled={!selected || adding} onClick={add}>
            {adding ? <Spinner className="h-4 w-4" /> : null}
            添加
          </button>
        </div>
      </div>
    </Modal>
  )
}
