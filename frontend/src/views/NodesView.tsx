import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  formatBytes,
  formatExpire,
  formatTime,
  NodeInfo,
  Status,
  Subscription,
} from '../api'
import { Badge, Card, EmptyState, Icon, Segmented, Spinner } from '../components/ui'
import type { Notify } from '../App'

type DelayState = { state: 'testing' | 'ok' | 'fail'; delay?: number }
type AddTab = 'url' | 'paste' | 'file'

const KIND_LABEL: Record<string, string> = { url: '订阅链接', paste: '粘贴导入', file: '本地文件' }

export default function NodesView({
  status,
  notify,
  refresh,
}: {
  status: Status
  notify: Notify
  refresh: () => Promise<void>
}) {
  const [subs, setSubs] = useState<Subscription[]>([])
  const [nodes, setNodes] = useState<NodeInfo[]>([])
  const [loading, setLoading] = useState(true)
  const [tab, setTab] = useState<AddTab>('url')
  const [url, setUrl] = useState('')
  const [name, setName] = useState('')
  const [content, setContent] = useState('')
  const [adding, setAdding] = useState(false)
  const [busySub, setBusySub] = useState<string | null>(null)
  const [delSub, setDelSub] = useState<string | null>(null)
  const [delays, setDelays] = useState<Record<string, DelayState>>({})
  const [progress, setProgress] = useState<{ done: number; total: number } | null>(null)
  const [usingNode, setUsingNode] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const fileRef = useRef<HTMLInputElement | null>(null)

  const load = async () => {
    try {
      const [s, n] = await Promise.all([api<Subscription[]>('/api/subscriptions'), api<NodeInfo[]>('/api/nodes')])
      setSubs(Array.isArray(s) ? s : [])
      setNodes(Array.isArray(n) ? n : [])
    } catch (e: any) {
      notify(e?.message || '加载订阅失败', 'error')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    load()
  }, [])

  const filteredNodes = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return nodes
    return nodes.filter(
      (n) =>
        n.name.toLowerCase().includes(q) ||
        (n.server || '').toLowerCase().includes(q) ||
        (n.subscriptionName || '').toLowerCase().includes(q) ||
        (n.type || '').toLowerCase().includes(q),
    )
  }, [nodes, query])

  const add = async () => {
    if (adding) return
    const payload: any = { name: name.trim(), autoUpdate: tab === 'url' }
    if (tab === 'url') {
      if (!url.trim()) {
        notify('请填写订阅链接', 'error')
        return
      }
      payload.url = url.trim()
    } else {
      if (!content.trim()) {
        notify('请粘贴订阅内容、分享链接或选择文件', 'error')
        return
      }
      payload.content = content
      payload.kind = tab
    }
    setAdding(true)
    try {
      const rec = await api<Subscription>('/api/subscriptions', { method: 'POST', body: payload })
      notify(`订阅「${rec.name}」已添加，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      setUrl('')
      setName('')
      setContent('')
      if (fileRef.current) fileRef.current.value = ''
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '添加订阅失败', 'error')
    } finally {
      setAdding(false)
    }
  }

  const onFile = async (file: File | null) => {
    if (!file) return
    try {
      const text = await file.text()
      setContent(text)
      if (!name.trim()) setName(file.name.replace(/\.[^.]+$/, ''))
      setTab('paste')
      notify(`已读取 ${file.name}（${formatBytes(text.length)}），确认后点击「解析并添加」`, 'success')
    } catch (e: any) {
      notify(`读取文件失败：${e?.message || e}`, 'error')
    }
  }

  const refreshSub = async (sub: Subscription) => {
    if (busySub) return
    setBusySub(sub.id)
    try {
      const rec = await api<Subscription>(`/api/subscriptions/${sub.id}/refresh`, { method: 'POST' })
      notify(`订阅「${rec.name}」已刷新，共 ${rec.nodes?.length || 0} 个节点`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '刷新订阅失败', 'error')
      await load()
    } finally {
      setBusySub(null)
    }
  }

  const toggleAutoUpdate = async (sub: Subscription) => {
    if (busySub) return
    setBusySub(sub.id)
    try {
      const rec = await api<Subscription>(`/api/subscriptions/${sub.id}/auto-update`, {
        method: 'PUT',
        body: { autoUpdate: !sub.autoUpdate },
      })
      setSubs((list) => list.map((s) => (s.id === rec.id ? rec : s)))
      notify(`「${rec.name}」自动刷新已${rec.autoUpdate ? '开启，每 6 小时自动同步一次' : '关闭'}`, 'success')
    } catch (e: any) {
      notify(e?.message || '更新自动刷新设置失败', 'error')
    } finally {
      setBusySub(null)
    }
  }

  const removeSub = async (sub: Subscription) => {
    if (delSub) return
    if (!window.confirm(`确定删除订阅「${sub.name}」及其全部节点吗？`)) return
    setDelSub(sub.id)
    try {
      await api(`/api/subscriptions/${sub.id}`, { method: 'DELETE' })
      notify(`订阅「${sub.name}」已删除`, 'success')
      await load()
      await refresh()
    } catch (e: any) {
      notify(e?.message || '删除订阅失败', 'error')
    } finally {
      setDelSub(null)
    }
  }

  const testOne = async (nodeName: string) => {
    setDelays((d) => ({ ...d, [nodeName]: { state: 'testing' } }))
    try {
      const res = await api<{ delay: number }>('/api/nodes/delay', { method: 'POST', body: { name: nodeName } })
      setDelays((d) => ({ ...d, [nodeName]: { state: 'ok', delay: res.delay } }))
      return true
    } catch {
      setDelays((d) => ({ ...d, [nodeName]: { state: 'fail' } }))
      return false
    }
  }

  const testAll = async () => {
    if (progress || nodes.length === 0) return
    const queue = nodes.map((n) => n.name)
    const total = queue.length
    setProgress({ done: 0, total })
    let ok = 0
    const workers = Array.from({ length: Math.min(4, queue.length) }, async () => {
      while (queue.length > 0) {
        const name = queue.shift()
        if (!name) break
        const success = await testOne(name)
        if (success) ok++
        setProgress((p) => (p ? { ...p, done: p.done + 1 } : p))
      }
    })
    await Promise.all(workers)
    setProgress(null)
    notify(`全部测速完成：${ok}/${total} 个节点可用`, ok > 0 ? 'success' : 'error')
  }

  const useNode = async (nodeName: string) => {
    if (usingNode || nodeName === status.selectedNode) return
    setUsingNode(nodeName)
    try {
      await api('/api/node', { method: 'PUT', body: { name: nodeName } })
      notify(`当前节点已切换为 ${nodeName}`, 'success')
      await refresh()
    } catch (e: any) {
      notify(e?.message || '切换节点失败', 'error')
    } finally {
      setUsingNode(null)
    }
  }

  return (
    <div className="space-y-6">
      {/* Add subscription */}
      <Card
        eyebrow="Import"
        title="添加订阅与节点"
        subtitle="支持 Clash / mihomo、Base64、分享链接、sing-box、WireGuard 五种格式。全程本地解析，只提取节点，自动丢弃机场附带的 DNS、规则与脚本。"
      >
        <Segmented
          value={tab}
          onChange={setTab}
          items={[
            { key: 'url', label: '订阅链接', icon: 'globe' },
            { key: 'paste', label: '粘贴分享链接', icon: 'terminal' },
            { key: 'file', label: '导入文件', icon: 'download' },
          ]}
        />

        {tab === 'url' && (
          <div className="mt-4 grid gap-3 md:grid-cols-[1fr_220px_auto] md:items-end">
            <div>
              <label className="label">订阅链接</label>
              <input
                className="input"
                placeholder="https://example.com/subscription"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && add()}
              />
            </div>
            <div>
              <label className="label">名称（可选）</label>
              <input className="input" placeholder="默认使用域名" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <button className="btn-primary h-[38px]" disabled={adding} onClick={add}>
              {adding ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
              添加订阅
            </button>
          </div>
        )}

        {tab === 'paste' && (
          <div className="mt-4 space-y-3">
            <div>
              <label className="label">节点内容或分享链接（每行一条）</label>
              <textarea
                className="input min-h-[150px] resize-y font-mono text-xs leading-relaxed"
                placeholder={'vless://uuid@host:443?security=reality&sni=...\nhysteria2://password@host:8443?sni=...\ntrojan://...'}
                value={content}
                onChange={(e) => setContent(e.target.value)}
              />
            </div>
            <div className="flex flex-wrap items-end gap-3">
              <div className="min-w-[200px] flex-1">
                <label className="label">名称（可选）</label>
                <input className="input" placeholder="例如：自建节点 / 朋友分享" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
              <button className="btn-primary h-[38px]" disabled={adding} onClick={add}>
                {adding ? <Spinner className="h-4 w-4" /> : <Icon name="plus" className="h-4 w-4" />}
                解析并添加
              </button>
            </div>
          </div>
        )}

        {tab === 'file' && (
          <div
            onDragOver={(e) => e.preventDefault()}
            onDrop={(e) => {
              e.preventDefault()
              onFile(e.dataTransfer.files?.[0] || null)
            }}
            className="mt-4 flex flex-col items-center justify-center rounded-2xl border border-dashed border-white/15 bg-white/[0.015] px-6 py-9 text-center transition hover:border-sky-400/35 hover:bg-sky-400/[0.03]"
          >
            <div className="flex h-12 w-12 items-center justify-center rounded-2xl bg-sky-400/10 text-sky-300">
              <Icon name="download" className="h-6 w-6" />
            </div>
            <p className="mt-3 text-sm font-medium text-slate-200">拖拽文件到此处，或点击选择文件</p>
            <p className="mt-1.5 max-w-md text-xs leading-relaxed text-slate-500">
              支持 .yaml / .yml / .json / .conf / .txt 文件；内容只在本机解析，不会上传到任何服务器。
            </p>
            <input
              ref={fileRef}
              type="file"
              accept=".yaml,.yml,.json,.conf,.txt,text/*"
              className="hidden"
              onChange={(e) => onFile(e.target.files?.[0] || null)}
            />
            <button className="btn-ghost mt-4" onClick={() => fileRef.current?.click()}>
              <Icon name="download" className="h-4 w-4" /> 选择文件
            </button>
          </div>
        )}

        <div className="mt-4 flex flex-wrap gap-1.5">
          {['Clash / mihomo YAML', 'Base64 订阅', 'vless / vmess / trojan / ss / hy2 / tuic', 'sing-box JSON', 'WireGuard .conf'].map((f) => (
            <span key={f} className="chip">
              {f}
            </span>
          ))}
        </div>
      </Card>

      {/* Subscription list */}
      <Card
        eyebrow="Subscriptions"
        title={
          <span className="flex items-center gap-2">
            订阅管理 <span className="rounded-md bg-white/[0.06] px-1.5 py-0.5 font-mono text-[11px] text-slate-400">{subs.length}</span>
          </span>
        }
        subtitle="流量与到期时间自动读取自订阅响应头；URL 订阅可开启定时自动刷新。"
        right={
          <button className="btn-ghost btn-sm" onClick={load}>
            <Icon name="refresh" className="h-3.5 w-3.5" /> 刷新列表
          </button>
        }
      >
        {loading ? (
          <div className="flex justify-center py-10">
            <Spinner className="h-5 w-5 text-sky-400" />
          </div>
        ) : subs.length === 0 ? (
          <EmptyState icon="nodes" title="还没有订阅" hint="在上方通过订阅链接、粘贴分享链接或导入文件添加节点" />
        ) : (
          <div className="grid gap-3 lg:grid-cols-2">
            {subs.map((sub) => {
              const ui = sub.userInfo
              const used = ui ? (ui.upload || 0) + (ui.download || 0) : 0
              const pct = ui && ui.total > 0 ? Math.min(100, (used / ui.total) * 100) : 0
              const expiring = ui && ui.expire > 0 && ui.expire * 1000 - Date.now() < 3 * 86400000
              return (
                <div
                  key={sub.id}
                  className="rounded-2xl border border-white/[0.06] bg-white/[0.02] p-4 transition hover:border-white/[0.12] hover:bg-white/[0.03]"
                >
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate text-sm font-semibold text-white">{sub.name}</span>
                        <Badge tone={sub.kind === 'url' ? 'sky' : 'violet'}>{KIND_LABEL[sub.kind] || sub.kind}</Badge>
                        <Badge tone="slate">{sub.nodes?.length || 0} 节点</Badge>
                      </div>
                      <div className="mt-1.5 truncate text-[11px] text-slate-500" title={sub.url || undefined}>
                        {sub.url || `本地导入 · 更新于 ${formatTime(sub.updatedAt)}`}
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      {sub.url && (
                        <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-slate-400" title="每 6 小时自动刷新一次订阅">
                          <input
                            type="checkbox"
                            checked={sub.autoUpdate}
                            disabled={busySub === sub.id}
                            onChange={() => toggleAutoUpdate(sub)}
                            className="accent-sky-400"
                          />
                          自动刷新
                        </label>
                      )}
                      {sub.url && (
                        <button
                          className="btn-ghost btn-sm px-2"
                          disabled={busySub === sub.id}
                          onClick={() => refreshSub(sub)}
                          title="立即刷新订阅"
                        >
                          {busySub === sub.id ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="refresh" className="h-3.5 w-3.5" />}
                        </button>
                      )}
                      <button
                        className="btn-danger btn-sm px-2"
                        disabled={delSub === sub.id}
                        onClick={() => removeSub(sub)}
                        title="删除订阅"
                      >
                        {delSub === sub.id ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="trash" className="h-3.5 w-3.5" />}
                      </button>
                    </div>
                  </div>

                  {ui ? (
                    <div className="mt-3.5">
                      <div className="flex items-center justify-between gap-2 text-[11px]">
                        <span className="text-slate-400">
                          已用 <span className="font-mono text-slate-200">{formatBytes(used)}</span>
                          <span className="text-slate-500"> / {ui.total > 0 ? formatBytes(ui.total) : '不限'}</span>
                        </span>
                        <span className={`flex items-center gap-1 ${expiring ? 'text-amber-300' : 'text-slate-500'}`}>
                          <Icon name="clock" className="h-3 w-3" />
                          {formatExpire(ui.expire)}
                        </span>
                      </div>
                      <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-white/[0.06]">
                        <div
                          className={`h-full rounded-full transition-all duration-500 ${
                            pct > 90 ? 'bg-gradient-to-r from-rose-400 to-rose-300' : pct > 70 ? 'bg-gradient-to-r from-amber-400 to-amber-300' : 'bg-gradient-to-r from-sky-400 to-cyan-300'
                          }`}
                          style={{ width: `${pct}%` }}
                        />
                      </div>
                    </div>
                  ) : (
                    <div className="mt-3.5 text-[11px] text-slate-600">未提供流量与到期信息</div>
                  )}

                  {sub.lastError && (
                    <div className="mt-3 rounded-lg border border-rose-500/20 bg-rose-500/[0.06] px-2.5 py-2 text-[11px] leading-relaxed text-rose-200/90">
                      最近一次刷新失败：{sub.lastError}
                    </div>
                  )}
                  {sub.url && <div className="mt-2.5 text-[10px] text-slate-600">最近更新 {formatTime(sub.updatedAt)}</div>}
                </div>
              )
            })}
          </div>
        )}
      </Card>

      {/* Nodes table */}
      <Card
        eyebrow="Nodes"
        title={
          <span className="flex items-center gap-2">
            全部节点 <span className="rounded-md bg-white/[0.06] px-1.5 py-0.5 font-mono text-[11px] text-slate-400">{nodes.length}</span>
          </span>
        }
        subtitle="测速由 mihomo 内核发起真实延迟探测；点击「使用」立即切换当前出口节点。"
        right={
          <div className="flex items-center gap-2">
            <div className="relative hidden sm:block">
              <Icon name="search" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-500" />
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索节点 / 服务器 / 订阅"
                className="input h-[34px] w-48 rounded-lg py-1 pl-8 text-xs"
              />
            </div>
            <button className="btn-ghost btn-sm" disabled={!!progress || nodes.length === 0} onClick={testAll}>
              {progress ? <Spinner className="h-3.5 w-3.5" /> : <Icon name="play" className="h-3.5 w-3.5" />}
              {progress ? `测速中 ${progress.done}/${progress.total}` : '全部测速'}
            </button>
          </div>
        }
      >
        {nodes.length === 0 ? (
          <EmptyState icon="inbox" title="暂无节点" hint="添加订阅或导入分享链接后，节点会出现在这里" />
        ) : filteredNodes.length === 0 ? (
          <EmptyState icon="search" title="没有匹配的节点" hint={`没有找到包含「${query}」的节点，换个关键词试试`} />
        ) : (
          <div className="-mx-5 -mb-5 overflow-x-auto rounded-b-2xl border-t border-white/[0.06] md:-mx-6 md:-mb-6">
            <table className="w-full sm:min-w-[720px] lg:min-w-[820px]">
              <thead className="border-b border-white/[0.06] bg-white/[0.015]">
                <tr>
                  <th className="th">节点</th>
                  <th className="th hidden sm:table-cell">类型</th>
                  <th className="th hidden md:table-cell">服务器</th>
                  <th className="th hidden lg:table-cell">来源订阅</th>
                  <th className="th">延迟</th>
                  <th className="th text-right">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-white/[0.035]">
                {filteredNodes.map((n) => {
                  const active = status.selectedNode === n.name
                  const d = delays[n.name]
                  return (
                    <tr key={n.name} className={active ? 'bg-sky-400/[0.055]' : 'transition hover:bg-white/[0.025]'}>
                      <td className="td">
                        <div className="flex items-center gap-2.5">
                          <span
                            className={`h-1.5 w-1.5 shrink-0 rounded-full ${active ? 'bg-emerald-400 shadow-[0_0_8px_rgba(52,211,153,0.8)]' : 'bg-slate-600'}`}
                          />
                          <span className={`font-medium ${active ? 'text-white' : 'text-slate-200'}`}>{n.name}</span>
                          {active && (
                            <span className="hidden sm:inline-flex">
                              <Badge tone="green">当前</Badge>
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="td hidden sm:table-cell">
                        <Badge tone="sky">{(n.type || '').toUpperCase()}</Badge>
                      </td>
                      <td className="td hidden font-mono text-xs text-slate-400 md:table-cell">
                        {n.server}:{n.port}
                      </td>
                      <td className="td hidden text-xs text-slate-500 lg:table-cell">{n.subscriptionName}</td>
                      <td className="td whitespace-nowrap">
                        {!d ? (
                          <span className="text-xs text-slate-600">未测速</span>
                        ) : d.state === 'testing' ? (
                          <span className="flex items-center gap-1.5 text-xs text-sky-300">
                            <Spinner className="h-3.5 w-3.5" /> 测速中
                          </span>
                        ) : d.state === 'ok' ? (
                          <Badge tone={d.delay! < 200 ? 'green' : d.delay! < 500 ? 'amber' : 'rose'}>{d.delay} ms</Badge>
                        ) : (
                          <Badge tone="rose">超时</Badge>
                        )}
                      </td>
                      <td className="td">
                        <div className="flex justify-end gap-1.5 whitespace-nowrap sm:gap-2">
                          <button className="btn-ghost btn-sm" disabled={d?.state === 'testing'} onClick={() => testOne(n.name)}>
                            测速
                          </button>
                          {active ? (
                            <span className="inline-flex items-center gap-1 whitespace-nowrap rounded-lg border border-emerald-400/20 bg-emerald-400/10 px-2 py-1.5 text-xs font-medium text-emerald-200 sm:px-2.5">
                              <Icon name="check" className="h-3.5 w-3.5" /> 使用中
                            </span>
                          ) : (
                            <button className="btn-primary btn-sm" disabled={usingNode === n.name} onClick={() => useNode(n.name)}>
                              {usingNode === n.name ? <Spinner className="h-3.5 w-3.5" /> : null}
                              使用
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </div>
  )
}
